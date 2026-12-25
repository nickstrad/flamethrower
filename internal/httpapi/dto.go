// Package httpapi is the HTTP/JSON adapter (PLAN.md section 2.5, D6): the server that
// exposes control.Service under /v1/, the wire DTOs (never domain structs; unknown fields
// rejected), the one error shape, and the typed clients used by the agent and the CLI.
package httpapi

import (
	"encoding/json"
	"time"
)

// ErrorBody is the one error shape.
type ErrorBody struct {
	Error ErrorDTO `json:"error"`
}

// ErrorDTO describes one error.
type ErrorDTO struct {
	Kind      string `json:"kind"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
	Reason    string `json:"reason,omitempty"` // fence reason
}

// InputDTO is one input of a job request.
type InputDTO struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

// ResourcesDTO is a job's resource request.
type ResourcesDTO struct {
	VCPUs      int `json:"vcpus,omitempty"`
	MemMiB     int `json:"mem_mib,omitempty"`
	ScratchMiB int `json:"scratch_mib,omitempty"`
	OutputMiB  int `json:"output_mib,omitempty"`
	LogMiB     int `json:"log_mib,omitempty"`
}

// SubmitRequest is the body of PUT /v1/jobs/{job_id}.
type SubmitRequest struct {
	Image       string            `json:"image"` // name:tag
	Command     []string          `json:"command"`
	Env         map[string]string `json:"env,omitempty"`
	Inputs      []InputDTO        `json:"inputs,omitempty"`
	Resources   ResourcesDTO      `json:"resources,omitempty"`
	TimeoutS    int               `json:"timeout_s,omitempty"`
	MaxAttempts int               `json:"max_attempts,omitempty"`
	Arch        string            `json:"arch,omitempty"`
}

// SubmitResponse carries the accepted spec document exactly as stored.
type SubmitResponse struct {
	JobID string          `json:"job_id"`
	Spec  json.RawMessage `json:"spec"`
}

// AttemptDTO is one attempt row.
type AttemptDTO struct {
	AttemptID      string    `json:"attempt_id"`
	Ordinal        int       `json:"ordinal"`
	NodeID         string    `json:"node_id"`
	SessionID      string    `json:"session_id"`
	State          string    `json:"state"`
	Reason         string    `json:"reason,omitempty"`
	ExitCode       *int32    `json:"exit_code,omitempty"`
	GrantedAt      time.Time `json:"granted_at"`
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
	DeadlineAt     time.Time `json:"deadline_at"`
	StopRequested  bool      `json:"stop_requested"`
	Settled        bool      `json:"settled"`
}

// JobDTO is a job as the API shows it.
type JobDTO struct {
	JobID      string          `json:"job_id"`
	State      string          `json:"state"`
	AcceptedAt time.Time       `json:"accepted_at"`
	Charged    int             `json:"charged"`
	Dispatched int             `json:"dispatched"`
	Executions int             `json:"executions"`
	MaxAttempt int             `json:"max_attempts"`
	Reason     string          `json:"reason,omitempty"`
	Winner     string          `json:"winner,omitempty"`
	ExitCode   *int32          `json:"exit_code,omitempty"`
	WaitReason string          `json:"wait_reason,omitempty"`
	Spec       json.RawMessage `json:"spec,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Attempts   []AttemptDTO    `json:"attempts,omitempty"`
}

// JobListResponse is a page of jobs.
type JobListResponse struct {
	Jobs []JobDTO `json:"jobs"`
	Next string   `json:"next,omitempty"`
}

// EventDTO is one job event.
type EventDTO struct {
	At        time.Time `json:"at"`
	Actor     string    `json:"actor"`
	From      string    `json:"from,omitempty"`
	To        string    `json:"to"`
	Reason    string    `json:"reason,omitempty"`
	AttemptID string    `json:"attempt_id,omitempty"`
	NodeID    string    `json:"node_id,omitempty"`
}

// EventsResponse lists a job's events.
type EventsResponse struct {
	Events []EventDTO `json:"events"`
}

// SignedDTO is a presigned request.
type SignedDTO struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	// Head, in an UploadsResponse, is a signed HEAD of the same key (PLAN.md 2.3, D32).
	Head *SignedDTO `json:"head,omitempty"`
}

// ResultResponse is GET /v1/jobs/{id}/result.
type ResultResponse struct {
	Result  json.RawMessage `json:"result"`
	Output  *SignedDTO      `json:"output,omitempty"`
	Outcome *SignedDTO      `json:"outcome,omitempty"`
	Logs    []SignedDTO     `json:"logs"`
}

// AttemptFilesResponse is GET /v1/jobs/{id}/attempts/{attempt_id}/files: signed GETs
// for whichever of one attempt's files exist (N6).
type AttemptFilesResponse struct {
	AttemptID string      `json:"attempt_id"`
	Output    *SignedDTO  `json:"output,omitempty"`
	Outcome   *SignedDTO  `json:"outcome,omitempty"`
	Logs      []SignedDTO `json:"logs"`
}

// CancelResponse carries the published result.
type CancelResponse struct {
	Result json.RawMessage `json:"result"`
}

// CapacityDTO is node capacity.
type CapacityDTO struct {
	VCPUs   int `json:"vcpus"`
	MemMiB  int `json:"mem_mib"`
	DiskMiB int `json:"disk_mib"`
}

// NodeDTO is a node.
type NodeDTO struct {
	NodeID          string      `json:"node_id"`
	Name            string      `json:"name"`
	Arch            string      `json:"arch"`
	Capabilities    []string    `json:"capabilities"`
	FCVersion       string      `json:"fc_version"`
	Capacity        CapacityDTO `json:"capacity"`
	State           string      `json:"state"`
	SessionID       string      `json:"session_id,omitempty"`
	LastSeq         int64       `json:"last_seq"`
	LastHeartbeatAt time.Time   `json:"last_heartbeat_at"`
}

// NodesResponse lists nodes.
type NodesResponse struct {
	Nodes []NodeDTO `json:"nodes"`
}

// BlobUploadsRequest asks for signed PUT URLs.
type BlobUploadsRequest struct {
	Digests []string `json:"digests"`
}

// BlobUploadDTO is one answer.
type BlobUploadDTO struct {
	Digest  string     `json:"digest"`
	Present bool       `json:"present"`
	Put     *SignedDTO `json:"put,omitempty"` // absent blobs: where to upload
	Get     *SignedDTO `json:"get,omitempty"` // present blobs: a signed GET
}

// BlobUploadsResponse answers BlobUploadsRequest.
type BlobUploadsResponse struct {
	Uploads []BlobUploadDTO `json:"uploads"`
}

// ArchImageDTO is one architecture of a manifest.
type ArchImageDTO struct {
	Kernel   string `json:"kernel"`
	Rootfs   string `json:"rootfs"`
	BootArgs string `json:"boot_args"`
}

// PutTagRequest publishes or moves a tag.
type PutTagRequest struct {
	Expect       string                  `json:"expect,omitempty"` // "" = absent
	InitContract int                     `json:"init_contract"`
	Archs        map[string]ArchImageDTO `json:"archs"`
}

// ImageTagDTO is one tag in GET /v1/images.
type ImageTagDTO struct {
	Name    string    `json:"name"`
	Tag     string    `json:"tag"`
	Digest  string    `json:"digest"` // the manifest's, as GET .../tags/{tag} reports it
	Archs   []string  `json:"archs"`
	Written time.Time `json:"written"` // when the tag was last written
}

// ImageListResponse is a page of tags; next is the "after" for the following page.
type ImageListResponse struct {
	Images []ImageTagDTO `json:"images"`
	Next   string        `json:"next,omitempty"`
}

// PutTagResponse returns the manifest digest.
type PutTagResponse struct {
	Digest   string          `json:"digest"`
	Manifest json.RawMessage `json:"manifest"`
}

// RegisterRequest is PUT /v1/nodes/{node_id}/sessions/{session_id}.
type RegisterRequest struct {
	Name         string      `json:"name"`
	Arch         string      `json:"arch"`
	Capabilities []string    `json:"capabilities"`
	FCVersion    string      `json:"fc_version"`
	Capacity     CapacityDTO `json:"capacity"`
	Supersedes   string      `json:"supersedes,omitempty"`
}

// RegisterResponse is the reply.
type RegisterResponse struct {
	HeartbeatMS int64  `json:"heartbeat_ms"`
	LeaseMS     int64  `json:"lease_ms"`
	Epoch       string `json:"epoch"`
}

// StoppedDTO names an attempt the agent stopped.
type StoppedDTO struct {
	AttemptID string `json:"attempt_id"`
	Reason    string `json:"reason"`
}

// HeartbeatRequest is POST /v1/sessions/{sid}/heartbeats.
type HeartbeatRequest struct {
	Seq     int64        `json:"seq"`
	Holding []string     `json:"holding"`
	Started []string     `json:"started"`
	Stopped []StoppedDTO `json:"stopped"`
	Free    CapacityDTO  `json:"free"`
}

// HeartbeatResponse is the reply. The lease is a duration, never a wall-clock time.
type HeartbeatResponse struct {
	Accepted bool     `json:"accepted"`
	Stop     []string `json:"stop"`
	LeaseMS  int64    `json:"lease_ms"`
	Draining bool     `json:"draining"`
	// DrainMS is the time left until the drain deadline, when draining.
	DrainMS int64 `json:"drain_ms"`
}

// ClaimRequest is PUT /v1/sessions/{sid}/claims/{cid}.
type ClaimRequest struct {
	Free CapacityDTO `json:"free"`
}

// BlobRefDTO is one blob a grant needs.
type BlobRefDTO struct {
	Role   string    `json:"role"`
	Name   string    `json:"name,omitempty"`
	Digest string    `json:"digest"`
	Size   int64     `json:"size"`
	Get    SignedDTO `json:"get"`
}

// GrantDTO is one grant.
type GrantDTO struct {
	AttemptID       string          `json:"attempt_id"`
	Spec            json.RawMessage `json:"spec"`
	LeaseMS         int64           `json:"lease_ms"`
	StageBudgetMS   int64           `json:"stage_budget_ms"`
	RunBudgetMS     int64           `json:"run_budget_ms"`
	CollectBudgetMS int64           `json:"collect_budget_ms"`
	Blobs           []BlobRefDTO    `json:"blobs"`
	BootArgs        string          `json:"boot_args"`
}

// ClaimResponse lists the grants.
type ClaimResponse struct {
	Grants []GrantDTO `json:"grants"`
}

// SessionRequest carries the caller's session.
type SessionRequest struct {
	SessionID string `json:"session_id"`
}

// UploadsRequest is POST /v1/attempts/{aid}/uploads.
type UploadsRequest struct {
	SessionID string   `json:"session_id"`
	Names     []string `json:"names"`
}

// UploadsResponse maps names to signed PUTs.
type UploadsResponse struct {
	Uploads map[string]SignedDTO `json:"uploads"`
}

// CompleteResponse is the definite answer to Complete.
type CompleteResponse struct {
	Recorded bool            `json:"recorded"`
	Result   json.RawMessage `json:"result,omitempty"`
}
