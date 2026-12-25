package control

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// listAll pages through every key under prefix.
func (s *Service) listAll(ctx context.Context, prefix string) ([]ObjectInfo, error) {
	var out []ObjectInfo
	after := ""
	for {
		page, next, err := s.obj.List(ctx, prefix, after, 1000)
		if err != nil {
			return nil, err
		}
		out = append(out, page...)
		if next == "" || len(page) == 0 {
			return out, nil
		}
		after = next
	}
}

// RebuildReport says what one rebuild did.
type RebuildReport struct {
	Epoch      domain.EpochID
	NewEpoch   bool
	Specs      int // spec.json objects read
	Inserted   int // job rows created
	Decided    int // rows given their result's terminal state
	Unchanged  int // rows that already matched
	Unreadable []string
}

// Rebuild recreates the job projection from the bucket (PLAN.md section 3.2, slice 7):
// for every spec a PENDING row with its spec-derived columns; for every job with a
// result.json its terminal state, reason, winner, exit code and decided_at. Nodes,
// sessions, attempts, counts and events are not reproduced. On an empty database it
// starts a new epoch, so every earlier attempt is dead (D18). Running it again changes
// nothing. It is best effort by policy (Nick's ruling on lead L237-1, 2026-12-23): an
// unreadable spec or result is reported in Unreadable and skipped, not an error; see
// docs/knowledge/operating-flamethrower.md before changing that.
func (s *Service) Rebuild(ctx context.Context) (RebuildReport, error) {
	var rep RebuildReport
	now := s.clock.Now()
	e, created, err := s.store.EnsureEpoch(ctx, now, "rebuild")
	if err != nil {
		return rep, err
	}
	rep.Epoch, rep.NewEpoch = e, created
	s.epoch = e
	if created {
		body := domain.Encode(map[string]any{"version": 1, "epoch_id": e.String(), "started_at": now.UTC(), "reason": "rebuild"})
		if err := s.obj.CreateIfAbsent(ctx, domain.EpochKey(e).String(), body); err != nil && !errors.Is(err, domain.ErrConflict) {
			return rep, fmt.Errorf("write epoch record: %w", err)
		}
	}
	keys, err := s.listAll(ctx, "jobs/")
	if err != nil {
		return rep, err
	}
	results := map[domain.JobID]bool{}
	var specs []domain.JobID
	for _, it := range keys {
		k, err := domain.ParseKey(it.Key)
		if err != nil {
			continue
		}
		switch k.Kind {
		case domain.KeySpec:
			specs = append(specs, k.Job)
		case domain.KeyResult:
			results[k.Job] = true
		}
	}
	for _, id := range specs {
		rep.Specs++
		b, _, err := s.obj.Get(ctx, domain.SpecKey(id).String(), domain.MaxSpecBytes)
		if err != nil {
			return rep, err
		}
		spec, err := domain.DecodeSpec(b)
		if err != nil || spec.JobID != id {
			rep.Unreadable = append(rep.Unreadable, domain.SpecKey(id).String())
			continue
		}
		row := s.rowFromSpec(spec, b)
		var res *domain.Result
		var rb []byte
		if results[id] {
			rb, _, err = s.obj.Get(ctx, domain.ResultKey(id).String(), 1<<20)
			if err != nil {
				return rep, err
			}
			r, err := domain.DecodeResult(rb)
			if err != nil || r.JobID != id {
				rep.Unreadable = append(rep.Unreadable, domain.ResultKey(id).String())
			} else {
				res = &r
			}
		}
		ins, dec, err := s.store.RebuildJob(ctx, row, res, rb)
		if err != nil {
			return rep, err
		}
		if ins {
			rep.Inserted++
		}
		if dec {
			rep.Decided++
		}
		if !ins && !dec {
			rep.Unchanged++
		}
	}
	return rep, nil
}

// GCPlan is what offline garbage collection would delete (PLAN.md slice 7, I14).
type GCPlan struct {
	LosingAttempts []string // attempt files of terminal jobs that the result does not keep
	OldAttempts    []string // attempt files of unfinished jobs with no row in this epoch
	Blobs          []string // blobs no spec or image manifest reaches
	Bytes          int64
	KeptSpecs      int
	KeptResults    int
	KeptManifests  int
	KeptWinners    int
	KeptFinal      int // final attempts of failed jobs, kept like winners (D41)
	KeptBlobs      int
}

// Keys is every key the plan deletes.
func (p GCPlan) Keys() []string {
	out := append(append(append([]string{}, p.LosingAttempts...), p.OldAttempts...), p.Blobs...)
	sort.Strings(out)
	return out
}

// PlanGC computes the deletion set. Never: specs, results, manifests, winners, the final
// attempt a failed result names (D41), epoch records, or blobs reachable from a spec or a
// manifest.
func (s *Service) PlanGC(ctx context.Context) (GCPlan, error) {
	var p GCPlan
	reach := map[string]bool{}
	addImage := func(m domain.Manifest) {
		for _, a := range m.Archs {
			reach[domain.BlobKey(a.Kernel).String()] = true
			reach[domain.BlobKey(a.Rootfs).String()] = true
		}
	}
	imgs, err := s.listAll(ctx, "images/")
	if err != nil {
		return p, err
	}
	for _, it := range imgs {
		b, _, err := s.obj.Get(ctx, it.Key, 1<<20)
		if err != nil {
			return p, err
		}
		m, err := domain.DecodeManifest(b)
		if err != nil {
			return p, fmt.Errorf("manifest %s unreadable; refusing to plan GC: %w", it.Key, err)
		}
		addImage(m)
		p.KeptManifests++
	}
	keys, err := s.listAll(ctx, "jobs/")
	if err != nil {
		return p, err
	}
	type jobFiles struct {
		spec, result bool
		attempts     map[domain.AttemptID][]ObjectInfo
	}
	jobs := map[domain.JobID]*jobFiles{}
	for _, it := range keys {
		k, err := domain.ParseKey(it.Key)
		if err != nil {
			continue // not ours: never delete what we cannot name
		}
		j := jobs[k.Job]
		if j == nil {
			j = &jobFiles{attempts: map[domain.AttemptID][]ObjectInfo{}}
			jobs[k.Job] = j
		}
		switch k.Kind {
		case domain.KeySpec:
			j.spec = true
		case domain.KeyResult:
			j.result = true
		case domain.KeyOutcome, domain.KeyOutput, domain.KeyLogSegment:
			j.attempts[k.Attempt] = append(j.attempts[k.Attempt], it)
		}
	}
	for id, j := range jobs {
		if j.spec {
			p.KeptSpecs++
			b, _, err := s.obj.Get(ctx, domain.SpecKey(id).String(), domain.MaxSpecBytes)
			if err != nil {
				return p, err
			}
			spec, err := domain.DecodeSpec(b)
			if err != nil {
				return p, fmt.Errorf("spec of %s unreadable; refusing to plan GC: %w", id, err)
			}
			addImage(spec.Image)
			for _, in := range spec.Inputs {
				reach[domain.BlobKey(in.Digest).String()] = true
			}
		}
		var kept *domain.AttemptID
		var won bool
		if j.result {
			p.KeptResults++
			b, _, err := s.obj.Get(ctx, domain.ResultKey(id).String(), 1<<20)
			if err != nil {
				return p, err
			}
			r, err := domain.DecodeResult(b)
			if err != nil {
				return p, fmt.Errorf("result of %s unreadable; refusing to plan GC: %w", id, err)
			}
			kept, won = r.KeptAttempt(), r.WinningAttempt != nil
		}
		var live map[domain.AttemptID]bool
		if !j.result {
			atts, err := s.store.JobAttempts(ctx, id)
			if err != nil {
				return p, err
			}
			live = map[domain.AttemptID]bool{}
			for _, a := range atts {
				live[a.AttemptID] = true
			}
		}
		for aid, files := range j.attempts {
			switch {
			case kept != nil && aid == *kept && won:
				p.KeptWinners++
			case kept != nil && aid == *kept:
				p.KeptFinal++
			case j.result:
				for _, f := range files {
					p.LosingAttempts = append(p.LosingAttempts, f.Key)
					p.Bytes += f.Size
				}
			case !live[aid]:
				for _, f := range files {
					p.OldAttempts = append(p.OldAttempts, f.Key)
					p.Bytes += f.Size
				}
			}
		}
	}
	blobs, err := s.listAll(ctx, "blobs/")
	if err != nil {
		return p, err
	}
	for _, it := range blobs {
		if reach[it.Key] {
			p.KeptBlobs++
			continue
		}
		p.Blobs = append(p.Blobs, it.Key)
		p.Bytes += it.Size
	}
	sort.Strings(p.LosingAttempts)
	sort.Strings(p.OldAttempts)
	sort.Strings(p.Blobs)
	return p, nil
}

// Deleter removes objects; only `flamed gc --delete` gets one, under the maintenance lock.
type Deleter interface {
	Delete(ctx context.Context, key string) error
}

// GCCheckEvery bounds how much RunGC deletes between two checks of the maintenance lock:
// one check before the first delete, then one after every GCCheckEvery deletes. A count,
// not a clock (the control package reads no time of its own): a delete is one bounded
// object-store call, and the check one Postgres round trip, so a small batch costs little.
const GCCheckEvery = 16

// RunGC deletes the plan's keys and returns how many it deleted. held proves the
// maintenance lock is still held (pgstore.Lock.Check); it is called before the first
// delete and then every GCCheckEvery deletes. If it fails, RunGC stops at once: a flamed
// may be serving beside it (deferred review minor A3, Nick 2026-12-23).
func RunGC(ctx context.Context, d Deleter, p GCPlan, held func(context.Context) error) (int, error) {
	n := 0
	for _, k := range p.Keys() {
		if n%GCCheckEvery == 0 {
			if err := held(ctx); err != nil {
				return n, fmt.Errorf("gc stopped after %d deletes: %w", n, err)
			}
		}
		if err := d.Delete(ctx, k); err != nil {
			return n, fmt.Errorf("delete %s: %w", k, err)
		}
		n++
	}
	return n, nil
}
