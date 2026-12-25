// Story: one frame of `flame top` shows the nodes, the queue and the running attempts.
//
// What these tests prove: renderTop prints queue depth and age, each node's state,
// capacity, use and agent version ("-" for an agent from before D38), each listed attempt
// with its whole job ID, says how many attempts are not listed, and drops control
// characters from a node's name and version.
// How they probe: rendering a fixed status response into a buffer.
// What they do not prove: the refresh loop, signal handling, or the server's numbers.
package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/nickstrad/flamethrower/internal/httpapi"
)

func TestRenderTop(t *testing.T) {
	st := httpapi.StatusResponse{QueueDepth: 4, QueueAgeMS: 65_000, Running: 3,
		Nodes: []httpapi.StatusNodeDTO{{NodeDTO: httpapi.NodeDTO{NodeID: "node-1", Name: "node\x1b[2J-01", Arch: "amd64",
			State: "ACTIVE", SessionID: "abcdef0123456789", Capacity: httpapi.CapacityDTO{VCPUs: 4, MemMiB: 2048, DiskMiB: 8192},
			AgentVersion: "v1.2.3\x1b[0m"},
			Used: httpapi.CapacityDTO{VCPUs: 1, MemMiB: 256, DiskMiB: 208}},
			{NodeDTO: httpapi.NodeDTO{NodeID: "node-2", Name: "old-agent", Arch: "amd64", State: "ACTIVE"}}},
		Attempts: []httpapi.StatusAttemptDTO{{JobID: "0193e5a2c7b47d0e8f3a1b2c3d4e5f60", AttemptID: "0123456789abcdef",
			Ordinal: 2, NodeID: "node-1", State: "RUNNING", AgeMS: 3000}},
	}
	var b bytes.Buffer
	if err := renderTop(&b, st); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"queue depth 4", "queue age 1m5s", "running 3", "node[2J-01", "abcdef01",
		"4c/2048M/8192M", "1c/256M/208M", "VERSION", "v1.2.3[0m", "old-agent   amd64  -  ", "0193e5a2c7b47d0e8f3a1b2c3d4e5f60", "01234567 #2", "(2 more not listed)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.ContainsRune(out, 0x1b) {
		t.Errorf("escape sequence reached the terminal: %q", out)
	}
}
