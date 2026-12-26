// Package control holds the control plane's use cases: submit, register, claim,
// heartbeat, complete, release, cancel, Decide and the reaper. It owns the Store, Objects
// and Clock interfaces and imports no adapter, driver or SDK.
package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// Signed is a presigned request: one key, one method.
type Signed struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	// Head is set by Uploads on each create-if-absent PUT: a signed HEAD of the same key,
	// which the agent sends after a 412 (PLAN.md section 2.3, D32).
	Head *Signed `json:"head,omitempty"`
}

// ObjectInfo describes one stored object.
type ObjectInfo struct {
	Key  string
	Size int64
	ETag string
	// Modified is when the object was last written; set by List (zero if unknown).
	Modified time.Time
}

// Objects is the bucket as the control plane needs it. Errors wrap the domain kinds;
// a create-if-absent or If-Match conflict wraps domain.ErrConflict, a missing object
// domain.ErrNotFound.
type Objects interface {
	CreateIfAbsent(ctx context.Context, key string, body []byte) error
	ReplaceIfMatch(ctx context.Context, key string, body []byte, etag string) (string, error)
	Get(ctx context.Context, key string, maxBytes int64) ([]byte, string, error)
	GetStream(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error)
	Head(ctx context.Context, key string) (ObjectInfo, error)
	List(ctx context.Context, prefix, startAfter string, limit int) ([]ObjectInfo, string, error)
	PresignPut(ctx context.Context, key string, ttl time.Duration, createIfAbsent bool) (Signed, error)
	PresignGet(ctx context.Context, key string, ttl time.Duration) (Signed, error)
	PresignHead(ctx context.Context, key string, ttl time.Duration) (Signed, error)
}

// Config holds the control plane's timing and limits (PLAN.md section 2.4 defaults).
type Config struct {
	Limits     Limits
	Heartbeat  time.Duration
	SignedTTL  time.Duration
	MaxGrants  int
	MaxOutput  int64
	DrainGrace time.Duration
	// job_events retention: events of jobs terminal longer than EventsRetention are
	// deleted, and a job keeps only its first and last EventsKeep events. Zero disables
	// either. The reaper sweeps every EventsSweep.
	EventsRetention time.Duration
	EventsKeep      int
	EventsSweep     time.Duration
}

// DefaultConfig is the plan's defaults.
func DefaultConfig() Config {
	return Config{
		Limits: Limits{Lease: 10 * time.Second, SessionTTL: 10 * time.Second, StageBudget: 120 * time.Second,
			CollectBudget: 120 * time.Second, AdmitTimeout: 60 * time.Second, DispatchMult: 4},
		Heartbeat: 2 * time.Second, SignedTTL: 15 * time.Minute, MaxGrants: 8, MaxOutput: 4 << 30,
		DrainGrace:      60 * time.Second,
		EventsRetention: 7 * 24 * time.Hour, EventsKeep: 200, EventsSweep: time.Minute,
	}
}

// CrashFunc is called at named crash points (internal/crashpoint in production).
type CrashFunc func(point string)

// Service is the control plane.
type Service struct {
	store Store
	obj   Objects
	clock Clock
	cfg   Config
	log   *slog.Logger
	crash CrashFunc
	epoch domain.EpochID
	stats counters
	prune pruneState
}

// New builds the service. Start must be called before serving.
func New(store Store, obj Objects, clock Clock, cfg Config, log *slog.Logger, crash CrashFunc) *Service {
	if crash == nil {
		crash = func(string) {}
	}
	return &Service{store: store, obj: obj, clock: clock, cfg: cfg, log: log, crash: crash}
}

// Config returns the configuration in use.
func (s *Service) Config() Config { return s.cfg }

// Start ensures the epoch record (PLAN.md section 2.2) and finishes interrupted steps
// (every FINALIZING row publishes its stored bytes again).
func (s *Service) Start(ctx context.Context) error {
	now := s.clock.Now()
	e, created, err := s.store.EnsureEpoch(ctx, now, "new database")
	if err != nil {
		return err
	}
	s.epoch = e
	// The epoch record is written create-if-absent on every start, not only the one that
	// created the epoch: a start that failed after EnsureEpoch would otherwise leave the
	// epoch with no record for good. A later write carries a later started_at.
	reason := "new database"
	if !created {
		reason = "record written after the epoch began"
	}
	key := domain.EpochKey(e).String()
	if _, err := s.obj.Head(ctx, key); errors.Is(err, domain.ErrNotFound) {
		body := domain.Encode(map[string]any{"version": 1, "epoch_id": e.String(), "started_at": now.UTC(), "reason": reason})
		if err := s.obj.CreateIfAbsent(ctx, key, body); err != nil && !errors.Is(err, domain.ErrConflict) {
			return fmt.Errorf("write epoch record: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("read epoch record: %w", err)
	}
	return s.finishFinalizing(ctx)
}

// Epoch is the current epoch.
func (s *Service) Epoch() domain.EpochID { return s.epoch }

func errf(kind error, format string, a ...any) error {
	return fmt.Errorf("%w: %s", kind, fmt.Sprintf(format, a...))
}

// Coded errors carry a wire code (PLAN.md section 2.5).
type CodedError struct {
	Kind error
	Code string
	Msg  string
}

func (e *CodedError) Error() string { return e.Code + ": " + e.Msg }
func (e *CodedError) Unwrap() error { return e.Kind }

func coded(kind error, code, format string, a ...any) error {
	return &CodedError{Kind: kind, Code: code, Msg: fmt.Sprintf(format, a...)}
}

// ---- images and blobs ----

// PutTag publishes or moves an image tag. expect is the manifest digest the caller
// believes is current, or nil for "absent" (PLAN.md section 2.5).
func (s *Service) PutTag(ctx context.Context, m domain.Manifest, expect *domain.Digest) (domain.Digest, error) {
	if err := m.Validate(); err != nil {
		return domain.Digest{}, err
	}
	ref, _ := domain.NewImageRef(m.Name, m.Tag)
	key := domain.ImageTagKey(ref).String()
	body := domain.Encode(m)
	want := domain.DigestOf(body)
	for _, a := range m.Archs {
		for _, d := range []domain.Digest{a.Kernel, a.Rootfs} {
			if _, err := s.obj.Head(ctx, domain.BlobKey(d).String()); err != nil {
				return domain.Digest{}, coded(domain.ErrValidation, "blob_missing", "blob %s: %v", d, err)
			}
		}
	}
	var cur []byte
	var etag string
	if expect != nil {
		var err error
		cur, etag, err = s.obj.Get(ctx, key, domain.MaxManifestBytes)
		if errors.Is(err, domain.ErrNotFound) {
			// S9: a replace that finds no tag takes the create-if-absent path.
			expect = nil
		} else if err != nil {
			return domain.Digest{}, err
		}
	}
	if expect == nil {
		err := s.obj.CreateIfAbsent(ctx, key, body)
		if err == nil {
			return want, nil
		}
		if !errors.Is(err, domain.ErrConflict) {
			return domain.Digest{}, err
		}
		cur, _, gerr := s.obj.Get(ctx, key, domain.MaxManifestBytes)
		if gerr != nil {
			return domain.Digest{}, gerr
		}
		if bytes.Equal(cur, body) {
			return want, nil
		}
		return domain.Digest{}, coded(domain.ErrConflict, "tag_moved", "tag %s exists with another manifest (%s)", ref, domain.DigestOf(cur))
	}
	if bytes.Equal(cur, body) {
		return want, nil
	}
	if domain.DigestOf(cur) != *expect {
		return domain.Digest{}, coded(domain.ErrConflict, "tag_moved", "tag %s is now %s", ref, domain.DigestOf(cur))
	}
	if _, err := s.obj.ReplaceIfMatch(ctx, key, body, etag); err != nil {
		if !errors.Is(err, domain.ErrConflict) {
			return domain.Digest{}, err
		}
		again, _, gerr := s.obj.Get(ctx, key, domain.MaxManifestBytes)
		if gerr == nil && bytes.Equal(again, body) {
			return want, nil
		}
		return domain.Digest{}, coded(domain.ErrConflict, "tag_moved", "tag %s moved concurrently", ref)
	}
	return want, nil
}

// GetTag reads a tag's manifest.
func (s *Service) GetTag(ctx context.Context, ref domain.ImageRef) (domain.Manifest, error) {
	b, _, err := s.obj.Get(ctx, domain.ImageTagKey(ref).String(), domain.MaxManifestBytes)
	if err != nil {
		return domain.Manifest{}, err
	}
	return domain.DecodeManifest(b)
}

// BlobUpload is the answer for one digest.
type BlobUpload struct {
	Digest  domain.Digest `json:"digest"`
	Present bool          `json:"present"`
	Put     *Signed       `json:"put,omitempty"`
	Get     *Signed       `json:"get,omitempty"` // present blobs: a signed GET (preflight's round trip)
}

// BlobUploads returns signed PUT URLs for the digests not yet stored. Repeatable.
func (s *Service) BlobUploads(ctx context.Context, ds []domain.Digest) ([]BlobUpload, error) {
	if len(ds) > 1024 {
		return nil, errf(domain.ErrValidation, "too many digests")
	}
	out := make([]BlobUpload, 0, len(ds))
	for _, d := range ds {
		key := domain.BlobKey(d).String()
		if _, err := s.obj.Head(ctx, key); err == nil {
			sg, err := s.obj.PresignGet(ctx, key, s.cfg.SignedTTL)
			if err != nil {
				return nil, err
			}
			out = append(out, BlobUpload{Digest: d, Present: true, Get: &sg})
			continue
		} else if !errors.Is(err, domain.ErrNotFound) {
			return nil, err
		}
		sg, err := s.obj.PresignPut(ctx, key, s.cfg.SignedTTL, false)
		if err != nil {
			return nil, err
		}
		out = append(out, BlobUpload{Digest: d, Put: &sg})
	}
	return out, nil
}

// ---- submit ----

// Submit accepts a job (PLAN.md section 2.3, "Job accepted"; I11). It returns the spec as
// stored in the bucket: for a resend with the same request hash, the original spec.
func (s *Service) Submit(ctx context.Context, id domain.JobID, req domain.JobRequest) (domain.Spec, error) {
	req = req.Normalize()
	if err := req.Validate(); err != nil {
		return domain.Spec{}, err
	}
	hash := req.Hash()
	// A resend of an accepted job: answer from the row, whatever the tag says now.
	if row, err := s.store.GetJob(ctx, id); err == nil && row.State != domain.JobAdmitting {
		if row.RequestSHA256 != hash {
			return domain.Spec{}, coded(domain.ErrConflict, "job_id_conflict", "job %s exists with a different request", id)
		}
		return domain.DecodeSpec(row.Spec)
	}
	ref, _ := domain.NewImageRef(req.Image.Name, req.Image.Tag)
	m, err := s.GetTag(ctx, ref)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Spec{}, coded(domain.ErrValidation, "image_unknown", "image %s not found", ref)
	}
	if err != nil {
		return domain.Spec{}, err
	}
	for _, in := range req.Inputs {
		info, err := s.obj.Head(ctx, domain.BlobKey(in.Digest).String())
		if err != nil {
			return domain.Spec{}, coded(domain.ErrValidation, "blob_missing", "input %s (%s): %v", in.Name, in.Digest, err)
		}
		if info.Size != in.Size {
			return domain.Spec{}, coded(domain.ErrValidation, "blob_size", "input %s is %d bytes in the store, %d in the request", in.Name, info.Size, in.Size)
		}
	}
	now := s.clock.Now()
	spec, err := domain.NewSpec(id, req, m, now)
	if err != nil {
		return domain.Spec{}, err
	}
	body := domain.Encode(spec)
	row := s.rowFromSpec(spec, body)

	// 1. Intent.
	existing, err := s.store.AdmitIntent(ctx, row, now.Add(s.cfg.Limits.AdmitTimeout), now)
	if err != nil {
		return domain.Spec{}, err
	}
	mine := existing == nil
	if existing != nil {
		if existing.RequestSHA256 != hash {
			return domain.Spec{}, coded(domain.ErrConflict, "job_id_conflict", "job %s exists with a different request", id)
		}
		if existing.State != domain.JobAdmitting {
			return domain.DecodeSpec(existing.Spec)
		}
		// Another submit of the same request is in flight: publish its spec, not ours,
		// so the image stays pinned the first time.
		body = existing.Spec
		row = *existing
	}
	s.crash("submit.after_intent")
	// 2. Commit.
	key := domain.SpecKey(id).String()
	err = s.obj.CreateIfAbsent(ctx, key, body)
	if err != nil && !errors.Is(err, domain.ErrConflict) {
		return domain.Spec{}, err
	}
	if err != nil {
		cur, _, gerr := s.obj.Get(ctx, key, domain.MaxSpecBytes)
		if gerr != nil {
			return domain.Spec{}, gerr
		}
		got, derr := domain.DecodeSpec(cur)
		if derr != nil {
			return domain.Spec{}, fmt.Errorf("stored spec %s unreadable: %w", key, derr)
		}
		if got.RequestSHA256 != hash {
			if mine {
				_ = s.store.DropAdmitting(ctx, id, s.clock.Now())
			}
			return domain.Spec{}, coded(domain.ErrConflict, "job_id_conflict", "job %s exists with a different request", id)
		}
		body = cur
		row = s.rowFromSpec(got, cur)
	}
	s.crash("submit.after_spec")
	// 3. Confirm.
	if err := s.store.ConfirmAdmitted(ctx, row, s.clock.Now()); err != nil {
		return domain.Spec{}, err
	}
	return domain.DecodeSpec(body)
}

func (s *Service) rowFromSpec(spec domain.Spec, body []byte) JobRow {
	r := spec.Resources
	return JobRow{
		JobID: spec.JobID, State: domain.JobAdmitting, RequestSHA256: spec.RequestSHA256, AcceptedAt: spec.AcceptedAt,
		Spec: body, Archs: spec.Archs, Requires: spec.Requires, VCPUs: r.VCPUs, MemMiB: r.MemMiB, DiskMiB: r.DiskMiB(),
		TimeoutS: spec.TimeoutS, MaxAttempts: spec.MaxAttempts, MaxDispatches: spec.MaxAttempts * s.cfg.Limits.DispatchMult,
	}
}

// ---- Decide ----

// Decide is the one function that writes result.json (PLAN.md section 2.3, B3). It
// returns the published result, which may not be the one proposed.
func (s *Service) Decide(ctx context.Context, job domain.JobID, p DecideProposal) (domain.Result, error) {
	now := s.clock.Now()
	build := func(row JobRow, atts []AttemptRow) ([]byte, error) {
		res := domain.Result{Version: 1, JobID: job, ChargedAttempts: row.Charged, Executions: row.Executions,
			Dispatches: row.Dispatched, DecidedAt: now.UTC().Truncate(time.Microsecond), Epoch: s.epoch}
		switch p.Kind {
		case "success":
			a := p.Attempt
			res.State, res.Reason, res.WinningAttempt = domain.JobSucceeded, domain.ReasonSucceeded, &a
			res.ExitCode, res.OutputDigest = p.Outcome.ExitCode, p.Outcome.OutputDigest
		case "failure":
			res.State, res.Reason = domain.JobFailed, p.Reason
			if res.Reason == "" {
				res.Reason = domain.ReasonAttemptsExhausted
				if row.Charged < row.MaxAttempts {
					res.Reason = domain.ReasonDispatchLimit
				}
			}
			// The last charged attempt's exit code, for the record.
			for i := len(atts) - 1; i >= 0; i-- {
				if atts[i].ExitCode != nil {
					res.ExitCode = atts[i].ExitCode
					break
				}
			}
			// D41: name the final charged attempt with its own reason and exit code.
			if fa := finalCharged(atts, p.Charged); fa != nil {
				id := fa.AttemptID
				res.FinalAttemptID, res.FinalAttemptReason, res.FinalAttemptExitCode = &id, fa.Reason, fa.ExitCode
				if res.FinalAttemptReason == "" {
					res.FinalAttemptReason = "lost"
				}
			}
		case "cancel":
			res.State, res.Reason = domain.JobCancelled, domain.ReasonCancelled
		}
		return domain.Encode(res), nil
	}
	row, eligible, why, err := s.store.DecideIntent(ctx, job, p, build, now)
	if err != nil {
		return domain.Result{}, err
	}
	if !eligible {
		return domain.Result{}, coded(domain.ErrConflict, "not_eligible", "%s proposal for %s: %s", p.Kind, job, why)
	}
	s.crash("decide.after_intent")
	return s.publish(ctx, row)
}

// charged reports whether an attempt row has been charged to its job: settled in a
// charged end state. Called only before the job is decided, when every settled
// FAILED, TIMED_OUT or LOST attempt was charged (SettleFailure).
func charged(a AttemptRow) bool {
	switch a.State {
	case domain.AttemptFailed, domain.AttemptTimedOut, domain.AttemptLost:
		return a.Settled
	}
	return false
}

// finalCharged is the attempt a failure result names (D41): the one the proposer just
// charged if it says so and it is charged, otherwise the charged attempt with the
// highest ordinal; nil if no attempt was charged (a dispatch limit reached by
// hand-backs only).
func finalCharged(atts []AttemptRow, just *domain.AttemptID) *AttemptRow {
	var last *AttemptRow
	for i := range atts {
		a := &atts[i]
		if !charged(*a) {
			continue
		}
		if just != nil && a.AttemptID == *just {
			return a
		}
		if last == nil || a.Ordinal > last.Ordinal {
			last = a
		}
	}
	return last
}

// publish runs steps 2 and 3 of Decide for a row holding a decision.
func (s *Service) publish(ctx context.Context, row JobRow) (domain.Result, error) {
	if row.State.Terminal() {
		return domain.DecodeResult(row.Decision)
	}
	dec := row.Decision
	key := domain.ResultKey(row.JobID).String()
	err := s.obj.CreateIfAbsent(ctx, key, dec)
	if err != nil && !errors.Is(err, domain.ErrConflict) {
		return domain.Result{}, err
	}
	if err != nil {
		cur, _, gerr := s.obj.Get(ctx, key, domain.MaxResultBytes)
		if gerr != nil {
			return domain.Result{}, gerr
		}
		if !bytes.Equal(cur, dec) {
			// The bucket wins (it can only differ after a lost database).
			s.log.Warn("result_conflict", "job_id", row.JobID.String())
			if err := s.store.ReplaceDecision(ctx, row.JobID, cur); err != nil {
				return domain.Result{}, err
			}
			dec = cur
		}
	}
	s.crash("decide.after_result")
	res, err := domain.DecodeResult(dec)
	if err != nil {
		return domain.Result{}, fmt.Errorf("stored result unreadable: %w", err)
	}
	if _, err := s.store.ConfirmTerminal(ctx, row.JobID, res, dec, s.clock.Now()); err != nil {
		return domain.Result{}, err
	}
	return res, nil
}

func (s *Service) finishFinalizing(ctx context.Context) error {
	for {
		rows, err := s.store.Finalizing(ctx, 100)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if _, err := s.publish(ctx, r); err != nil {
				return err
			}
		}
		if len(rows) < 100 {
			return nil
		}
	}
}

// Cancel decides a job CANCELLED unless it is already decided; it returns the published
// result either way (PLAN.md section 2.3).
func (s *Service) Cancel(ctx context.Context, job domain.JobID) (domain.Result, error) {
	row, err := s.store.GetJob(ctx, job)
	if err != nil {
		return domain.Result{}, err
	}
	if row.State == domain.JobAdmitting {
		return domain.Result{}, coded(domain.ErrConflict, "admitting", "job %s is still being admitted; retry", job)
	}
	return s.Decide(ctx, job, DecideProposal{Kind: "cancel"})
}

// ---- outcomes and the loss path ----

func (s *Service) readOutcome(ctx context.Context, a AttemptRow) (*domain.Outcome, error) {
	b, _, err := s.obj.Get(ctx, domain.OutcomeKey(a.JobID, a.AttemptID).String(), domain.MaxOutcomeBytes)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	o, err := domain.DecodeOutcome(b)
	if err != nil {
		s.log.Warn("outcome unreadable", "attempt_id", a.AttemptID.String(), "err", err)
		return nil, nil
	}
	if o.JobID != a.JobID || o.AttemptID != a.AttemptID || o.NodeID != a.NodeID || o.SessionID != a.SessionID {
		s.log.Warn("outcome names another attempt", "attempt_id", a.AttemptID.String())
		return nil, nil
	}
	return &o, nil
}

// verifyOutput checks the stored output.tar hashes to the outcome's digest (I13). An
// error wrapping domain.ErrValidation or domain.ErrNotFound means the output is wrong or
// absent (outputBad); any other error means it could not be read right now and says
// nothing about the outcome (section 2.3: an attempt is charged only after its outcome
// was checked).
func (s *Service) verifyOutput(ctx context.Context, a AttemptRow, o *domain.Outcome) error {
	rc, info, err := s.obj.GetStream(ctx, domain.OutputKey(a.JobID, a.AttemptID).String())
	if errors.Is(err, domain.ErrNotFound) {
		return errf(domain.ErrNotFound, "output.tar is missing")
	}
	if err != nil {
		return errf(domain.ErrInfrastructure, "open output: %v", err)
	}
	defer rc.Close()
	if info.Size != o.OutputLen || info.Size > s.cfg.MaxOutput {
		return errf(domain.ErrValidation, "output.tar is %d bytes, outcome says %d", info.Size, o.OutputLen)
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(rc, s.cfg.MaxOutput+1)); err != nil {
		return errf(domain.ErrInfrastructure, "read output: %v", err)
	}
	if hex.EncodeToString(h.Sum(nil)) != o.OutputDigest.Hex() {
		return errf(domain.ErrValidation, "output.tar does not hash to the outcome's digest")
	}
	return nil
}

// outputBad reports whether a verifyOutput error proves the output is not a success's
// (wrong size, wrong digest, or absent), as opposed to a fault reading it.
func outputBad(err error) bool {
	return errors.Is(err, domain.ErrValidation) || errors.Is(err, domain.ErrNotFound)
}

// settleLost is the loss path for one LOST attempt: read its outcome; success → Decide;
// otherwise charge it and return the job to PENDING or decide failure.
func (s *Service) settleLost(ctx context.Context, a AttemptRow) error {
	o, err := s.readOutcome(ctx, a)
	if err != nil {
		return err
	}
	verified := false
	if o != nil && o.Success() {
		verr := s.verifyOutput(ctx, a, o)
		if verr != nil && !outputBad(verr) {
			// The output could not be read: leave the attempt LOST and unsettled, and the
			// next reaper tick checks again. Never charge on an unchecked outcome.
			return verr
		}
		verified = verr == nil
	}
	if verified {
		res, err := s.Decide(ctx, a.JobID, DecideProposal{Kind: "success", Attempt: a.AttemptID, Outcome: o})
		if err == nil && res.WinningAttempt != nil && *res.WinningAttempt == a.AttemptID {
			s.countWin(a.AttemptID, res)
			return nil
		}
		if err != nil && !isNotEligible(err) {
			return err
		}
		// Another decision stands (or the success was not eligible): the attempt is still
		// settled below, uncharged since its job is decided. Left unsettled, the reaper
		// would read its outcome again on every tick.
	}
	s.crash("loss.before_charge")
	started := o != nil && o.CommandStarted
	spent, _, err := s.store.SettleFailure(ctx, a.AttemptID, domain.AttemptLost, "lost", nil, started, s.clock.Now())
	if err != nil {
		return err
	}
	if !a.Settled {
		s.stats.attemptEnded(a.AttemptID, completionLost)
	}
	if spent != "" {
		aid := a.AttemptID
		if _, err := s.Decide(ctx, a.JobID, DecideProposal{Kind: "failure", Reason: spent, Charged: &aid}); err != nil && !isNotEligible(err) {
			return err
		}
	}
	return nil
}

func isNotEligible(err error) bool {
	var ce *CodedError
	return errors.As(err, &ce) && ce.Code == "not_eligible"
}

// countWin counts a success that took effect: the published result names this attempt.
func (s *Service) countWin(aid domain.AttemptID, res domain.Result) {
	if res.WinningAttempt != nil && *res.WinningAttempt == aid {
		s.stats.attemptEnded(aid, domain.ReasonOK)
	}
}

// CompleteAnswer is the definite answer to Complete.
type CompleteAnswer struct {
	Recorded bool           // the outcome was taken into account
	Result   *domain.Result // the published result, if the job is decided
}

// Complete takes an attempt's outcome into account (PLAN.md sections 2.3 and 2.4).
// Idempotent by attempt ID; a late Complete from a LOST attempt may still win (D11).
func (s *Service) Complete(ctx context.Context, aid domain.AttemptID) (CompleteAnswer, error) {
	a, err := s.store.GetAttempt(ctx, aid)
	if errors.Is(err, domain.ErrNotFound) {
		return CompleteAnswer{}, coded(domain.ErrConflict, "unknown_attempt", "attempt %s is not known in this epoch", aid)
	}
	if err != nil {
		return CompleteAnswer{}, err
	}
	o, err := s.readOutcome(ctx, a)
	if err != nil {
		return CompleteAnswer{}, err
	}
	if o == nil {
		return CompleteAnswer{}, coded(domain.ErrValidation, "no_outcome", "outcome.json for %s is missing or invalid", aid)
	}
	ans := CompleteAnswer{Recorded: true}
	if o.Success() {
		if err := s.verifyOutput(ctx, a, o); err != nil {
			if !outputBad(err) {
				return CompleteAnswer{}, err // retryable: the agent resends Complete
			}
			return CompleteAnswer{}, coded(domain.ErrValidation, "output_invalid", "%v", err)
		}
		res, err := s.Decide(ctx, a.JobID, DecideProposal{Kind: "success", Attempt: aid, Outcome: o})
		if err != nil && !isNotEligible(err) {
			return CompleteAnswer{}, err
		}
		if err == nil {
			s.countWin(aid, res)
			ans.Result = &res
			return ans, nil
		}
		ans.Recorded = false
	} else {
		st := o.State
		spent, _, err := s.store.SettleFailure(ctx, aid, st, o.Reason, o.ExitCode, o.CommandStarted, s.clock.Now())
		if err != nil {
			return CompleteAnswer{}, err
		}
		if !a.Settled {
			s.stats.attemptEnded(aid, o.Reason)
		}
		s.crash("complete.after_charge")
		if spent != "" {
			res, err := s.Decide(ctx, a.JobID, DecideProposal{Kind: "failure", Reason: spent, Charged: &aid})
			if err != nil && !isNotEligible(err) {
				return CompleteAnswer{}, err
			}
			if err == nil {
				ans.Result = &res
			}
		}
	}
	if ans.Result == nil {
		if row, err := s.store.GetJob(ctx, a.JobID); err == nil && row.State.Terminal() {
			r, derr := domain.DecodeResult(row.Decision)
			if derr == nil {
				ans.Result = &r
			}
		}
	}
	return ans, nil
}

// ---- reaper ----

// ReaperTick runs one pass of every sweep (PLAN.md section 2.4 and slice 3). It is safe
// to run at any time, and twice.
func (s *Service) ReaperTick(ctx context.Context) error {
	now := s.clock.Now()
	var errs []error
	lost, err := s.store.ExpireSessions(ctx, s.cfg.Limits, now)
	errs = append(errs, err)
	exp, err := s.store.ExpireLeases(ctx, now, 200)
	errs = append(errs, err)
	lost = append(lost, exp...)
	uns, err := s.store.UnsettledLost(ctx, 200)
	errs = append(errs, err)
	seen := map[domain.AttemptID]bool{}
	for _, a := range append(lost, uns...) {
		if seen[a.AttemptID] {
			continue
		}
		seen[a.AttemptID] = true
		errs = append(errs, s.settleLost(ctx, a))
	}
	errs = append(errs, s.finishFinalizing(ctx))
	adm, err := s.store.ExpiredAdmitting(ctx, now, 100)
	errs = append(errs, err)
	for _, row := range adm {
		errs = append(errs, s.sweepAdmitting(ctx, row))
	}
	spent, err := s.store.OrphanRunning(ctx, now, 100)
	errs = append(errs, err)
	for _, j := range spent {
		if _, err := s.Decide(ctx, j, DecideProposal{Kind: "failure"}); err != nil && !isNotEligible(err) {
			errs = append(errs, err)
		}
	}
	errs = append(errs, s.pruneEvents(ctx, now))
	err = errors.Join(errs...)
	s.stats.ticks.Add(1)
	if err != nil && ctx.Err() == nil {
		s.stats.errors.Add(1)
	}
	return err
}

// sweepAdmitting: an ADMITTING row past its deadline. Spec in the bucket → PENDING with
// the bucket's spec; else delete the row.
func (s *Service) sweepAdmitting(ctx context.Context, row JobRow) error {
	b, _, err := s.obj.Get(ctx, domain.SpecKey(row.JobID).String(), domain.MaxSpecBytes)
	if errors.Is(err, domain.ErrNotFound) {
		return s.store.DropAdmitting(ctx, row.JobID, s.clock.Now())
	}
	if err != nil {
		return err
	}
	spec, err := domain.DecodeSpec(b)
	if err != nil {
		return err
	}
	return s.store.ConfirmAdmitted(ctx, s.rowFromSpec(spec, b), s.clock.Now())
}

// Health reports whether Postgres and the bucket answer now (GET /v1/healthz). A
// missing object is an answer; only a failure to reach either counts.
func (s *Service) Health(ctx context.Context) (pg, bucket error) {
	pg = s.store.Ping(ctx)
	if _, err := s.obj.Head(ctx, domain.EpochKey(s.epoch).String()); err != nil && !errors.Is(err, domain.ErrNotFound) {
		bucket = err
	}
	return pg, bucket
}

// RunReaper ticks until ctx ends.
func (s *Service) RunReaper(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.ReaperTick(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("reaper tick", "err", err)
			}
		}
	}
}
