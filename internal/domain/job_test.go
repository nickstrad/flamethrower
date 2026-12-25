// Story: job documents are canonical, bounded and validated.
//
// What these tests prove: valid requests, specs, outcomes and results round-trip through
// their canonical encoding and bounded decoders (I9); request_sha256 is a function of the
// meaning of a request (input order and defaults do not change it, any field change
// does) (groundwork for I11); the resource rules of S4 hold at their boundaries; the
// decoders never panic on arbitrary bytes and reject unknown fields and oversize input.
// How they probe: rapid generators that construct valid requests on purpose, plus
// mutations and arbitrary byte strings.
// What they do not prove: that flamed refuses conflicting resubmits (control's
// concurrent families do that).
package domain

import (
	"errors"
	"testing"
	"time"

	"pgregory.net/rapid"
)

func genRequest() *rapid.Generator[JobRequest] {
	return rapid.Custom(func(t *rapid.T) JobRequest {
		n := rapid.IntRange(0, 4).Draw(t, "ninputs")
		var ins []Input
		var total int64
		for i := 0; i < n; i++ {
			sz := rapid.Int64Range(0, 1<<20).Draw(t, "size")
			total += (sz + 4095) / 4096 * 4096
			ins = append(ins, Input{Name: "f" + string(rune('a'+i)) + ".bin", Digest: genDigest().Draw(t, "d"), Size: sz})
		}
		out := rapid.IntRange(1, 64).Draw(t, "out")
		scratch := int((total>>20)+1) + out + rapid.IntRange(0, 64).Draw(t, "slack")
		env := map[string]string{}
		for i := 0; i < rapid.IntRange(0, 3).Draw(t, "nenv"); i++ {
			env[rapid.StringMatching(`[A-Z][A-Z0-9_]{0,8}`).Draw(t, "k")] = rapid.String().Filter(func(s string) bool {
				for _, r := range s {
					if r == 0 {
						return false
					}
				}
				return len(s) < 100
			}).Draw(t, "v")
		}
		return JobRequest{
			Image:   ImageName{Name: "alpine-base", Tag: rapid.SampledFrom([]string{"v1", "v2"}).Draw(t, "tag")},
			Command: []string{"/bin/sh", "-c", rapid.StringMatching(`[a-z ;>/.]{1,40}`).Draw(t, "cmd")},
			Env:     env, Inputs: ins,
			Resources: Resources{VCPUs: rapid.IntRange(1, 4).Draw(t, "vcpu"), MemMiB: max(128, scratch+64) + rapid.IntRange(0, 512).Draw(t, "memslack"),
				ScratchMiB: scratch, OutputMiB: out, LogMiB: rapid.IntRange(1, 16).Draw(t, "log")},
			TimeoutS: rapid.IntRange(1, 3600).Draw(t, "timeout"), MaxAttempts: rapid.IntRange(1, 5).Draw(t, "max"),
			Arch: rapid.SampledFrom([]string{ArchAny, ArchAMD64}).Draw(t, "arch"),
		}
	})
}

func testManifest() Manifest {
	return Manifest{Version: 1, Name: "alpine-base", Tag: "v1", InitContract: 1, Archs: map[string]ArchImage{
		ArchAMD64: {Kernel: DigestOf([]byte("k")), Rootfs: DigestOf([]byte("r")), BootArgs: "console=ttyS0"},
	}}
}

// Pins: I9 (spec): valid specs round-trip through the canonical bytes.
func TestSpecRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		req := genRequest().Draw(t, "req").Normalize()
		if err := req.Validate(); err != nil {
			t.Fatalf("generator built an invalid request: %v", err)
		}
		m := testManifest()
		m.Tag = req.Image.Tag
		s, err := NewSpec(NewJobID(), req, m, time.Unix(rapid.Int64Range(0, 1<<32).Draw(t, "at"), 0))
		if err != nil {
			t.Fatal(err)
		}
		b := Encode(s)
		got, err := DecodeSpec(b)
		if err != nil {
			t.Fatalf("decode: %v\n%s", err, b)
		}
		if string(Encode(got)) != string(b) {
			t.Fatalf("re-encode differs:\n%s\n%s", b, Encode(got))
		}
	})
}

// Pins: I11 groundwork: the hash depends on meaning, not on input order or defaults.
func TestRequestHashProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		req := genRequest().Draw(t, "req")
		shuffled := req
		shuffled.Inputs = rapid.Permutation(req.Inputs).Draw(t, "perm")
		if req.Hash() != shuffled.Hash() {
			t.Fatal("input order changed the hash")
		}
		changed := req
		changed.Command = append(append([]string(nil), req.Command...), "x")
		if changed.Hash() == req.Hash() {
			t.Fatal("a different command kept the hash")
		}
		changed = req
		changed.MaxAttempts = req.MaxAttempts + 1
		if changed.Hash() == req.Hash() {
			t.Fatal("a different max_attempts kept the hash")
		}
	})
}

func TestRequestDefaultsHashLikeExplicit(t *testing.T) {
	a := JobRequest{Image: ImageName{"alpine-base", "v1"}, Command: []string{"true"}}
	b := a.Normalize()
	if a.Hash() != b.Hash() {
		t.Fatal("defaults changed the hash")
	}
}

func TestResourceRuleBoundaries(t *testing.T) {
	base := JobRequest{Image: ImageName{"a", "v1"}, Command: []string{"true"}}.Normalize()
	base.Resources = Resources{VCPUs: 1, MemMiB: 192, ScratchMiB: 128, OutputMiB: 64, LogMiB: 1}
	base.Inputs = []Input{{Name: "x", Digest: DigestOf(nil), Size: 64 << 20}}
	if err := base.Validate(); err != nil {
		t.Fatalf("exactly at limit refused: %v", err)
	}
	over := base
	over.Inputs = []Input{{Name: "x", Digest: DigestOf(nil), Size: 64<<20 + 1}}
	if err := over.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatal("one byte over (rounds to a block) accepted")
	}
	mem := base
	mem.Resources.MemMiB = 191
	if err := mem.Validate(); !errors.Is(err, ErrValidation) {
		t.Fatal("scratch + 64 > mem accepted")
	}
}

// Pins: I9 (documents): arbitrary bytes give a value or a typed error, never a panic.
func TestDecodeArbitrary(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		b := rapid.SliceOf(rapid.Byte()).Draw(t, "b")
		for _, dec := range []func([]byte) error{
			func(b []byte) error { _, err := DecodeSpec(b); return err },
			func(b []byte) error { _, err := DecodeOutcome(b); return err },
			func(b []byte) error { _, err := DecodeResult(b); return err },
			func(b []byte) error { _, err := DecodeManifest(b); return err },
		} {
			if err := dec(b); err != nil && !errors.Is(err, ErrValidation) {
				t.Fatalf("untyped error %v", err)
			}
		}
	})
}

func TestDecodeRejectsUnknownAndOversize(t *testing.T) {
	if _, err := DecodeResult([]byte(`{"version":1,"surprise":true}`)); !errors.Is(err, ErrValidation) {
		t.Fatal("unknown field accepted")
	}
	big := make([]byte, MaxResultBytes+1)
	if _, err := DecodeResult(big); !errors.Is(err, ErrValidation) {
		t.Fatal("oversize accepted")
	}
}

// Pins: I9 (outcome, result) round trip.
func TestOutcomeResultRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		d := genDigest().Draw(t, "d")
		code := int32(0)
		o := Outcome{Version: 1, JobID: genJobID().Draw(t, "j"), AttemptID: genAttemptID().Draw(t, "a"),
			NodeID: NewNodeID(), SessionID: NewSessionID(), State: AttemptSucceeded, Reason: ReasonOK,
			ExitCode: &code, OutputDigest: &d, OutputLen: rapid.Int64Range(0, 1<<30).Draw(t, "len"),
			StartedAt: time.Unix(1, 0).UTC(), EndedAt: time.Unix(2, 0).UTC()}
		got, err := DecodeOutcome(Encode(o))
		if err != nil || string(Encode(got)) != string(Encode(o)) {
			t.Fatalf("outcome round trip: %v", err)
		}
		a := o.AttemptID
		r := Result{Version: 1, JobID: o.JobID, State: JobSucceeded, Reason: ReasonSucceeded, WinningAttempt: &a,
			ExitCode: &code, OutputDigest: &d, DecidedAt: time.Unix(3, 0).UTC(), Epoch: NewEpochID()}
		gr, err := DecodeResult(Encode(r))
		if err != nil || string(Encode(gr)) != string(Encode(r)) {
			t.Fatalf("result round trip: %v", err)
		}
	})
}

func FuzzDecodeSpec(f *testing.F) {
	f.Add([]byte(`{"version":1}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		s, err := DecodeSpec(b)
		if err == nil {
			if _, err := DecodeSpec(Encode(s)); err != nil {
				t.Fatalf("accepted spec does not re-decode: %v", err)
			}
		}
	})
}

// Pins: I9 and D41. A failed result naming its final attempt round-trips through the
// canonical encoding and the bounded decoder, for every combination of the new fields.
func TestFailedResultFinalAttemptRoundTrip_D41(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := genAttemptID().Draw(t, "a")
		r := Result{Version: 1, JobID: genJobID().Draw(t, "j"), State: JobFailed,
			Reason:          rapid.SampledFrom([]string{ReasonAttemptsExhausted, ReasonDispatchLimit}).Draw(t, "reason"),
			ChargedAttempts: rapid.IntRange(1, 100).Draw(t, "charged"), DecidedAt: time.Unix(3, 0).UTC(), Epoch: NewEpochID(),
			FinalAttemptID:     &a,
			FinalAttemptReason: rapid.SampledFrom([]string{ReasonExitNonzero, "output_too_large", "lost", "run_timeout"}).Draw(t, "areason")}
		if rapid.Bool().Draw(t, "has_exit") {
			c := rapid.Int32().Draw(t, "exit")
			r.FinalAttemptExitCode = &c
			r.ExitCode = &c
		}
		b := Encode(r)
		got, err := DecodeResult(b)
		if err != nil || string(Encode(got)) != string(b) {
			t.Fatalf("failed result round trip: %v\n%s", err, b)
		}
		if got.KeptAttempt() == nil || *got.KeptAttempt() != a {
			t.Fatalf("KeptAttempt of a failed result is %v, want the final attempt %s", got.KeptAttempt(), a)
		}
	})
}

// Pins: I9, I4 and D41. A result written before D41 (these are the exact bytes such a
// flamed wrote) decodes as before and re-encodes to the same bytes: the new fields are
// additive and absent from it.
func TestResultWrittenBeforeD41Decodes(t *testing.T) {
	old := []string{
		`{"version":1,"job_id":"019b4f1d7c3a7e1c9a0b1c2d3e4f5a6b","state":"FAILED","reason":"attempts_exhausted","exit_code":0,"charged_attempts":3,"executions":3,"dispatches":3,"decided_at":"2026-12-23T12:00:01.5Z","epoch":"019b4f1d7c3a7e1c9a0b1c2d3e4f5a6c"}` + "\n",
		`{"version":1,"job_id":"019b4f1d7c3a7e1c9a0b1c2d3e4f5a6b","state":"SUCCEEDED","reason":"succeeded","winning_attempt":"019b4f1d7c3a7e1c9a0b1c2d3e4f5a6d","exit_code":0,"output_digest":"sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","charged_attempts":0,"executions":1,"dispatches":1,"decided_at":"2026-12-23T12:00:01Z","epoch":"019b4f1d7c3a7e1c9a0b1c2d3e4f5a6c"}` + "\n",
		`{"version":1,"job_id":"019b4f1d7c3a7e1c9a0b1c2d3e4f5a6b","state":"CANCELLED","reason":"cancelled","charged_attempts":0,"executions":0,"dispatches":0,"decided_at":"2026-12-23T12:00:01Z","epoch":"019b4f1d7c3a7e1c9a0b1c2d3e4f5a6c"}` + "\n",
	}
	for _, s := range old {
		r, err := DecodeResult([]byte(s))
		if err != nil {
			t.Fatalf("pre-D41 result refused: %v\n%s", err, s)
		}
		if r.FinalAttemptID != nil || r.FinalAttemptReason != "" || r.FinalAttemptExitCode != nil {
			t.Fatalf("pre-D41 result decoded with final-attempt fields: %+v", r)
		}
		if got := string(Encode(r)); got != s {
			t.Fatalf("pre-D41 result re-encodes differently:\nwas %s\nnow %s", s, got)
		}
	}
	// A failed result from before D41 keeps no attempt.
	r, _ := DecodeResult([]byte(old[0]))
	if r.KeptAttempt() != nil {
		t.Fatalf("pre-D41 failed result keeps %v", r.KeptAttempt())
	}
}

// Pins: D41. The final-attempt fields are refused where they cannot be true.
func TestResultFinalAttemptRules_D41(t *testing.T) {
	a := NewAttemptID()
	code := int32(1)
	base := Result{Version: 1, JobID: NewJobID(), State: JobFailed, Reason: ReasonAttemptsExhausted,
		DecidedAt: time.Unix(3, 0).UTC(), Epoch: NewEpochID()}
	for name, mut := range map[string]func(*Result){
		"reason without id": func(r *Result) { r.FinalAttemptReason = ReasonExitNonzero },
		"exit without id":   func(r *Result) { r.FinalAttemptExitCode = &code },
		"id without reason": func(r *Result) { r.FinalAttemptID = &a },
		"on a cancelled job": func(r *Result) {
			r.State, r.Reason, r.FinalAttemptID, r.FinalAttemptReason = JobCancelled, ReasonCancelled, &a, "lost"
		},
	} {
		r := base
		mut(&r)
		if _, err := DecodeResult(Encode(r)); !errors.Is(err, ErrValidation) {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
}
