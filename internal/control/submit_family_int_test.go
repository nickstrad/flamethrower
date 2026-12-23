// Story: several clients submit one job ID at once, while the image tag moves.
//
// What these tests prove (I11, I8): however two to four submits of one job_id interleave
// with each other and with a move of the image tag, at most one spec.json exists and its
// bytes never change; every submit whose request hashes like the stored spec gets that
// spec back, with the image pinned the first time even when it arrives after the tag
// moved; every submit with a different hash is answered job_id_conflict and writes
// nothing (no other object under the job, the row keeps the first hash); the row ends
// PENDING holding the bucket's bytes; and some sequential order of the calls explains
// every reply. A submit whose spec write failed (injected before the store) or whose
// reply was lost (injected after the store) is resent and gets the stored spec.
// How they probe: rapid draws the family (request variant per submitter, which ones are
// sent after the concurrent wave), how the tag moves (not at all, racing the wave, while
// the first spec write is held at an objstore.Faulty barrier, or between the wave and the
// late submits), and a fault on the spec write. Real goroutines call the real Service on
// real Postgres (one schema per case) and the in-memory store or SeaweedFS (one prefix
// per case). explain (env_int_test.go) searches the orders. Case counts: at most 40 on
// the in-memory store (each case migrates a fresh schema) and 10 on SeaweedFS, where each
// losing concurrent conditional write waits about a second.
// What they do not prove: the ADMITTING sweep (an intent whose spec never landed, found
// by the reaper), the HTTP replay rule, or behaviour after a lost database. Skips unless
// FLAME_TEST_PG_URL is set; the SeaweedFS variant also needs FLAME_TEST_S3_ENDPOINT.
package control_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
)

// submitReply is one Submit's answer, reduced to what the model predicts.
type submitReply struct {
	ok       bool   // the spec came back
	hash     string // its request hash
	gen      string // the manifest it pinned: m1 or m2
	body     []byte // its canonical encoding
	conflict bool   // job_id_conflict
	infra    bool   // infrastructure error (injected): may or may not have landed
}

func (r submitReply) String() string {
	switch {
	case r.infra:
		return "infra-error"
	case r.conflict:
		return "job_id_conflict"
	case r.ok:
		return fmt.Sprintf("spec(hash %.12s, %s)", r.hash, r.gen)
	}
	return "?"
}

func classifySubmit(t *rapid.T, e *env, spec domain.Spec, err error) submitReply {
	switch {
	case err == nil:
		return submitReply{ok: true, hash: spec.RequestSHA256, gen: e.imageGen(spec.Image), body: domain.Encode(spec)}
	case errors.Is(err, domain.ErrConflict) && codeOf(err) == "job_id_conflict":
		return submitReply{conflict: true}
	case errors.Is(err, domain.ErrInfrastructure):
		return submitReply{infra: true}
	}
	t.Fatalf("Submit: unexpected error %v", err)
	return submitReply{}
}

// specModel is the obvious model of one job ID: the first submit fixes the hash and pins
// what the tag says at that moment.
type specModel struct{ hash, gen, tag string }

func submitCall(name, hash string, r submitReply) call[specModel] {
	return call[specModel]{name: name, failed: r.infra, apply: func(m specModel) (specModel, bool) {
		if m.hash == "" {
			m.hash, m.gen = hash, m.tag
		}
		if m.hash != hash {
			return m, r.conflict
		}
		return m, r.ok && r.hash == hash && r.gen == m.gen
	}}
}

func moveCall(err error) call[specModel] {
	return call[specModel]{name: "move-tag", apply: func(m specModel) (specModel, bool) {
		m.tag = "m2"
		return m, err == nil
	}}
}

// Pins: I11, I8.
func TestSubmitFamilyI11(t *testing.T) {
	eachBackend(t, func(t *testing.T, pgURL string, b backend) {
		var n atomic.Int64
		rapid.Check(t, func(rt *rapid.T) {
			size := rapid.IntRange(2, 4).Draw(rt, "submitters")
			variant := make([]int, size)
			late := make([]bool, size)
			for i := range size {
				variant[i] = rapid.IntRange(0, 1).Draw(rt, fmt.Sprintf("variant%d", i))
				if i > 0 { // submitter 0 is always in the concurrent wave
					late[i] = rapid.Bool().Draw(rt, fmt.Sprintf("late%d", i))
				}
			}
			move := rapid.SampledFrom([]string{"none", "racing", "held", "between"}).Draw(rt, "move")
			fault := rapid.SampledFrom([]string{"none", "lose-response", "fail-before"}).Draw(rt, "fault")
			if capped(&n, b) {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			e := newEnv(rt, pgURL, b)
			job := domain.NewJobID()
			specKey := domain.SpecKey(job).String()
			hashOf := func(v int) string { return request(v, 3).Normalize().Hash() }

			switch fault {
			case "lose-response":
				e.fault.LoseResponses(objstore.OpCreateIfAbsent, objstore.KeyIs(specKey), 1)
			case "fail-before":
				e.fault.FailNext(objstore.OpCreateIfAbsent, objstore.KeyIs(specKey), 1)
			}
			var hold *objstore.Barrier
			if move == "held" {
				hold = e.fault.Hold(objstore.OpCreateIfAbsent, objstore.Before, objstore.KeyIs(specKey))
			}

			// The concurrent wave.
			replies := make([]submitReply, size)
			specs := make([]domain.Spec, size)
			errs := make([]error, size)
			var wave []call[specModel]
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i := range size {
				if late[i] {
					continue
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					specs[i], errs[i] = e.svc.Submit(ctx, job, request(variant[i], 3))
				}()
			}
			var moveErr error
			if move == "racing" {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					moveErr = e.moveTag(ctx)
				}()
			}
			close(start)
			if hold != nil {
				// The submit that won the intent resolved the tag before its spec write;
				// move the tag while that write is held, then let it go.
				if err := hold.WaitArrived(ctx, 1); err != nil {
					rt.Fatalf("no spec write reached the barrier: %v", err)
				}
				moveErr = e.moveTag(ctx)
				hold.Release()
			}
			wg.Wait()
			for i := range size {
				if !late[i] {
					replies[i] = classifySubmit(rt, e, specs[i], errs[i])
					wave = append(wave, submitCall(fmt.Sprintf("submit%d(v%d)", i, variant[i]), hashOf(variant[i]), replies[i]))
				}
			}
			if move == "racing" || move == "held" {
				wave = append(wave, moveCall(moveErr))
			}
			groups := [][]call[specModel]{wave}
			if move == "between" {
				groups = append(groups, []call[specModel]{moveCall(e.moveTag(ctx))})
			}

			// Late submits, one at a time, then a resend of every submit that failed.
			for i := range size {
				if late[i] {
					spec, err := e.svc.Submit(ctx, job, request(variant[i], 3))
					replies[i] = classifySubmit(rt, e, spec, err)
					groups = append(groups, []call[specModel]{submitCall(fmt.Sprintf("late-submit%d(v%d)", i, variant[i]), hashOf(variant[i]), replies[i])})
				}
			}
			e.fault.Reset()
			all := append([]submitReply(nil), replies...)
			for i := range size {
				if replies[i].infra {
					spec, err := e.svc.Submit(ctx, job, request(variant[i], 3))
					r := classifySubmit(rt, e, spec, err)
					if r.infra {
						rt.Fatalf("resend of submit%d failed again with no fault installed", i)
					}
					all = append(all, r)
					groups = append(groups, []call[specModel]{submitCall(fmt.Sprintf("resend%d(v%d)", i, variant[i]), hashOf(variant[i]), r)})
				}
			}

			// What became durable.
			stored := readStable(rt, ctx, e.raw, specKey, 3)
			if stored == nil {
				rt.Fatalf("no spec.json after every failed submit was resent")
			}
			got, err := domain.DecodeSpec(stored)
			if err != nil {
				rt.Fatalf("stored spec unreadable: %v", err)
			}
			storedGen := e.imageGen(got.Image)
			if keys := listKeys(rt, ctx, e.raw, domain.JobPrefix(job)); len(keys) != 1 || keys[0] != specKey {
				rt.Fatalf("objects under the job = %v; want only %s (a conflicting submit writes nothing)", keys, specKey)
			}
			for i, r := range all {
				if r.ok && !bytes.Equal(r.body, stored) {
					rt.Fatalf("reply %d is not the stored spec:\n got %s\nwant %s", i, r.body, stored)
				}
			}
			row, err := e.pg.GetJob(ctx, job)
			if err != nil {
				rt.Fatalf("GetJob: %v", err)
			}
			if row.State != domain.JobPending || row.RequestSHA256 != got.RequestSHA256 || !bytes.Equal(row.Spec, stored) {
				rt.Fatalf("row = %s hash %s; want PENDING with the bucket's spec (hash %s)", row.State, row.RequestSHA256, got.RequestSHA256)
			}
			if move == "held" && storedGen != "m1" {
				rt.Fatalf("the tag moved while the first spec write was held, yet the spec pinned %s; want m1", storedGen)
			}
			order, ok := explain(specModel{tag: "m1"}, groups, func(m specModel) bool {
				return m.hash == got.RequestSHA256 && m.gen == storedGen
			})
			if !ok {
				rt.Fatalf("no sequential order explains the replies %v with stored hash %.12s pinned %s", all, got.RequestSHA256, storedGen)
			}
			rt.Logf("explained by %v", order)
		})
	})
}
