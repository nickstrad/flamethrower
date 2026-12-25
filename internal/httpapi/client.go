package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/domain"
)

// Client is the typed client for flamed. One Client serves either the agent (with the
// join token) or the CLI (with the API token).
type Client struct {
	Base  string
	Token string
	HTTP  *http.Client
}

// NewClient builds a client with bounded timeouts.
func NewClient(base, token string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), Token: token, HTTP: &http.Client{Timeout: 90 * time.Second}}
}

// APIError is an error answered by flamed in the one error shape.
type APIError struct {
	Status int
	Body   ErrorDTO
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s (%s): %s", e.Body.Code, e.Body.Kind, e.Body.Message)
}

func (e *APIError) Unwrap() error {
	switch e.Body.Kind {
	case "validation":
		return domain.ErrValidation
	case "conflict":
		return domain.ErrConflict
	case "not_found":
		return domain.ErrNotFound
	case "overload":
		return domain.ErrOverload
	}
	return domain.ErrInfrastructure
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %s %s: %v", domain.ErrInfrastructure, method, path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("%w: read response: %v", domain.ErrInfrastructure, err)
	}
	if resp.StatusCode != http.StatusOK {
		var eb ErrorBody
		if json.Unmarshal(b, &eb) != nil || eb.Error.Kind == "" {
			eb.Error = ErrorDTO{Kind: "infrastructure", Code: "http_" + fmt.Sprint(resp.StatusCode), Message: http.StatusText(resp.StatusCode)}
		}
		if eb.Error.Code == "fenced" || eb.Error.Code == "node_busy" {
			reason := eb.Error.Reason
			if eb.Error.Code == "node_busy" {
				reason = agent.FenceNodeBusy
			}
			return &agent.FencedError{Reason: reason}
		}
		return &APIError{Status: resp.StatusCode, Body: eb.Error}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("%w: decode response: %v", domain.ErrInfrastructure, err)
	}
	return nil
}

// ---- agent.ControlPlane ----

var _ agent.ControlPlane = (*Client)(nil)

func (c *Client) Register(ctx context.Context, req agent.RegisterReq) (agent.RegisterResp, error) {
	in := RegisterRequest{Name: req.Name, Arch: req.Arch, Capabilities: req.Capabilities, FCVersion: req.FCVersion,
		Capacity: CapacityDTO(req.Capacity)}
	if req.Capabilities == nil {
		in.Capabilities = []string{}
	}
	if req.Supersedes != nil {
		in.Supersedes = req.Supersedes.String()
	}
	var out RegisterResponse
	if err := c.do(ctx, "PUT", "/v1/nodes/"+req.NodeID.String()+"/sessions/"+req.SessionID.String(), in, &out); err != nil {
		return agent.RegisterResp{}, err
	}
	return agent.RegisterResp{Heartbeat: time.Duration(out.HeartbeatMS) * time.Millisecond,
		Lease: time.Duration(out.LeaseMS) * time.Millisecond, Epoch: out.Epoch}, nil
}

func ids(as []domain.AttemptID) []string {
	out := make([]string, 0, len(as))
	for _, a := range as {
		out = append(out, a.String())
	}
	return out
}

func (c *Client) Heartbeat(ctx context.Context, req agent.HeartbeatReq) (agent.HeartbeatResp, error) {
	in := HeartbeatRequest{Seq: req.Seq, Holding: ids(req.Holding), Started: ids(req.Started), Stopped: []StoppedDTO{},
		Free: CapacityDTO(req.Free)}
	for _, s := range req.Stopped {
		in.Stopped = append(in.Stopped, StoppedDTO{AttemptID: s.AttemptID.String(), Reason: s.Reason})
	}
	var out HeartbeatResponse
	if err := c.do(ctx, "POST", "/v1/sessions/"+req.SessionID.String()+"/heartbeats", in, &out); err != nil {
		return agent.HeartbeatResp{}, err
	}
	stop, err := parseAttempts(out.Stop)
	if err != nil {
		return agent.HeartbeatResp{}, err
	}
	return agent.HeartbeatResp{Accepted: out.Accepted, Stop: stop, Lease: time.Duration(out.LeaseMS) * time.Millisecond,
		Draining: out.Draining, DrainIn: time.Duration(out.DrainMS) * time.Millisecond}, nil
}

func agentSigned(s SignedDTO) agent.SignedURL {
	u := agent.SignedURL{Method: s.Method, URL: s.URL, Headers: s.Headers}
	if s.Head != nil {
		h := agentSigned(*s.Head)
		u.Head = &h
	}
	return u
}

func (c *Client) Claim(ctx context.Context, sid domain.SessionID, cid domain.ClaimID, free agent.Capacity) ([]agent.Grant, error) {
	var out ClaimResponse
	if err := c.do(ctx, "PUT", "/v1/sessions/"+sid.String()+"/claims/"+cid.String(), ClaimRequest{Free: CapacityDTO(free)}, &out); err != nil {
		return nil, err
	}
	grants := make([]agent.Grant, 0, len(out.Grants))
	for _, g := range out.Grants {
		aid, err := domain.ParseAttemptID(g.AttemptID)
		if err != nil {
			return nil, fmt.Errorf("%w: grant: %v", domain.ErrInfrastructure, err)
		}
		spec, err := domain.DecodeSpec(g.Spec)
		if err != nil {
			return nil, fmt.Errorf("%w: grant spec: %v", domain.ErrInfrastructure, err)
		}
		ag := agent.Grant{AttemptID: aid, Spec: spec, Lease: ms(g.LeaseMS), StageBudget: ms(g.StageBudgetMS),
			RunBudget: ms(g.RunBudgetMS), CollectBudget: ms(g.CollectBudgetMS), BootArgs: g.BootArgs}
		for _, b := range g.Blobs {
			d, err := domain.ParseDigest(b.Digest)
			if err != nil {
				return nil, fmt.Errorf("%w: grant blob: %v", domain.ErrInfrastructure, err)
			}
			ag.Blobs = append(ag.Blobs, agent.BlobRef{Role: b.Role, Name: b.Name, Digest: d, Size: b.Size, Get: agentSigned(b.Get)})
		}
		grants = append(grants, ag)
	}
	return grants, nil
}

func ms(v int64) time.Duration { return time.Duration(v) * time.Millisecond }

func (c *Client) Uploads(ctx context.Context, sid domain.SessionID, aid domain.AttemptID, names []string) (map[string]agent.SignedURL, error) {
	var out UploadsResponse
	if err := c.do(ctx, "POST", "/v1/attempts/"+aid.String()+"/uploads", UploadsRequest{SessionID: sid.String(), Names: names}, &out); err != nil {
		return nil, err
	}
	m := map[string]agent.SignedURL{}
	for k, v := range out.Uploads {
		m[k] = agentSigned(v)
	}
	return m, nil
}

func (c *Client) Complete(ctx context.Context, sid domain.SessionID, aid domain.AttemptID) (agent.CompleteResp, error) {
	var out CompleteResponse
	if err := c.do(ctx, "POST", "/v1/attempts/"+aid.String()+"/complete", SessionRequest{SessionID: sid.String()}, &out); err != nil {
		return agent.CompleteResp{}, err
	}
	r := agent.CompleteResp{Recorded: out.Recorded}
	if len(out.Result) > 0 {
		res, err := domain.DecodeResult(out.Result)
		if err == nil {
			r.Result = &res
		}
	}
	return r, nil
}

func (c *Client) Release(ctx context.Context, sid domain.SessionID, aid domain.AttemptID) error {
	return c.do(ctx, "POST", "/v1/attempts/"+aid.String()+"/release", SessionRequest{SessionID: sid.String()}, nil)
}

func (c *Client) Deregister(ctx context.Context, sid domain.SessionID) error {
	return c.do(ctx, "DELETE", "/v1/sessions/"+sid.String(), nil, nil)
}

// ---- CLI ----

// Submit sends a job.
func (c *Client) Submit(ctx context.Context, id domain.JobID, req SubmitRequest) (SubmitResponse, error) {
	var out SubmitResponse
	err := c.do(ctx, "PUT", "/v1/jobs/"+id.String(), req, &out)
	return out, err
}

// Cancel cancels a job and returns the published result.
func (c *Client) Cancel(ctx context.Context, id domain.JobID) (domain.Result, error) {
	var out CancelResponse
	if err := c.do(ctx, "POST", "/v1/jobs/"+id.String()+"/cancel", nil, &out); err != nil {
		return domain.Result{}, err
	}
	return domain.DecodeResult(out.Result)
}

// Job reads one job.
func (c *Client) Job(ctx context.Context, id domain.JobID) (JobDTO, error) {
	var out JobDTO
	err := c.do(ctx, "GET", "/v1/jobs/"+id.String(), nil, &out)
	return out, err
}

// Jobs pages through jobs.
func (c *Client) Jobs(ctx context.Context, after string, limit int) (JobListResponse, error) {
	return c.JobsInState(ctx, "", after, limit)
}

// JobsInState pages through jobs in one state ("" lists every job).
func (c *Client) JobsInState(ctx context.Context, state, after string, limit int) (JobListResponse, error) {
	var out JobListResponse
	q := url.Values{}
	if state != "" {
		q.Set("state", state)
	}
	q.Set("after", after)
	q.Set("limit", strconv.Itoa(limit))
	err := c.do(ctx, "GET", "/v1/jobs?"+q.Encode(), nil, &out)
	return out, err
}

// AttemptFiles reads signed GETs for one attempt's stored files.
func (c *Client) AttemptFiles(ctx context.Context, id domain.JobID, aid domain.AttemptID) (AttemptFilesResponse, error) {
	var out AttemptFilesResponse
	err := c.do(ctx, "GET", "/v1/jobs/"+id.String()+"/attempts/"+aid.String()+"/files", nil, &out)
	return out, err
}

// Events reads a job's history.
func (c *Client) Events(ctx context.Context, id domain.JobID) ([]EventDTO, error) {
	var out EventsResponse
	err := c.do(ctx, "GET", "/v1/jobs/"+id.String()+"/events", nil, &out)
	return out.Events, err
}

// Result reads a terminal job's result and signed URLs.
func (c *Client) Result(ctx context.Context, id domain.JobID) (ResultResponse, error) {
	var out ResultResponse
	err := c.do(ctx, "GET", "/v1/jobs/"+id.String()+"/result", nil, &out)
	return out, err
}

// Nodes lists nodes.
func (c *Client) Nodes(ctx context.Context) ([]NodeDTO, error) {
	var out NodesResponse
	err := c.do(ctx, "GET", "/v1/nodes", nil, &out)
	return out.Nodes, err
}

// Drain drains a node.
func (c *Client) Drain(ctx context.Context, id domain.NodeID) error {
	return c.do(ctx, "POST", "/v1/nodes/"+id.String()+"/drain", nil, nil)
}

// Evict evicts a node's session.
func (c *Client) Evict(ctx context.Context, id domain.NodeID) error {
	return c.do(ctx, "POST", "/v1/nodes/"+id.String()+"/evict", nil, nil)
}

// BlobUploads asks for signed PUTs.
func (c *Client) BlobUploads(ctx context.Context, ds []string) ([]BlobUploadDTO, error) {
	var out BlobUploadsResponse
	err := c.do(ctx, "POST", "/v1/blobs/uploads", BlobUploadsRequest{Digests: ds}, &out)
	return out.Uploads, err
}

// PutTag publishes or moves a tag.
func (c *Client) PutTag(ctx context.Context, name, tag string, req PutTagRequest) (PutTagResponse, error) {
	var out PutTagResponse
	err := c.do(ctx, "PUT", "/v1/images/"+name+"/tags/"+tag, req, &out)
	return out, err
}

// GetTag reads a tag.
func (c *Client) GetTag(ctx context.Context, name, tag string) (PutTagResponse, error) {
	var out PutTagResponse
	err := c.do(ctx, "GET", "/v1/images/"+name+"/tags/"+tag, nil, &out)
	return out, err
}

// Images reads one page of GET /v1/images (name "" lists every image).
func (c *Client) Images(ctx context.Context, name, after string, limit int) (ImageListResponse, error) {
	var out ImageListResponse
	q := url.Values{}
	if name != "" {
		q.Set("name", name)
	}
	if after != "" {
		q.Set("after", after)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/images"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	err := c.do(ctx, "GET", path, nil, &out)
	return out, err
}

// IsNotFound reports whether err is a not-found answer.
func IsNotFound(err error) bool { return errors.Is(err, domain.ErrNotFound) }
