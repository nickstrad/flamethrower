package control

import (
	"context"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// Clock is flamed's clock, the only source of time for expiry (PLAN.md section 2.4). It
// is passed into every store call; no SQL uses now().
type Clock interface{ Now() time.Time }

// JobRow is a job as Postgres holds it: a cache of spec.json and result.json plus the
// live state between them.
type JobRow struct {
	JobID         domain.JobID
	State         domain.JobState
	RequestSHA256 string
	AcceptedAt    time.Time
	Spec          []byte
	Archs         []string
	Requires      []string
	VCPUs         int
	MemMiB        int
	DiskMiB       int
	TimeoutS      int
	MaxAttempts   int
	MaxDispatches int
	Charged       int
	Dispatched    int
	Executions    int
	Decision      []byte
	Reason        string
	Winner        string
	ExitCode      *int32
	DecidedAt     *time.Time
	WaitReason    string
}

// AttemptRow is one grant.
type AttemptRow struct {
	AttemptID      domain.AttemptID
	JobID          domain.JobID
	Ordinal        int
	NodeID         domain.NodeID
	SessionID      domain.SessionID
	ClaimID        domain.ClaimID
	State          domain.AttemptState
	VCPUs          int
	MemMiB         int
	DiskMiB        int
	GrantedAt      time.Time
	LeaseExpiresAt time.Time
	DeadlineAt     time.Time
	StopRequested  bool
	CommandStarted bool
	Settled        bool
	ExitCode       *int32
	Reason         string
}

// Live reports whether the attempt holds a reservation.
func (a AttemptRow) Live() bool {
	return a.State == domain.AttemptLeased || a.State == domain.AttemptRunning
}

// NodeState is a node's membership state.
type NodeState string

const (
	NodeActive   NodeState = "ACTIVE"
	NodeDraining NodeState = "DRAINING"
	NodeLost     NodeState = "LOST"
	NodeLeft     NodeState = "LEFT"
)

// Capacity is what a node offers.
type Capacity struct {
	VCPUs   int `json:"vcpus"`
	MemMiB  int `json:"mem_mib"`
	DiskMiB int `json:"disk_mib"`
}

// Fits reports whether r fits in c.
func (c Capacity) Fits(r Capacity) bool {
	return r.VCPUs <= c.VCPUs && r.MemMiB <= c.MemMiB && r.DiskMiB <= c.DiskMiB
}

// Sub is c − r.
func (c Capacity) Sub(r Capacity) Capacity {
	return Capacity{c.VCPUs - r.VCPUs, c.MemMiB - r.MemMiB, c.DiskMiB - r.DiskMiB}
}

// Min is the component-wise minimum.
func (c Capacity) Min(r Capacity) Capacity {
	return Capacity{min(c.VCPUs, r.VCPUs), min(c.MemMiB, r.MemMiB), min(c.DiskMiB, r.DiskMiB)}
}

// NodeRow is a node.
type NodeRow struct {
	NodeID          domain.NodeID
	Name            string
	Arch            string
	Capabilities    []string
	FCVersion       string
	Capacity        Capacity
	State           NodeState
	SessionID       *domain.SessionID
	LastSeq         int64
	LastHeartbeatAt time.Time
	DrainDeadline   *time.Time
	// DrainRequested: a drain was asked of this node while it was LOST; its next Register
	// starts it DRAINING (D27). Only ever true on a LOST node.
	DrainRequested bool
	RegisteredAt   time.Time
}

// SessionRow is one agent process life.
type SessionRow struct {
	SessionID    domain.SessionID
	NodeID       domain.NodeID
	StartedAt    time.Time
	EndedAt      *time.Time
	EndReason    string
	RegisterHash string
}

// Event is one job_events row.
type Event struct {
	JobID     domain.JobID
	AttemptID string
	NodeID    string
	At        time.Time
	Actor     string
	From      string
	To        string
	Reason    string
}

// RegisterReq is a register call as the store sees it.
type RegisterReq struct {
	NodeID       domain.NodeID
	SessionID    domain.SessionID
	Name         string
	Arch         string
	Capabilities []string
	FCVersion    string
	Capacity     Capacity
	Supersedes   *domain.SessionID
	Hash         string // hash of the request, for replay
	// DrainDeadline is the drain deadline the node gets if this register spends a drain
	// requested while the node was LOST (D27). Not part of Hash.
	DrainDeadline time.Time
}

// Fenced reasons (PLAN.md section 2.4).
const (
	FenceExpired    = "expired"
	FenceUnknown    = "unknown_session"
	FenceSuperseded = "superseded"
	FenceNodeBusy   = "node_busy"
	FenceNotActive  = "not_active"
	FenceDeregister = "deregistered"
	FenceEvicted    = "evicted"
)

// FencedError says a call came from a session that is not the node's current one.
type FencedError struct{ Reason string }

func (e *FencedError) Error() string { return "fenced: " + e.Reason }
func (e *FencedError) Unwrap() error { return domain.ErrConflict }

// Grant is one attempt handed to an agent.
type Grant struct {
	Attempt AttemptRow
	Spec    []byte
}

// HeartbeatReq is a heartbeat as the store sees it.
type HeartbeatReq struct {
	SessionID domain.SessionID
	Seq       int64
	Holding   []domain.AttemptID
	Started   []domain.AttemptID
	Stopped   []StoppedAttempt
}

// StoppedAttempt is an attempt the agent killed on its own.
type StoppedAttempt struct {
	AttemptID domain.AttemptID
	Reason    string
}

// HeartbeatResult is what the store decided.
type HeartbeatResult struct {
	Accepted bool
	Stop     []domain.AttemptID // attempts the agent must stop
	Lost     []AttemptRow       // attempts moved to LOST by this beat (stopped list): loss path follows
}

// Limits are the timing parameters the store applies.
type Limits struct {
	Lease         time.Duration
	SessionTTL    time.Duration
	StageBudget   time.Duration
	CollectBudget time.Duration
	AdmitTimeout  time.Duration
	DispatchMult  int
}

// DecideProposal is a terminal proposal (PLAN.md section 2.3).
type DecideProposal struct {
	Kind    string // "success", "failure", "cancel"
	Attempt domain.AttemptID
	Outcome *domain.Outcome // success: the verified outcome
	Reason  string          // failure: attempts_exhausted / dispatch_limit
}

// Settlement is what one SettleFailure call did, as its transaction found things under
// the job and attempt locks.
type Settlement struct {
	// Spent names the budget this charge used up ("" if the job goes on).
	Spent string
	Job   JobRow
	// EndedAs is the reason the attempt was settled under by this call: "lost" for an
	// attempt that was LOST when the call locked it (whatever the caller had read
	// before, and whatever a late failure reports: D30), otherwise the reported reason.
	// It is "" when this call settled nothing, because another call had. Exactly one
	// call gets a non-empty EndedAs for an attempt, so it is what the completion
	// counters count.
	EndedAs string
}

// Store is the Postgres side of the control plane. Every method is one short transaction
// with no bucket call inside; locks are taken in the order node, job, attempt (D29: a
// transaction that takes a job lock takes it before any attempt lock, Heartbeat included).
type Store interface {
	// Ping checks the database answers (health only).
	Ping(ctx context.Context) error
	Epoch(ctx context.Context) (domain.EpochID, error)
	EnsureEpoch(ctx context.Context, now time.Time, reason string) (domain.EpochID, bool, error)

	// Submit (PLAN.md section 2.3, "Job accepted").
	AdmitIntent(ctx context.Context, row JobRow, deadline time.Time, now time.Time) (existing *JobRow, err error)
	ConfirmAdmitted(ctx context.Context, row JobRow, now time.Time) error
	DropAdmitting(ctx context.Context, id domain.JobID, now time.Time) error
	ExpiredAdmitting(ctx context.Context, now time.Time, limit int) ([]JobRow, error)

	GetJob(ctx context.Context, id domain.JobID) (JobRow, error)
	ListJobs(ctx context.Context, after string, limit int) ([]JobRow, error)
	JobAttempts(ctx context.Context, id domain.JobID) ([]AttemptRow, error)
	Events(ctx context.Context, id domain.JobID, limit int) ([]Event, error)
	GetAttempt(ctx context.Context, id domain.AttemptID) (AttemptRow, error)

	// Membership.
	Register(ctx context.Context, req RegisterReq, now time.Time) (NodeRow, []AttemptRow, error)
	Heartbeat(ctx context.Context, req HeartbeatReq, lim Limits, now time.Time) (HeartbeatResult, error)
	Claim(ctx context.Context, sid domain.SessionID, cid domain.ClaimID, free Capacity, lim Limits, max int, now time.Time) ([]Grant, error)
	// Release abandons an attempt whose lease is live. One whose lease has expired comes
	// back LOST and unsettled, for the loss path (D28).
	Release(ctx context.Context, sid domain.SessionID, aid domain.AttemptID, now time.Time) (JobRow, AttemptRow, error)
	Deregister(ctx context.Context, sid domain.SessionID, now time.Time) ([]AttemptRow, error)
	// Drain returns the state the node was found in and whether the drain is pending
	// (remembered for a LOST node's next Register, D27).
	Drain(ctx context.Context, nid domain.NodeID, deadline time.Time, now time.Time) (found NodeState, pending bool, err error)
	Evict(ctx context.Context, nid domain.NodeID, now time.Time) ([]AttemptRow, error)
	ListNodes(ctx context.Context) ([]NodeRow, error)
	// ListNodesPage pages through nodes by ID; StatusNodes is a bounded view, nodes with
	// a session first.
	ListNodesPage(ctx context.Context, after string, limit int) ([]NodeRow, error)
	StatusNodes(ctx context.Context, limit int) ([]NodeRow, error)
	CheckSession(ctx context.Context, sid domain.SessionID) (NodeRow, error)

	// Expiry and the loss path.
	ExpireLeases(ctx context.Context, now time.Time, limit int) ([]AttemptRow, error)
	ExpireSessions(ctx context.Context, lim Limits, now time.Time) ([]AttemptRow, error)
	UnsettledLost(ctx context.Context, limit int) ([]AttemptRow, error)
	// SettleFailure charges a LOST/FAILED attempt and returns the job to PENDING, or
	// reports that the budget is spent (the caller then proposes a failure decision).
	// commandStarted (from the outcome) counts the execution if no heartbeat reported it.
	SettleFailure(ctx context.Context, aid domain.AttemptID, state domain.AttemptState, reason string, exit *int32, commandStarted bool, now time.Time) (Settlement, error)
	// RebuildJob writes one job of the rebuilt projection (slice 7); see pgstore.
	RebuildJob(ctx context.Context, row JobRow, res *domain.Result, resBytes []byte) (inserted, decided bool, err error)
	OrphanRunning(ctx context.Context, now time.Time, limit int) ([]domain.JobID, error)

	// Decide (PLAN.md section 2.3, "Deciding a terminal state").
	DecideIntent(ctx context.Context, job domain.JobID, p DecideProposal, build func(JobRow, []AttemptRow) ([]byte, error), now time.Time) (row JobRow, eligible bool, why string, err error)
	ReplaceDecision(ctx context.Context, job domain.JobID, decision []byte) error
	ConfirmTerminal(ctx context.Context, job domain.JobID, res domain.Result, decision []byte, now time.Time) (JobRow, error)
	Finalizing(ctx context.Context, limit int) ([]JobRow, error)
	MarkStopRequested(ctx context.Context, aid domain.AttemptID) error

	// Stats counts what a Snapshot reports, listing at most maxLive live attempts.
	Stats(ctx context.Context, maxLive int) (StoreStats, error)
	// PruneEvents deletes up to limit events recorded at or before cutoff whose job is
	// gone, or has been terminal since cutoff. It returns how many it deleted.
	PruneEvents(ctx context.Context, cutoff time.Time, limit int) (int, error)
	// CapEvents deletes up to limit events from the middle of the history of jobs that
	// have more than 2*keep, keeping each one's first and last keep.
	CapEvents(ctx context.Context, keep, limit int) (int, error)
}
