// Story: an operator names a node the way flame node ls shows it, and a drain says
// what it did (N6, edges 16 and 22).
//
// What this test proves, with the real flamed and flame binaries as processes and fake
// agents speaking the agent HTTP API (internal/clustertest; no VM):
// TestCLINodeNamesAndDrainWait: node drain and evict take a node name or a unique ID
// prefix (the 8 characters node ls prints are enough), an ambiguous one exits 2 listing
// the candidates and changes nothing, an unknown one exits 1; node drain says the drain
// started, not that it is done; --wait returns only once the node is LEFT, and exits 4
// when its --timeout runs out first.
// How it probes: one fresh schema per run; the CLI as a process; waits are polls with
// deadlines (one fixed pause checks that a wait has not returned early).
// What it does not prove: a drain on a real agent (demo-s4 and the UX walkthrough do).
package clustertest_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/clustertest"
)

func TestCLINodeNamesAndDrainWait(t *testing.T) {
	cfg := clustertest.Require(t)
	c := clustertest.New(t, cfg, binaries(t))
	c.StartFlamed("flamed", "")
	solo := c.NewNodeNamed("solo-" + c.ID)
	twinA, twinB := c.NewNodeNamed("twin-"+c.ID), c.NewNodeNamed("twin-"+c.ID)

	// An ambiguous name: exit 2, both candidates listed, nothing drained.
	r := c.CLI(nil, "node", "drain", "twin-"+c.ID)
	want(t, "drain by an ambiguous name", r, exitUsage)
	for _, n := range []*clustertest.Node{twinA, twinB} {
		if !strings.Contains(r.Stderr, n.ID.String()) {
			t.Fatalf("the ambiguity error does not list %s:\n%s", n.ID, r)
		}
	}
	if got := c.SQL("SELECT count(*) FROM nodes WHERE state <> 'ACTIVE'"); got != "0" {
		t.Fatalf("an ambiguous drain changed %s nodes", got)
	}
	want(t, "drain of an unknown name", c.CLI(nil, "node", "drain", "nobody-"+c.ID), exitError)

	// A unique ID prefix evicts; the 8 characters node ls shows are enough.
	want(t, "evict by an 8-character prefix", c.CLI(nil, "node", "evict", twinA.ID.String()[:8]), exitOK, twinA.ID.String()+" evicted")

	// drain by name says the drain started, not that it is done.
	r = c.CLI(nil, "node", "drain", twinB.ID.String()[:8])
	want(t, "drain by prefix", r, exitOK, twinB.ID.String()+" drain started")
	if strings.Contains(r.Stdout, "drained") {
		t.Fatalf("drain without --wait claims the node is drained:\n%s", r)
	}
	// --wait --timeout on a node that never leaves: exit 4.
	want(t, "drain --wait --timeout 1s", c.CLI(nil, "node", "drain", "--wait", "--timeout", "1s", twinB.ID.String()), exitNotTerminal)

	// drain --wait by name returns once the node is LEFT, and not before.
	var mu sync.Mutex
	var got *clustertest.Result
	go func() {
		r := c.CLI(nil, "node", "drain", "--wait", solo.Name)
		mu.Lock()
		got = &r
		mu.Unlock()
	}()
	clustertest.Poll(t, 30*time.Second, "solo to be DRAINING", func() bool {
		return c.SQL(fmt.Sprintf("SELECT state FROM nodes WHERE node_id = '%s'", solo.ID)) == "DRAINING"
	})
	time.Sleep(time.Second) // a CLI that returned early would have done so by now
	mu.Lock()
	early := got
	mu.Unlock()
	if early != nil {
		t.Fatalf("drain --wait returned while the node was still DRAINING:\n%s", *early)
	}
	solo.Deregister()
	clustertest.Poll(t, 30*time.Second, "drain --wait to return", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return got != nil
	})
	want(t, "drain --wait", *got, exitOK, solo.ID.String()+" drained: LEFT")
}
