package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// RegisterInput is a register call (PLAN.md section 2.4).
type RegisterInput struct {
	NodeID       domain.NodeID
	SessionID    domain.SessionID
	Name         string
	Arch         string
	Capabilities []string
	FCVersion    string
	Capacity     Capacity
	Supersedes   *domain.SessionID
}

// RegisterAnswer is the reply.
type RegisterAnswer struct {
	Node      NodeRow
	Heartbeat time.Duration
	Lease     time.Duration
	Epoch     domain.EpochID
}

func registerHash(in RegisterInput) string {
	caps := append([]string(nil), in.Capabilities...)
	sort.Strings(caps)
	s := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%d/%d/%d", in.NodeID, in.SessionID, in.Name, in.Arch, strings.Join(caps, ","),
		in.FCVersion, in.Capacity.VCPUs, in.Capacity.MemMiB, in.Capacity.DiskMiB)
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Register registers a node session. A superseded session's live attempts go through
// the loss path before the answer.
func (s *Service) Register(ctx context.Context, in RegisterInput) (RegisterAnswer, error) {
	if in.NodeID.IsZero() || in.SessionID.IsZero() {
		return RegisterAnswer{}, errf(domain.ErrValidation, "node_id and session_id are required")
	}
	if in.Arch != domain.ArchAMD64 {
		return RegisterAnswer{}, errf(domain.ErrValidation, "arch %q", in.Arch)
	}
	if in.Name == "" || len(in.Name) > 128 || in.Capacity.VCPUs < 0 || in.Capacity.MemMiB < 0 || in.Capacity.DiskMiB < 0 {
		return RegisterAnswer{}, errf(domain.ErrValidation, "bad name or capacity")
	}
	node, lost, err := s.store.Register(ctx, RegisterReq{
		NodeID: in.NodeID, SessionID: in.SessionID, Name: in.Name, Arch: in.Arch, Capabilities: in.Capabilities,
		FCVersion: in.FCVersion, Capacity: in.Capacity, Supersedes: in.Supersedes, Hash: registerHash(in),
	}, s.clock.Now())
	if err != nil {
		return RegisterAnswer{}, err
	}
	for _, a := range lost {
		if err := s.settleLost(ctx, a); err != nil {
			s.log.Warn("loss path after takeover", "attempt_id", a.AttemptID.String(), "err", err)
		}
	}
	return RegisterAnswer{Node: node, Heartbeat: s.cfg.Heartbeat, Lease: s.cfg.Limits.Lease, Epoch: s.epoch}, nil
}

// HeartbeatAnswer is the reply to a heartbeat.
type HeartbeatAnswer struct {
	Accepted bool
	Stop     []domain.AttemptID
	Lease    time.Duration
	Draining bool
	// DrainIn is the time left until the node's drain deadline (zero when not
	// draining or already past it). A duration, never a wall-clock time.
	DrainIn time.Duration
}

// Heartbeat renews named leases and reports attempts to stop.
func (s *Service) Heartbeat(ctx context.Context, req HeartbeatReq) (HeartbeatAnswer, error) {
	if len(req.Holding) > 256 || len(req.Started) > 256 || len(req.Stopped) > 256 {
		return HeartbeatAnswer{}, errf(domain.ErrValidation, "too many attempts named")
	}
	res, err := s.store.Heartbeat(ctx, req, s.cfg.Limits, s.clock.Now())
	if err != nil {
		return HeartbeatAnswer{}, err
	}
	for _, a := range res.Lost {
		if err := s.settleLost(ctx, a); err != nil {
			s.log.Warn("loss path after stop", "attempt_id", a.AttemptID.String(), "err", err)
		}
	}
	ans := HeartbeatAnswer{Accepted: res.Accepted, Stop: res.Stop, Lease: s.cfg.Limits.Lease}
	if n, err := s.store.CheckSession(ctx, req.SessionID); err == nil {
		ans.Draining = n.State == NodeDraining
		if ans.Draining && n.DrainDeadline != nil {
			ans.DrainIn = max(n.DrainDeadline.Sub(s.clock.Now()), 0)
		}
	}
	return ans, nil
}

// BlobURL is a signed GET for one blob of a grant.
type BlobURL struct {
	Role   string        `json:"role"` // kernel, rootfs, input
	Name   string        `json:"name,omitempty"`
	Digest domain.Digest `json:"digest"`
	Size   int64         `json:"size"`
	Get    Signed        `json:"get"`
}

// GrantAnswer is one grant as the agent receives it.
type GrantAnswer struct {
	AttemptID domain.AttemptID
	Spec      domain.Spec
	SpecBytes []byte
	Lease     time.Duration
	// Budgets for the agent's local timers (PLAN.md section 2.4).
	StageBudget   time.Duration
	RunBudget     time.Duration
	CollectBudget time.Duration
	Blobs         []BlobURL
	BootArgs      string
}

// Claim grants work to a node session (PLAN.md section 2.4, Claim).
func (s *Service) Claim(ctx context.Context, sid domain.SessionID, cid domain.ClaimID, free Capacity) ([]GrantAnswer, error) {
	node, err := s.store.CheckSession(ctx, sid)
	if err != nil {
		return nil, err
	}
	grants, err := s.store.Claim(ctx, sid, cid, free, s.cfg.Limits, s.cfg.MaxGrants, s.clock.Now())
	if err != nil {
		return nil, err
	}
	out := make([]GrantAnswer, 0, len(grants))
	for _, g := range grants {
		spec, err := domain.DecodeSpec(g.Spec)
		if err != nil {
			return nil, fmt.Errorf("stored spec for %s unreadable: %w", g.Attempt.JobID, err)
		}
		img, ok := spec.Image.Archs[node.Arch]
		if !ok {
			return nil, fmt.Errorf("granted job %s has no %s image", spec.JobID, node.Arch)
		}
		ga := GrantAnswer{AttemptID: g.Attempt.AttemptID, Spec: spec, SpecBytes: g.Spec, Lease: s.cfg.Limits.Lease,
			StageBudget: s.cfg.Limits.StageBudget, RunBudget: time.Duration(spec.TimeoutS) * time.Second,
			CollectBudget: s.cfg.Limits.CollectBudget, BootArgs: img.BootArgs}
		add := func(role, name string, d domain.Digest, size int64) error {
			sg, err := s.obj.PresignGet(ctx, domain.BlobKey(d).String(), s.cfg.SignedTTL)
			if err != nil {
				return err
			}
			ga.Blobs = append(ga.Blobs, BlobURL{Role: role, Name: name, Digest: d, Size: size, Get: sg})
			return nil
		}
		for _, b := range []struct {
			role string
			d    domain.Digest
		}{{"kernel", img.Kernel}, {"rootfs", img.Rootfs}} {
			info, err := s.obj.Head(ctx, domain.BlobKey(b.d).String())
			if err != nil {
				return nil, err
			}
			if err := add(b.role, "", b.d, info.Size); err != nil {
				return nil, err
			}
		}
		for _, in := range spec.Inputs {
			if err := add("input", in.Name, in.Digest, in.Size); err != nil {
				return nil, err
			}
		}
		out = append(out, ga)
	}
	return out, nil
}

// Uploads returns signed create-if-absent PUT URLs for files under one attempt's prefix:
// "outcome.json", "output.tar", or "log/NNNNNN.log", each with a signed HEAD of the same
// key for the check that follows a 412 (PLAN.md section 2.3, D32).
func (s *Service) Uploads(ctx context.Context, sid domain.SessionID, aid domain.AttemptID, names []string) (map[string]Signed, error) {
	if len(names) > 64 {
		return nil, errf(domain.ErrValidation, "too many names")
	}
	a, err := s.store.GetAttempt(ctx, aid)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, coded(domain.ErrConflict, "unknown_attempt", "attempt %s is not known in this epoch", aid)
	}
	if err != nil {
		return nil, err
	}
	if a.SessionID != sid {
		return nil, &FencedError{Reason: FenceSuperseded}
	}
	out := map[string]Signed{}
	for _, n := range names {
		var k domain.Key
		switch {
		case n == "outcome.json":
			k = domain.OutcomeKey(a.JobID, aid)
		case n == "output.tar":
			k = domain.OutputKey(a.JobID, aid)
		default:
			pk, err := domain.ParseKey(domain.AttemptPrefix(a.JobID, aid) + n)
			if err != nil || pk.Kind != domain.KeyLogSegment {
				return nil, errf(domain.ErrValidation, "upload name %q", n)
			}
			k = pk
		}
		sg, err := s.obj.PresignPut(ctx, k.String(), s.cfg.SignedTTL, true)
		if err != nil {
			return nil, err
		}
		head, err := s.obj.PresignHead(ctx, k.String(), s.cfg.SignedTTL)
		if err != nil {
			return nil, err
		}
		sg.Head = &head
		out[n] = sg
	}
	return out, nil
}

// Release hands an attempt back (drain): ABANDONED, not charged (D10).
func (s *Service) Release(ctx context.Context, sid domain.SessionID, aid domain.AttemptID) error {
	job, att, err := s.store.Release(ctx, sid, aid, s.clock.Now())
	if err != nil {
		return err
	}
	if att.State == domain.AttemptAbandoned && !job.State.Terminal() && job.State != domain.JobFinalizing &&
		job.Dispatched >= job.MaxDispatches {
		if _, err := s.Decide(ctx, job.JobID, DecideProposal{Kind: "failure", Reason: domain.ReasonDispatchLimit}); err != nil && !isNotEligible(err) {
			return err
		}
	}
	return nil
}

// Deregister ends a session: DRAINING → LEFT.
func (s *Service) Deregister(ctx context.Context, sid domain.SessionID) error {
	lost, err := s.store.Deregister(ctx, sid, s.clock.Now())
	var fe *FencedError
	if errors.As(err, &fe) {
		return nil // idempotent: an ended session is already gone
	}
	if err != nil {
		return err
	}
	for _, a := range lost {
		if err := s.settleLost(ctx, a); err != nil {
			s.log.Warn("loss path after deregister", "attempt_id", a.AttemptID.String(), "err", err)
		}
	}
	return nil
}

// Drain moves a node to DRAINING: no new grants.
func (s *Service) Drain(ctx context.Context, nid domain.NodeID) error {
	now := s.clock.Now()
	return s.store.Drain(ctx, nid, now.Add(s.cfg.DrainGrace), now)
}

// Evict ends a node's session (the operator's override for a copied identity).
func (s *Service) Evict(ctx context.Context, nid domain.NodeID) error {
	lost, err := s.store.Evict(ctx, nid, s.clock.Now())
	if err != nil {
		return err
	}
	for _, a := range lost {
		if err := s.settleLost(ctx, a); err != nil {
			s.log.Warn("loss path after evict", "attempt_id", a.AttemptID.String(), "err", err)
		}
	}
	return nil
}

// ---- views ----

// JobView is a job for the API.
type JobView struct {
	Row        JobRow
	Spec       *domain.Spec
	Result     *domain.Result
	Attempts   []AttemptRow
	WaitReason string
}

// GetJob returns a job with its attempts and, if PENDING with no eligible node, why.
func (s *Service) GetJob(ctx context.Context, id domain.JobID) (JobView, error) {
	row, err := s.store.GetJob(ctx, id)
	if err != nil {
		return JobView{}, err
	}
	v := JobView{Row: row}
	if sp, err := domain.DecodeSpec(row.Spec); err == nil {
		v.Spec = &sp
	}
	if row.State.Terminal() {
		if r, err := domain.DecodeResult(row.Decision); err == nil {
			v.Result = &r
		}
	}
	if v.Attempts, err = s.store.JobAttempts(ctx, id); err != nil {
		return JobView{}, err
	}
	if row.State == domain.JobPending {
		nodes, err := s.store.ListNodes(ctx)
		if err != nil {
			return JobView{}, err
		}
		if !anyEligible(row, nodes) {
			v.WaitReason = domain.ReasonNoEligibleNode
		}
	}
	return v, nil
}

func anyEligible(row JobRow, nodes []NodeRow) bool {
	need := Capacity{VCPUs: row.VCPUs, MemMiB: row.MemMiB, DiskMiB: row.DiskMiB}
	for _, n := range nodes {
		if n.State != NodeActive || !n.Capacity.Fits(need) {
			continue
		}
		archOK := false
		for _, a := range row.Archs {
			archOK = archOK || a == n.Arch
		}
		if !archOK {
			continue
		}
		have := map[string]bool{}
		for _, c := range n.Capabilities {
			have[c] = true
		}
		ok := true
		for _, r := range row.Requires {
			ok = ok && have[r]
		}
		if ok {
			return true
		}
	}
	return false
}

// ListJobs pages through jobs by ID.
func (s *Service) ListJobs(ctx context.Context, after string, limit int) ([]JobRow, error) {
	return s.ListJobsInState(ctx, "", after, limit)
}

// ListJobsInState pages through jobs in one state ("" lists every job), up to limit
// (1-500, default 100) after the given ID. An unknown state is a validation error.
func (s *Service) ListJobsInState(ctx context.Context, state domain.JobState, after string, limit int) ([]JobRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	switch state {
	case "", domain.JobAdmitting, domain.JobPending, domain.JobRunning, domain.JobFinalizing,
		domain.JobSucceeded, domain.JobFailed, domain.JobCancelled:
	default:
		return nil, coded(domain.ErrValidation, "bad_state", "unknown job state %q", state)
	}
	return s.store.ListJobsInState(ctx, state, after, limit)
}

// Events returns a job's history.
func (s *Service) Events(ctx context.Context, id domain.JobID) ([]Event, error) {
	return s.store.Events(ctx, id, 1000)
}

// ListNodes returns every node.
func (s *Service) ListNodes(ctx context.Context) ([]NodeRow, error) { return s.store.ListNodes(ctx) }

// ResultURLs are signed GETs for a terminal job's winning files.
type ResultURLs struct {
	Result  domain.Result
	Output  *Signed
	Outcome *Signed
	Logs    []Signed
}

// Result returns the published result with signed GET URLs for its output and logs.
func (s *Service) Result(ctx context.Context, id domain.JobID) (ResultURLs, error) {
	b, _, err := s.obj.Get(ctx, domain.ResultKey(id).String(), domain.MaxResultBytes)
	if errors.Is(err, domain.ErrNotFound) {
		// A job that exists and is not decided yet is a conflict with the request, not a
		// missing job (N6, edge 8); only an unknown job is not found.
		row, rerr := s.store.GetJob(ctx, id)
		if errors.Is(rerr, domain.ErrNotFound) {
			return ResultURLs{}, coded(domain.ErrNotFound, "not_found", "job %s not found", id)
		}
		if rerr != nil {
			return ResultURLs{}, rerr
		}
		return ResultURLs{}, coded(domain.ErrConflict, "not_terminal", "job %s is still %s and has no result yet", id, row.State)
	}
	if err != nil {
		return ResultURLs{}, err
	}
	res, err := domain.DecodeResult(b)
	if err != nil {
		return ResultURLs{}, err
	}
	out := ResultURLs{Result: res}
	att := res.KeptAttempt()
	if att == nil {
		// A failed result from before D41 names no attempt: show the last attempt's files.
		atts, err := s.store.JobAttempts(ctx, id)
		if err == nil && len(atts) > 0 {
			a := atts[len(atts)-1].AttemptID
			att = &a
		}
	}
	if att == nil {
		return out, nil
	}
	f, err := s.AttemptFiles(ctx, id, *att)
	if err != nil {
		return out, err
	}
	out.Output, out.Outcome, out.Logs = f.Output, f.Outcome, f.Logs
	return out, nil
}

// AttemptFiles are signed GETs for whichever of one attempt's files exist in the bucket.
type AttemptFiles struct {
	Output  *Signed
	Outcome *Signed
	Logs    []Signed
}

// Files reports whether any file was found.
func (f AttemptFiles) Files() bool { return f.Output != nil || f.Outcome != nil || len(f.Logs) > 0 }

// AttemptFiles returns signed GETs for the files of any attempt of a job, read from the
// bucket alone, so it reaches an attempt with no row (an earlier epoch, or a rebuilt
// database) as long as its files exist (N6, edges 6 and 25). An attempt with no files is
// not found when the caller asked for it by name.
func (s *Service) AttemptFiles(ctx context.Context, id domain.JobID, aid domain.AttemptID) (AttemptFiles, error) {
	var out AttemptFiles
	if _, err := s.obj.Head(ctx, domain.OutputKey(id, aid).String()); err == nil {
		sg, err := s.obj.PresignGet(ctx, domain.OutputKey(id, aid).String(), s.cfg.SignedTTL)
		if err != nil {
			return out, err
		}
		out.Output = &sg
	} else if !errors.Is(err, domain.ErrNotFound) {
		return out, err
	}
	if _, err := s.obj.Head(ctx, domain.OutcomeKey(id, aid).String()); err == nil {
		sg, err := s.obj.PresignGet(ctx, domain.OutcomeKey(id, aid).String(), s.cfg.SignedTTL)
		if err != nil {
			return out, err
		}
		out.Outcome = &sg
	} else if !errors.Is(err, domain.ErrNotFound) {
		return out, err
	}
	logs, err := s.LogURLs(ctx, id, aid, 0)
	if err != nil {
		return out, err
	}
	out.Logs = logs
	return out, nil
}

// LogURLs lists an attempt's log segments after segment `after` with signed GETs.
func (s *Service) LogURLs(ctx context.Context, id domain.JobID, aid domain.AttemptID, after int) ([]Signed, error) {
	prefix := domain.AttemptPrefix(id, aid) + "log/"
	start := ""
	if after > 0 {
		k, err := domain.LogSegmentKey(id, aid, after)
		if err != nil {
			return nil, err
		}
		start = k.String()
	}
	var out []Signed
	for {
		items, next, err := s.obj.List(ctx, prefix, start, 200)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			sg, err := s.obj.PresignGet(ctx, it.Key, s.cfg.SignedTTL)
			if err != nil {
				return nil, err
			}
			out = append(out, sg)
		}
		if next == "" || len(out) > 2000 {
			return out, nil
		}
		start = next
	}
}
