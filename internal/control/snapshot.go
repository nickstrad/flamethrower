package control

// State snapshots (CODING-APPROACH.md section 6): plain values that adapters at the edge
// (the status endpoint, the telemetry adapter) read. Nothing here imports them.

import (
	"context"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// MaxSnapshotRunning bounds the attempt rows a snapshot lists. Running and Usage stay
// exact past it: they are aggregates.
const MaxSnapshotRunning = 500

// NodeClass is the bounded pair nodes are counted by.
type NodeClass struct {
	State NodeState
	Arch  string
}

// NodeUsage is what a node's live attempts reserve.
type NodeUsage struct {
	NodeID   domain.NodeID
	Attempts int
	Used     Capacity
}

// StoreStats is what the store counts for a snapshot.
type StoreStats struct {
	Jobs          map[domain.JobState]int // states with no job may be absent
	OldestPending *time.Time              // accepted_at of the oldest PENDING job
	Nodes         map[NodeClass]int
	Usage         []NodeUsage  // one per node with a live attempt
	Live          []AttemptRow // oldest grant first, at most the limit asked for
}

// Snapshot is the control plane's vital signs at one instant of flamed's clock.
type Snapshot struct {
	TakenAt    time.Time
	Jobs       map[domain.JobState]int // every state, zero when empty
	QueueDepth int                     // PENDING jobs
	QueueAge   time.Duration           // since the oldest PENDING job was accepted
	Nodes      map[NodeClass]int
	Usage      []NodeUsage
	Running    int          // live (LEASED or RUNNING) attempts
	Attempts   []AttemptRow // the oldest MaxSnapshotRunning of them
	// Since this process started.
	Completions  map[string]uint64 // attempt ends by outcome reason
	ReaperTicks  uint64
	ReaperErrors uint64
}

// NodeStates counts nodes by state, every state present.
func (s Snapshot) NodeStates() map[NodeState]int {
	out := map[NodeState]int{NodeActive: 0, NodeDraining: 0, NodeLost: 0, NodeLeft: 0}
	for k, n := range s.Nodes {
		out[k.State] += n
	}
	return out
}

var jobStates = []domain.JobState{domain.JobAdmitting, domain.JobPending, domain.JobRunning, domain.JobFinalizing,
	domain.JobSucceeded, domain.JobFailed, domain.JobCancelled}

// Completion reasons are a bounded set: an outcome's reason is a string an agent wrote,
// so anything unknown is counted as "other".
const (
	completionLost  = "lost"
	completionOther = "other"
)

var completionReasons = []string{domain.ReasonOK, domain.ReasonRunTimeout, domain.ReasonStageTimeout,
	domain.ReasonCollectTimeout, domain.ReasonStageFailed, domain.ReasonCollectFailed, domain.ReasonArtifactConflict,
	domain.ReasonBlobCorrupt, domain.ReasonGuestCrashed, domain.ReasonOutputInvalid,
	domain.ReasonOutputTooLarge, domain.ReasonExitNonzero, completionLost, completionOther}

func completionReason(r string) string {
	for _, k := range completionReasons {
		if r == k {
			return k
		}
	}
	return completionOther
}

// countedRing is how many recent attempt ends are remembered, so that a repeated
// Complete, or the reaper and a heartbeat settling the same loss, count once.
const countedRing = 4096

type countedKey struct {
	attempt domain.AttemptID
	reason  string
}

type counters struct {
	mu          sync.Mutex
	completions map[string]uint64
	seen        map[countedKey]bool
	ring        [countedRing]countedKey
	next        int

	ticks, errors atomic.Uint64
}

func (c *counters) attemptEnded(a domain.AttemptID, reason string) {
	k := countedKey{a, completionReason(reason)}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen[k] {
		return
	}
	if c.seen == nil {
		c.seen, c.completions = map[countedKey]bool{}, map[string]uint64{}
	}
	delete(c.seen, c.ring[c.next])
	c.ring[c.next] = k
	c.next = (c.next + 1) % countedRing
	c.seen[k] = true
	c.completions[k.reason]++
}

func (c *counters) completionsSnapshot() map[string]uint64 {
	out := make(map[string]uint64, len(completionReasons))
	for _, r := range completionReasons {
		out[r] = 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	maps.Copy(out, c.completions)
	return out
}

// buildSnapshot turns the store's counts into a snapshot.
func buildSnapshot(st StoreStats, now time.Time) Snapshot {
	s := Snapshot{TakenAt: now, Jobs: make(map[domain.JobState]int, len(jobStates)), Nodes: maps.Clone(st.Nodes),
		Usage: st.Usage, Attempts: st.Live}
	for _, k := range jobStates {
		s.Jobs[k] = st.Jobs[k]
	}
	s.QueueDepth = st.Jobs[domain.JobPending]
	if s.QueueDepth > 0 && st.OldestPending != nil {
		s.QueueAge = max(now.Sub(*st.OldestPending), 0)
	}
	for _, u := range st.Usage {
		s.Running += u.Attempts
	}
	return s
}

// Snapshot reads the control plane's vital signs. When the store cannot be read it
// returns the error with a snapshot that holds only the in-process counters.
func (s *Service) Snapshot(ctx context.Context) (Snapshot, error) {
	now := s.clock.Now()
	st, err := s.store.Stats(ctx, MaxSnapshotRunning)
	out := Snapshot{TakenAt: now}
	if err == nil {
		out = buildSnapshot(st, now)
	}
	out.Completions = s.stats.completionsSnapshot()
	out.ReaperTicks, out.ReaperErrors = s.stats.ticks.Load(), s.stats.errors.Load()
	return out, err
}
