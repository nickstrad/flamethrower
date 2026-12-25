// Story: the agent property's green run means something only if its cases reached the
// regions its oracles watch, so what they reached is part of the verdict.
//
// What these tests prove: nothing on their own. agentCoverageVerdict fails
// TestAgentAgainstControlPlane when its cases, taken together, never reached a required
// event, and prints the line the gate reads: "MODEL COVERAGE TestAgentAgainstControlPlane:
// <reached>/<required>" and the missing events. Required (Fable's review of the
// strengthening build, finding 1): a running VM carried past SelfFence by a stall (the
// a2 oracle's region); a drain, an evict, a supersede and a restart each with running VMs;
// every agent crash point, read from internal/agent's source so a new one is required
// before the property reaches it; a transfer fault that fired; and both protocol
// budgets run out on the clock: a held fetch and a held upload ended by their budget,
// and an attempt charged stage_timeout and one charged collect_timeout (finding 2).
// TestAgentCoverageVerdictFailsWhenMissing is the negative leg, and
// TestAgentCrashPointsAreLiterals fails if a crash point is not a string literal (the
// scan could not see it).
// How they probe: the stats the actions and oracles count; a regexp over the source.
// What they do not prove: that reaching a region exercised it well (the oracles after
// every step do that).
package agentprop_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/nickstrad/flamethrower/internal/domain"
)

var (
	crashCallRE = regexp.MustCompile(`\bn\.crash\(`)
	crashLitRE  = regexp.MustCompile(`\bn\.crash\("([a-z0-9_.]+)"\)`)
)

// agentCrashPoints reads the crash points from internal/agent's non-test source. It
// fails the test if a crash call's argument is not a string literal.
func agentCrashPoints(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("../agent/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no internal/agent source found (%v)", err)
	}
	seen := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		calls, lits := crashCallRE.FindAllStringIndex(src, -1), crashLitRE.FindAllStringSubmatch(src, -1)
		if len(calls) != len(lits) {
			t.Fatalf("%s: %d n.crash( calls but %d with a string-literal point: write every crash point as a literal "+
				"so the coverage verdict requires it", f, len(calls), len(lits))
		}
		for _, m := range lits {
			seen[m[1]] = true
		}
	}
	var out []string
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	if len(out) == 0 {
		t.Fatal("the scan found no agent crash point")
	}
	return out
}

// agentCoverage is what TestAgentAgainstControlPlane's cases must reach.
func agentCoverage(t *testing.T) []string {
	req := []string{
		"self-fence: a running VM crossed SelfFence",
		"drain:with-running-vms",
		"evict:with-running-vms",
		"supersede:with-running-vms",
		"restart:with-running-vms",
		"fault:transfer fired",
		"budget: hangGet ended by the budget",
		"budget: hangPut ended by the budget",
		"attempt reason " + domain.ReasonStageTimeout,
		// A collect timeout is a stop report; flamed records it as "stopped:<reason>"
		// (pgstore's heartbeat settlement).
		"attempt reason stopped:" + domain.ReasonCollectTimeout,
	}
	for _, p := range agentCrashPoints(t) {
		req = append(req, "crash:"+p)
	}
	return req
}

func agentMissing(st *stats, required []string) []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []string
	for _, k := range required {
		if st.m[k] == 0 {
			out = append(out, k)
		}
	}
	return out
}

// agentCoverageVerdict prints the coverage line and fails the test if a required event
// was never reached. ran is how many of the property's groups ran: the requirement is on
// all of them together, so a run narrowed by -run to some groups (a pinned regression
// seed replays one) is not judged, and prints no N/M line for the gate to read as one.
func agentCoverageVerdict(t *testing.T, st *stats, required []string, ran int) {
	t.Helper()
	name := "TestAgentAgainstControlPlane"
	if t.Failed() {
		fmt.Printf("MODEL COVERAGE %s: not judged (the property failed)\n", name)
		return
	}
	if ran < len(groups) {
		fmt.Printf("MODEL COVERAGE %s: not judged (%d of %d groups ran)\n", name, ran, len(groups))
		return
	}
	miss := agentMissing(st, required)
	fmt.Printf("MODEL COVERAGE %s: %d/%d\n", name, len(required)-len(miss), len(required))
	if len(miss) > 0 {
		fmt.Printf("MODEL COVERAGE %s: never reached: %s\n", name, strings.Join(miss, "; "))
		t.Errorf("coverage: the cases never reached %d required events: %s (a property that never reached a region says nothing about it)",
			len(miss), strings.Join(miss, "; "))
	}
}

func TestAgentCoverageVerdictFailsWhenMissing(t *testing.T) {
	req := agentCoverage(t)
	if got := agentMissing(&stats{m: map[string]int{}}, req); len(got) != len(req) {
		t.Fatalf("an empty run is missing %d of %d required events", len(got), len(req))
	}
	full := &stats{m: map[string]int{}}
	for _, k := range req {
		full.m[k] = 1
	}
	if got := agentMissing(full, req); len(got) != 0 {
		t.Fatalf("a run that reached everything is missing %v", got)
	}
	delete(full.m, "self-fence: a running VM crossed SelfFence")
	if got := agentMissing(full, req); len(got) != 1 {
		t.Fatalf("a run that never crossed SelfFence is missing %v", got)
	}
}

func TestAgentCrashPointsAreLiterals(t *testing.T) {
	t.Logf("agent crash points the verdict requires: %v", agentCrashPoints(t))
	src := "n.crash(\"agent.x\")\nn.crash(point)\n"
	if c, l := len(crashCallRE.FindAllStringIndex(src, -1)), len(crashLitRE.FindAllStringSubmatch(src, -1)); c != 2 || l != 1 {
		t.Fatalf("the scan counted %d calls and %d literals in a source with one of each kind", c, l)
	}
}
