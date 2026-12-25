package httpapi

// GET /v1/status: the read-only view behind `flame top` (PLAN.md slice 6). Ages are
// computed on flamed's clock, so a CLI with a skewed clock shows the same thing.

import (
	"context"
	"net/http"
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
)

// StatusNodeDTO is one node row with what its live attempts reserve.
type StatusNodeDTO struct {
	NodeDTO
	Used      CapacityDTO `json:"used"`
	Attempts  int         `json:"attempts"`
	BeatAgeMS int64       `json:"beat_age_ms"`
}

// StatusAttemptDTO is one live attempt.
type StatusAttemptDTO struct {
	JobID     string    `json:"job_id"`
	AttemptID string    `json:"attempt_id"`
	Ordinal   int       `json:"ordinal"`
	NodeID    string    `json:"node_id"`
	State     string    `json:"state"`
	GrantedAt time.Time `json:"granted_at"`
	AgeMS     int64     `json:"age_ms"`
}

// StatusResponse is GET /v1/status.
type StatusResponse struct {
	TakenAt    time.Time      `json:"taken_at"`
	Jobs       map[string]int `json:"jobs"` // by state
	QueueDepth int            `json:"queue_depth"`
	QueueAgeMS int64          `json:"queue_age_ms"`
	NodeStates map[string]int `json:"node_states"`
	Running    int            `json:"running"`
	// Attempts lists the oldest live attempts; Running counts all of them.
	Attempts     []StatusAttemptDTO `json:"attempts"`
	Completions  map[string]uint64  `json:"completions"` // since flamed started, by outcome reason
	ReaperTicks  uint64             `json:"reaper_ticks"`
	ReaperErrors uint64             `json:"reaper_errors"`
	// Nodes lists at most control.MaxListed (500) node rows, nodes with a session first,
	// then by name; NodesTruncated says more exist. NodeStates counts all of them.
	Nodes          []StatusNodeDTO `json:"nodes"`
	NodesTruncated bool            `json:"nodes_truncated"`
}

func nodeDTO(n control.NodeRow) NodeDTO {
	d := NodeDTO{NodeID: n.NodeID.String(), Name: n.Name, Arch: n.Arch, Capabilities: n.Capabilities,
		FCVersion: n.FCVersion, Capacity: CapacityDTO(n.Capacity), State: string(n.State), LastSeq: n.LastSeq,
		LastHeartbeatAt: n.LastHeartbeatAt, DrainPending: n.DrainRequested}
	if n.SessionID != nil {
		d.SessionID = n.SessionID.String()
	}
	return d
}

func (s *Server) status(ctx context.Context, _ *http.Request) (any, error) {
	snap, err := s.svc.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	nodes, truncated, err := s.svc.StatusNodes(ctx)
	if err != nil {
		return nil, err
	}
	out := StatusResponse{TakenAt: snap.TakenAt, Jobs: map[string]int{}, QueueDepth: snap.QueueDepth,
		QueueAgeMS: snap.QueueAge.Milliseconds(), NodeStates: map[string]int{}, Running: snap.Running,
		Attempts: []StatusAttemptDTO{}, Completions: snap.Completions, ReaperTicks: snap.ReaperTicks,
		ReaperErrors: snap.ReaperErrors, Nodes: []StatusNodeDTO{}, NodesTruncated: truncated}
	for k, v := range snap.Jobs {
		out.Jobs[string(k)] = v
	}
	for k, v := range snap.NodeStates() {
		out.NodeStates[string(k)] = v
	}
	for _, a := range snap.Attempts {
		out.Attempts = append(out.Attempts, StatusAttemptDTO{JobID: a.JobID.String(), AttemptID: a.AttemptID.String(),
			Ordinal: a.Ordinal, NodeID: a.NodeID.String(), State: string(a.State), GrantedAt: a.GrantedAt,
			AgeMS: max(snap.TakenAt.Sub(a.GrantedAt), 0).Milliseconds()})
	}
	usage := map[string]control.NodeUsage{}
	for _, u := range snap.Usage {
		usage[u.NodeID.String()] = u
	}
	for _, n := range nodes {
		u := usage[n.NodeID.String()]
		out.Nodes = append(out.Nodes, StatusNodeDTO{NodeDTO: nodeDTO(n), Used: CapacityDTO(u.Used), Attempts: u.Attempts,
			BeatAgeMS: max(snap.TakenAt.Sub(n.LastHeartbeatAt), 0).Milliseconds()})
	}
	return out, nil
}

// Status reads GET /v1/status.
func (c *Client) Status(ctx context.Context) (StatusResponse, error) {
	var out StatusResponse
	err := c.do(ctx, "GET", "/v1/status", nil, &out)
	return out, err
}
