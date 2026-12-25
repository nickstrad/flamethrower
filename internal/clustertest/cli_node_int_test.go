// Story: an operator names a node the way flame node ls shows it (N6, edge 16).
//
// What this test proves, with the real flamed and flame binaries as processes and fake
// agents speaking the agent HTTP API (internal/clustertest; no VM):
// TestCLINodeNames: node drain and evict take a node name or a unique ID
// prefix (the 8 characters node ls prints are enough), an ambiguous one exits 2 listing
// the candidates and changes nothing, an unknown one exits 1.
// How it probes: one fresh schema per run; the CLI as a process; waits are polls with
// deadlines.
// What it does not prove: a drain on a real agent (demo-s4 and the UX walkthrough do).
package clustertest_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nickstrad/flamethrower/internal/clustertest"
)

func TestCLINodeNames(t *testing.T) {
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

	want(t, "drain by name", c.CLI(nil, "node", "drain", solo.Name), exitOK, solo.ID.String())
	if got := c.SQL(fmt.Sprintf("SELECT state FROM nodes WHERE node_id = '%s'", solo.ID)); got != "DRAINING" {
		t.Fatalf("solo is %s after drain by name, want DRAINING", got)
	}
}
