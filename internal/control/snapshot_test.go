// Story: the state snapshot adds up, and its completion counters stay bounded.
//
// What these tests prove: every job state is present in a snapshot; queue depth is the
// PENDING count; queue age is the age of the oldest PENDING job, never negative and zero
// with an empty queue; running is the sum of the nodes' live attempts; an attempt end is
// counted once however often it is reported, and whatever reason string an agent wrote,
// the counters' keys stay inside the known set and their memory stays bounded.
// How they probe: rapid draws store counts (with accepted times before and after "now")
// and sequences of attempt ends from a small pool, and compares with a direct restatement.
// What they do not prove: that the store counts rows correctly or that the service calls
// the counters at the right places (snapshot_int_test.go does).
package control

import (
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/domain"
)

func TestSnapshotMathProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		now := time.Unix(1_800_000_000, 0)
		st := StoreStats{Jobs: map[domain.JobState]int{}, Nodes: map[NodeClass]int{}}
		for _, k := range rapid.SliceOfDistinct(rapid.SampledFrom(jobStates), rapid.ID).Draw(t, "states") {
			st.Jobs[k] = rapid.IntRange(1, 1000).Draw(t, "n")
		}
		var oldest time.Duration
		if st.Jobs[domain.JobPending] > 0 {
			oldest = time.Duration(rapid.Int64Range(-int64(time.Hour), int64(1000*time.Hour)).Draw(t, "age"))
			at := now.Add(-oldest)
			st.OldestPending = &at
		}
		running := 0
		for _, n := range rapid.SliceOfN(rapid.IntRange(1, 8), 0, 5).Draw(t, "usage") {
			st.Usage = append(st.Usage, NodeUsage{NodeID: domain.NewNodeID(), Attempts: n})
			running += n
		}

		s := buildSnapshot(st, now)
		if len(s.Jobs) != len(jobStates) {
			t.Fatalf("job states: %v", s.Jobs)
		}
		for _, k := range jobStates {
			if s.Jobs[k] != st.Jobs[k] {
				t.Fatalf("%s: %d, want %d", k, s.Jobs[k], st.Jobs[k])
			}
		}
		if s.QueueDepth != st.Jobs[domain.JobPending] {
			t.Fatalf("depth %d", s.QueueDepth)
		}
		if want := max(oldest, 0); s.QueueAge != want {
			t.Fatalf("age %v, want %v", s.QueueAge, want)
		}
		if s.Running != running {
			t.Fatalf("running %d, want %d", s.Running, running)
		}
	})
}

func TestNodeStatesProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		class := rapid.Custom(func(t *rapid.T) NodeClass {
			return NodeClass{rapid.SampledFrom([]NodeState{NodeActive, NodeDraining, NodeLost, NodeLeft}).Draw(t, "s"),
				rapid.SampledFrom([]string{domain.ArchAMD64, domain.ArchARM64}).Draw(t, "a")}
		})
		s := Snapshot{Nodes: rapid.MapOf(class, rapid.IntRange(1, 100)).Draw(t, "nodes")}
		got := s.NodeStates()
		total, want := 0, 0
		for _, n := range got {
			total += n
		}
		for _, n := range s.Nodes {
			want += n
		}
		if len(got) != 4 || total != want {
			t.Fatalf("%v from %v", got, s.Nodes)
		}
	})
}

func TestCompletionCountersProperty(t *testing.T) {
	ids := []domain.AttemptID{domain.NewAttemptID(), domain.NewAttemptID(), domain.NewAttemptID()}
	rapid.Check(t, func(t *rapid.T) {
		c := &counters{}
		model := map[string]map[domain.AttemptID]bool{}
		reason := rapid.OneOf(rapid.SampledFrom(completionReasons), rapid.String())
		for range rapid.IntRange(0, 40).Draw(t, "calls") {
			a, r := rapid.SampledFrom(ids).Draw(t, "attempt"), reason.Draw(t, "reason")
			c.attemptEnded(a, r)
			k := completionReason(r)
			if model[k] == nil {
				model[k] = map[domain.AttemptID]bool{}
			}
			model[k][a] = true
		}
		got := c.completionsSnapshot()
		if len(got) != len(completionReasons) {
			t.Fatalf("keys outside the bounded set: %v", got)
		}
		for k, n := range got {
			if !slices.Contains(completionReasons, k) || n != uint64(len(model[k])) {
				t.Fatalf("%q: %d, want %d", k, n, len(model[k]))
			}
		}
	})
}

func TestCompletionMemoryIsBounded(t *testing.T) {
	c := &counters{}
	for range 2*countedRing + 7 {
		c.attemptEnded(domain.NewAttemptID(), domain.ReasonOK)
	}
	if len(c.seen) != countedRing {
		t.Fatalf("remembered %d attempt ends, cap %d", len(c.seen), countedRing)
	}
	if n := c.completionsSnapshot()[domain.ReasonOK]; n != 2*countedRing+7 {
		t.Fatalf("counted %d", n)
	}
}
