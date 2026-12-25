// Package agent holds the node agent's use cases: register, heartbeat, claim, stage,
// run, collect, complete, drain, self-fence and leftover cleanup. It owns the
// ControlPlane, Transfer and Runner interfaces and imports no adapter, driver or SDK.
package agent

import (
	"context"
	"io"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// Capacity is what a node offers or has free.
type Capacity struct {
	VCPUs   int `json:"vcpus"`
	MemMiB  int `json:"mem_mib"`
	DiskMiB int `json:"disk_mib"`
}

// SignedURL is one presigned request.
type SignedURL struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	// Head, on a create-if-absent PUT from Uploads, is a signed HEAD of the same key: a
	// 412 is followed by it to tell the agent's own earlier write (same size) from a
	// different object (artifact_conflict, PLAN.md section 2.3 and D32). nil from a
	// flamed that predates it: a 412 is then taken as the agent's own write.
	Head *SignedURL `json:"head,omitempty"`
}

// RegisterReq is the register call.
type RegisterReq struct {
	NodeID       domain.NodeID
	SessionID    domain.SessionID
	Name         string
	Arch         string
	Capabilities []string
	FCVersion    string
	Capacity     Capacity
	Supersedes   *domain.SessionID
	// AgentVersion and Protocol: PLAN.md D38. Protocol 0 is sent as absent, which flamed
	// reads as protocol 1 (an agent from before D38).
	AgentVersion string
	Protocol     int
}

// RegisterResp is the register reply.
type RegisterResp struct {
	Heartbeat time.Duration
	Lease     time.Duration
	Epoch     string
}

// StoppedAttempt is an attempt the agent killed on its own.
type StoppedAttempt struct {
	AttemptID domain.AttemptID `json:"attempt_id"`
	Reason    string           `json:"reason"`
}

// HeartbeatReq is one heartbeat.
type HeartbeatReq struct {
	SessionID domain.SessionID
	Seq       int64
	Holding   []domain.AttemptID
	Started   []domain.AttemptID
	Stopped   []StoppedAttempt
	Free      Capacity
}

// HeartbeatResp is the reply.
type HeartbeatResp struct {
	Accepted bool
	Stop     []domain.AttemptID
	Lease    time.Duration
	Draining bool
	DrainIn  time.Duration // time left until the drain deadline, when Draining
}

// BlobRef is a blob a grant needs, with a signed GET.
type BlobRef struct {
	Role   string // kernel, rootfs, input
	Name   string // input file name
	Digest domain.Digest
	Size   int64
	Get    SignedURL
}

// Grant is one attempt the agent now holds.
type Grant struct {
	AttemptID     domain.AttemptID
	Spec          domain.Spec
	Lease         time.Duration
	StageBudget   time.Duration
	RunBudget     time.Duration
	CollectBudget time.Duration
	Blobs         []BlobRef
	BootArgs      string
}

// CompleteResp is the definite answer to Complete.
type CompleteResp struct {
	Recorded bool
	Result   *domain.Result
}

// FencedError is returned by ControlPlane calls answered 409 fenced.
type FencedError struct{ Reason string }

func (e *FencedError) Error() string { return "fenced: " + e.Reason }

// Fence reasons the agent acts on (PLAN.md section 2.4).
const (
	FenceExpired    = "expired"
	FenceUnknown    = "unknown_session"
	FenceSuperseded = "superseded"
	FenceNodeBusy   = "node_busy"
)

// ControlPlane is flamed as the agent sees it. Every call has a finite deadline set by
// the caller's ctx. Errors: *FencedError for 409 fenced; an error wrapping
// ErrProtocolMismatch for 409 protocol_mismatch on Register; errors wrapping domain kinds
// otherwise.
type ControlPlane interface {
	Register(ctx context.Context, req RegisterReq) (RegisterResp, error)
	Heartbeat(ctx context.Context, req HeartbeatReq) (HeartbeatResp, error)
	Claim(ctx context.Context, sid domain.SessionID, cid domain.ClaimID, free Capacity) ([]Grant, error)
	Uploads(ctx context.Context, sid domain.SessionID, aid domain.AttemptID, names []string) (map[string]SignedURL, error)
	Complete(ctx context.Context, sid domain.SessionID, aid domain.AttemptID) (CompleteResp, error)
	Release(ctx context.Context, sid domain.SessionID, aid domain.AttemptID) error
	Deregister(ctx context.Context, sid domain.SessionID) error
}

// ErrPrecondition is returned (wrapped) by Transfer.Put when a create-if-absent PUT
// finds the object already there (HTTP 412).
var ErrPrecondition = domain.ErrConflict

// Transfer moves bytes through signed URLs.
type Transfer interface {
	// Get streams the object into w and returns the byte count.
	Get(ctx context.Context, u SignedURL, w io.Writer, maxBytes int64) (int64, error)
	// Put uploads size bytes from r. A 412 returns an error wrapping domain.ErrConflict.
	Put(ctx context.Context, u SignedURL, r io.Reader, size int64) error
	// Head returns the size of the object behind a signed HEAD. A missing object is an
	// error wrapping domain.ErrNotFound.
	Head(ctx context.Context, u SignedURL) (int64, error)
}
