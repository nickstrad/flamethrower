package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
)

// ServerConfig configures the API.
type ServerConfig struct {
	JoinToken      string        // agents present it; "" disables the check (tests)
	APIToken       string        // the CLI presents it; "" disables the check (tests)
	RequestTimeout time.Duration // per-request deadline
	MaxBody        int64
	Admit          AdmitConfig
	Now            func() time.Time // admission clock; nil means time.Now
}

// Server serves /v1/.
type Server struct {
	svc *control.Service
	cfg ServerConfig
	log *slog.Logger
	mux *http.ServeMux

	clientAdm, submitAdm *Admission // nil: unbounded
}

// NewServer builds the handler.
func NewServer(svc *control.Service, cfg ServerConfig, log *slog.Logger) *Server {
	if cfg.RequestTimeout == 0 {
		cfg.RequestTimeout = 60 * time.Second
	}
	if cfg.MaxBody == 0 {
		cfg.MaxBody = 1 << 20
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	s := &Server{svc: svc, cfg: cfg, log: log, mux: http.NewServeMux()}
	if a := cfg.Admit; a.MaxSubmits > 0 || a.SubmitRate > 0 {
		s.submitAdm = NewAdmission(a.MaxSubmits, a.SubmitRate, a.SubmitBurst, cfg.Now)
	}
	if cfg.Admit.MaxClient > 0 {
		s.clientAdm = NewAdmission(cfg.Admit.MaxClient, 0, 0, cfg.Now)
	}
	api, agent := s.cfg.APIToken, s.cfg.JoinToken
	s.handle("PUT /v1/jobs/{job_id}", api, s.submit, s.clientAdm, s.submitAdm)
	s.handle("POST /v1/jobs/{job_id}/cancel", api, s.cancel, s.clientAdm)
	s.handle("GET /v1/jobs", api, s.listJobs, s.clientAdm)
	s.handle("GET /v1/jobs/{job_id}", api, s.getJob, s.clientAdm)
	s.handle("GET /v1/jobs/{job_id}/events", api, s.events, s.clientAdm)
	s.handle("GET /v1/jobs/{job_id}/result", api, s.result, s.clientAdm)
	s.handle("GET /v1/jobs/{job_id}/attempts/{attempt_id}/logs", api, s.logSegments, s.clientAdm)
	s.handle("GET /v1/jobs/{job_id}/attempts/{attempt_id}/files", api, s.attemptFiles, s.clientAdm)
	s.handle("GET /v1/nodes", api, s.nodes, s.clientAdm)
	s.handle("GET /v1/gc", api, s.gcReport, s.clientAdm)
	s.handle("GET /v1/status", api, s.status, s.clientAdm)
	s.handle("POST /v1/nodes/{node_id}/drain", api, s.drain, s.clientAdm)
	s.handle("POST /v1/nodes/{node_id}/evict", api, s.evict, s.clientAdm)
	s.handle("POST /v1/blobs/uploads", api, s.blobUploads, s.clientAdm)
	s.handle("PUT /v1/images/{name}/tags/{tag}", api, s.putTag, s.clientAdm)
	s.handle("GET /v1/images/{name}/tags/{tag}", api, s.getTag, s.clientAdm)
	s.handle("GET /v1/images", api, s.listImages, s.clientAdm)
	s.handle("PUT /v1/nodes/{node_id}/sessions/{session_id}", agent, s.register)
	s.handle("POST /v1/sessions/{session_id}/heartbeats", agent, s.heartbeat)
	s.handle("PUT /v1/sessions/{session_id}/claims/{claim_id}", agent, s.claim)
	s.handle("DELETE /v1/sessions/{session_id}", agent, s.deregister)
	s.handle("POST /v1/attempts/{attempt_id}/uploads", agent, s.uploads)
	s.handle("POST /v1/attempts/{attempt_id}/complete", agent, s.complete)
	s.handle("POST /v1/attempts/{attempt_id}/release", agent, s.release)
	// Health checks the dependencies, bounded: 200 when Postgres and the bucket answer,
	// 503 naming the one that does not.
	s.mux.HandleFunc("GET /v1/healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		pg, bucket := svc.Health(ctx)
		out := map[string]string{"status": "ok", "epoch": svc.Epoch().String(), "postgres": "ok", "bucket": "ok"}
		code := http.StatusOK
		if pg != nil {
			out["status"], out["postgres"], code = "degraded", pg.Error(), http.StatusServiceUnavailable
		}
		if bucket != nil {
			out["status"], out["bucket"], code = "degraded", bucket.Error(), http.StatusServiceUnavailable
		}
		writeJSON(w, code, out)
	})
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

type handlerFunc func(ctx context.Context, r *http.Request) (any, error)

func (s *Server) handle(pattern, token string, h handlerFunc, adms ...*Admission) {
	inner := func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxBody)
		ctx, cancel := context.WithTimeout(r.Context(), s.cfg.RequestTimeout)
		defer cancel()
		out, err := h(ctx, r)
		if err != nil {
			s.writeErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
	limited := limit(inner, adms...)
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if token != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				writeJSON(w, http.StatusUnauthorized, ErrorBody{ErrorDTO{Kind: "validation", Code: "unauthorized", Message: "missing or wrong token"}})
				return
			}
		}
		limited(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func (s *Server) writeErr(w http.ResponseWriter, r *http.Request, err error) {
	e := ErrorDTO{Kind: domain.Kind(err), Code: domain.Kind(err), Message: err.Error()}
	var ce *control.CodedError
	if errors.As(err, &ce) {
		e.Code, e.Message = ce.Code, ce.Msg
	}
	var fe *control.FencedError
	if errors.As(err, &fe) {
		e.Code, e.Reason = "fenced", fe.Reason
		if fe.Reason == control.FenceNodeBusy {
			e.Code = "node_busy"
		}
	}
	status := http.StatusBadGateway
	switch e.Kind {
	case "validation":
		status = http.StatusBadRequest
	case "conflict":
		status = http.StatusConflict
	case "not_found":
		status = http.StatusNotFound
	case "overload":
		status, e.Retryable = http.StatusTooManyRequests, true
	default:
		e.Retryable = true
		if errors.Is(err, context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		s.log.Warn("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		e.Message = "infrastructure error" // never leak upstream details
	}
	writeJSON(w, status, ErrorBody{e})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: body: %v", domain.ErrValidation, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("%w: trailing data after body", domain.ErrValidation)
	}
	return nil
}

func pathJob(r *http.Request) (domain.JobID, error) {
	id, err := domain.ParseJobID(r.PathValue("job_id"))
	if err != nil {
		return id, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	return id, nil
}

func pathSession(r *http.Request) (domain.SessionID, error) {
	id, err := domain.ParseSessionID(r.PathValue("session_id"))
	if err != nil {
		return id, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	return id, nil
}

func pathAttempt(r *http.Request) (domain.AttemptID, error) {
	id, err := domain.ParseAttemptID(r.PathValue("attempt_id"))
	if err != nil {
		return id, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	return id, nil
}

func pathNode(r *http.Request) (domain.NodeID, error) {
	id, err := domain.ParseNodeID(r.PathValue("node_id"))
	if err != nil {
		return id, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	return id, nil
}

func signedDTO(s control.Signed) SignedDTO {
	d := SignedDTO{Method: s.Method, URL: s.URL, Headers: s.Headers}
	if s.Head != nil {
		h := signedDTO(*s.Head)
		d.Head = &h
	}
	return d
}

// ---- CLI routes ----

func (s *Server) submit(ctx context.Context, r *http.Request) (any, error) {
	id, err := pathJob(r)
	if err != nil {
		return nil, err
	}
	var req SubmitRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	name, tag, ok := strings.Cut(req.Image, ":")
	if !ok {
		return nil, fmt.Errorf("%w: image must be name:tag", domain.ErrValidation)
	}
	jr := domain.JobRequest{Image: domain.ImageName{Name: name, Tag: tag}, Command: req.Command, Env: req.Env,
		Resources: domain.Resources(req.Resources), TimeoutS: req.TimeoutS, MaxAttempts: req.MaxAttempts, Arch: req.Arch}
	for _, in := range req.Inputs {
		d, err := domain.ParseDigest(in.Digest)
		if err != nil {
			return nil, fmt.Errorf("%w: input %s: %v", domain.ErrValidation, in.Name, err)
		}
		jr.Inputs = append(jr.Inputs, domain.Input{Name: in.Name, Digest: d, Size: in.Size})
	}
	spec, err := s.svc.Submit(ctx, id, jr)
	if err != nil {
		return nil, err
	}
	return SubmitResponse{JobID: id.String(), Spec: domain.Encode(spec)}, nil
}

func (s *Server) cancel(ctx context.Context, r *http.Request) (any, error) {
	id, err := pathJob(r)
	if err != nil {
		return nil, err
	}
	res, err := s.svc.Cancel(ctx, id)
	if err != nil {
		return nil, err
	}
	return CancelResponse{Result: domain.Encode(res)}, nil
}

func jobDTO(row control.JobRow) JobDTO {
	d := JobDTO{JobID: row.JobID.String(), State: string(row.State), AcceptedAt: row.AcceptedAt, Charged: row.Charged,
		Dispatched: row.Dispatched, Executions: row.Executions, MaxAttempt: row.MaxAttempts, Reason: row.Reason,
		Winner: row.Winner, ExitCode: row.ExitCode}
	if row.State.Terminal() {
		d.Result = row.Decision
	}
	return d
}

func attemptDTO(a control.AttemptRow) AttemptDTO {
	return AttemptDTO{AttemptID: a.AttemptID.String(), Ordinal: a.Ordinal, NodeID: a.NodeID.String(),
		SessionID: a.SessionID.String(), State: string(a.State), Reason: a.Reason, ExitCode: a.ExitCode,
		GrantedAt: a.GrantedAt, LeaseExpiresAt: a.LeaseExpiresAt, DeadlineAt: a.DeadlineAt,
		StopRequested: a.StopRequested, Settled: a.Settled}
}

// listJobs pages through jobs: ?state= (optional, one job state), ?after= (the last job
// ID of the previous page), ?limit= (1-500, default 100).
func (s *Server) listJobs(ctx context.Context, r *http.Request) (any, error) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	rows, err := s.svc.ListJobsInState(ctx, domain.JobState(q.Get("state")), q.Get("after"), limit)
	if err != nil {
		return nil, err
	}
	out := JobListResponse{Jobs: []JobDTO{}}
	for _, row := range rows {
		out.Jobs = append(out.Jobs, jobDTO(row))
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if len(rows) == limit {
		out.Next = rows[len(rows)-1].JobID.String()
	}
	return out, nil
}

func (s *Server) getJob(ctx context.Context, r *http.Request) (any, error) {
	id, err := pathJob(r)
	if err != nil {
		return nil, err
	}
	v, err := s.svc.GetJob(ctx, id)
	if err != nil {
		return nil, err
	}
	d := jobDTO(v.Row)
	d.Spec = v.Row.Spec
	d.WaitReason = v.WaitReason
	d.Attempts = []AttemptDTO{}
	for _, a := range v.Attempts {
		d.Attempts = append(d.Attempts, attemptDTO(a))
	}
	return d, nil
}

func (s *Server) events(ctx context.Context, r *http.Request) (any, error) {
	id, err := pathJob(r)
	if err != nil {
		return nil, err
	}
	es, err := s.svc.Events(ctx, id)
	if err != nil {
		return nil, err
	}
	out := EventsResponse{Events: []EventDTO{}}
	for _, e := range es {
		out.Events = append(out.Events, EventDTO{At: e.At, Actor: e.Actor, From: e.From, To: e.To, Reason: e.Reason,
			AttemptID: e.AttemptID, NodeID: e.NodeID})
	}
	return out, nil
}

func (s *Server) result(ctx context.Context, r *http.Request) (any, error) {
	id, err := pathJob(r)
	if err != nil {
		return nil, err
	}
	res, err := s.svc.Result(ctx, id)
	if err != nil {
		return nil, err
	}
	out := ResultResponse{Result: domain.Encode(res.Result), Logs: []SignedDTO{}}
	if res.Output != nil {
		o := signedDTO(*res.Output)
		out.Output = &o
	}
	if res.Outcome != nil {
		o := signedDTO(*res.Outcome)
		out.Outcome = &o
	}
	for _, l := range res.Logs {
		out.Logs = append(out.Logs, signedDTO(l))
	}
	return out, nil
}

func (s *Server) attemptFiles(ctx context.Context, r *http.Request) (any, error) {
	id, err := pathJob(r)
	if err != nil {
		return nil, err
	}
	aid, err := pathAttempt(r)
	if err != nil {
		return nil, err
	}
	f, err := s.svc.AttemptFiles(ctx, id, aid)
	if err != nil {
		return nil, err
	}
	if !f.Files() {
		return nil, &control.CodedError{Kind: domain.ErrNotFound, Code: "no_attempt_files",
			Msg: fmt.Sprintf("no files of attempt %s of job %s are stored", aid, id)}
	}
	out := AttemptFilesResponse{AttemptID: aid.String(), Logs: []SignedDTO{}}
	if f.Output != nil {
		o := signedDTO(*f.Output)
		out.Output = &o
	}
	if f.Outcome != nil {
		o := signedDTO(*f.Outcome)
		out.Outcome = &o
	}
	for _, l := range f.Logs {
		out.Logs = append(out.Logs, signedDTO(l))
	}
	return out, nil
}

func (s *Server) nodes(ctx context.Context, r *http.Request) (any, error) {
	ns, err := s.svc.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	out := NodesResponse{Nodes: []NodeDTO{}}
	for _, n := range ns {
		out.Nodes = append(out.Nodes, nodeDTO(n))
	}
	return out, nil
}

func (s *Server) drain(ctx context.Context, r *http.Request) (any, error) {
	id, err := pathNode(r)
	if err != nil {
		return nil, err
	}
	return map[string]string{"node_id": id.String()}, s.svc.Drain(ctx, id)
}

func (s *Server) evict(ctx context.Context, r *http.Request) (any, error) {
	id, err := pathNode(r)
	if err != nil {
		return nil, err
	}
	return map[string]string{"node_id": id.String()}, s.svc.Evict(ctx, id)
}

func (s *Server) blobUploads(ctx context.Context, r *http.Request) (any, error) {
	var req BlobUploadsRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	var ds []domain.Digest
	for _, d := range req.Digests {
		v, err := domain.ParseDigest(d)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
		}
		ds = append(ds, v)
	}
	ups, err := s.svc.BlobUploads(ctx, ds)
	if err != nil {
		return nil, err
	}
	out := BlobUploadsResponse{Uploads: []BlobUploadDTO{}}
	for _, u := range ups {
		d := BlobUploadDTO{Digest: u.Digest.String(), Present: u.Present}
		if u.Put != nil {
			p := signedDTO(*u.Put)
			d.Put = &p
		}
		if u.Get != nil {
			g := signedDTO(*u.Get)
			d.Get = &g
		}
		out.Uploads = append(out.Uploads, d)
	}
	return out, nil
}

func (s *Server) putTag(ctx context.Context, r *http.Request) (any, error) {
	var req PutTagRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	m := domain.Manifest{Version: 1, Name: r.PathValue("name"), Tag: r.PathValue("tag"), InitContract: req.InitContract,
		Archs: map[string]domain.ArchImage{}}
	for a, im := range req.Archs {
		k, err := domain.ParseDigest(im.Kernel)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
		}
		rf, err := domain.ParseDigest(im.Rootfs)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
		}
		m.Archs[a] = domain.ArchImage{Kernel: k, Rootfs: rf, BootArgs: im.BootArgs}
	}
	var expect *domain.Digest
	if req.Expect != "" {
		d, err := domain.ParseDigest(req.Expect)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
		}
		expect = &d
	}
	d, err := s.svc.PutTag(ctx, m, expect)
	if err != nil {
		return nil, err
	}
	return PutTagResponse{Digest: d.String(), Manifest: domain.Encode(m)}, nil
}

func (s *Server) getTag(ctx context.Context, r *http.Request) (any, error) {
	ref, err := domain.NewImageRef(r.PathValue("name"), r.PathValue("tag"))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	m, err := s.svc.GetTag(ctx, ref)
	if err != nil {
		return nil, err
	}
	b := domain.Encode(m)
	return PutTagResponse{Digest: domain.DigestOf(b).String(), Manifest: b}, nil
}

// listImages pages through tags: ?name= (optional), ?after=name:tag, ?limit= (1-500,
// default 100).
func (s *Server) listImages(ctx context.Context, r *http.Request) (any, error) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	tags, next, err := s.svc.ListImages(ctx, q.Get("name"), q.Get("after"), limit)
	if err != nil {
		return nil, err
	}
	out := ImageListResponse{Images: []ImageTagDTO{}, Next: next}
	for _, t := range tags {
		out.Images = append(out.Images, ImageTagDTO{Name: t.Ref.Name, Tag: t.Ref.Tag, Digest: t.Digest.String(),
			Archs: t.Archs, Written: t.Written.UTC()})
	}
	return out, nil
}

// ---- agent routes ----

func (s *Server) register(ctx context.Context, r *http.Request) (any, error) {
	nid, err := pathNode(r)
	if err != nil {
		return nil, err
	}
	sid, err := pathSession(r)
	if err != nil {
		return nil, err
	}
	var req RegisterRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	in := control.RegisterInput{NodeID: nid, SessionID: sid, Name: req.Name, Arch: req.Arch,
		Capabilities: req.Capabilities, FCVersion: req.FCVersion, Capacity: control.Capacity(req.Capacity)}
	if req.Supersedes != "" {
		sup, err := domain.ParseSessionID(req.Supersedes)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
		}
		in.Supersedes = &sup
	}
	ans, err := s.svc.Register(ctx, in)
	if err != nil {
		return nil, err
	}
	return RegisterResponse{HeartbeatMS: ans.Heartbeat.Milliseconds(), LeaseMS: ans.Lease.Milliseconds(), Epoch: ans.Epoch.String()}, nil
}

func parseAttempts(ss []string) ([]domain.AttemptID, error) {
	out := make([]domain.AttemptID, 0, len(ss))
	for _, s := range ss {
		a, err := domain.ParseAttemptID(s)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
		}
		out = append(out, a)
	}
	return out, nil
}

func (s *Server) heartbeat(ctx context.Context, r *http.Request) (any, error) {
	sid, err := pathSession(r)
	if err != nil {
		return nil, err
	}
	var req HeartbeatRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	hr := control.HeartbeatReq{SessionID: sid, Seq: req.Seq}
	if hr.Holding, err = parseAttempts(req.Holding); err != nil {
		return nil, err
	}
	if hr.Started, err = parseAttempts(req.Started); err != nil {
		return nil, err
	}
	for _, st := range req.Stopped {
		a, err := domain.ParseAttemptID(st.AttemptID)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
		}
		hr.Stopped = append(hr.Stopped, control.StoppedAttempt{AttemptID: a, Reason: st.Reason})
	}
	ans, err := s.svc.Heartbeat(ctx, hr)
	if err != nil {
		return nil, err
	}
	out := HeartbeatResponse{Accepted: ans.Accepted, Stop: []string{}, LeaseMS: ans.Lease.Milliseconds(), Draining: ans.Draining,
		DrainMS: ans.DrainIn.Milliseconds()}
	for _, a := range ans.Stop {
		out.Stop = append(out.Stop, a.String())
	}
	return out, nil
}

func (s *Server) claim(ctx context.Context, r *http.Request) (any, error) {
	sid, err := pathSession(r)
	if err != nil {
		return nil, err
	}
	cid, err := domain.ParseClaimID(r.PathValue("claim_id"))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	var req ClaimRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	grants, err := s.svc.Claim(ctx, sid, cid, control.Capacity(req.Free))
	if err != nil {
		return nil, err
	}
	out := ClaimResponse{Grants: []GrantDTO{}}
	for _, g := range grants {
		d := GrantDTO{AttemptID: g.AttemptID.String(), Spec: g.SpecBytes, LeaseMS: g.Lease.Milliseconds(),
			StageBudgetMS: g.StageBudget.Milliseconds(), RunBudgetMS: g.RunBudget.Milliseconds(),
			CollectBudgetMS: g.CollectBudget.Milliseconds(), BootArgs: g.BootArgs, Blobs: []BlobRefDTO{}}
		for _, b := range g.Blobs {
			d.Blobs = append(d.Blobs, BlobRefDTO{Role: b.Role, Name: b.Name, Digest: b.Digest.String(), Size: b.Size, Get: signedDTO(b.Get)})
		}
		out.Grants = append(out.Grants, d)
	}
	return out, nil
}

func (s *Server) deregister(ctx context.Context, r *http.Request) (any, error) {
	sid, err := pathSession(r)
	if err != nil {
		return nil, err
	}
	return map[string]string{"session_id": sid.String()}, s.svc.Deregister(ctx, sid)
}

func (s *Server) uploads(ctx context.Context, r *http.Request) (any, error) {
	aid, err := pathAttempt(r)
	if err != nil {
		return nil, err
	}
	var req UploadsRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	sid, err := domain.ParseSessionID(req.SessionID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	ups, err := s.svc.Uploads(ctx, sid, aid, req.Names)
	if err != nil {
		return nil, err
	}
	out := UploadsResponse{Uploads: map[string]SignedDTO{}}
	for k, v := range ups {
		out.Uploads[k] = signedDTO(v)
	}
	return out, nil
}

func (s *Server) complete(ctx context.Context, r *http.Request) (any, error) {
	aid, err := pathAttempt(r)
	if err != nil {
		return nil, err
	}
	var req SessionRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	ans, err := s.svc.Complete(ctx, aid)
	if err != nil {
		return nil, err
	}
	out := CompleteResponse{Recorded: ans.Recorded}
	if ans.Result != nil {
		out.Result = domain.Encode(*ans.Result)
	}
	return out, nil
}

func (s *Server) release(ctx context.Context, r *http.Request) (any, error) {
	aid, err := pathAttempt(r)
	if err != nil {
		return nil, err
	}
	var req SessionRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	sid, err := domain.ParseSessionID(req.SessionID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	return map[string]string{"attempt_id": aid.String()}, s.svc.Release(ctx, sid, aid)
}
