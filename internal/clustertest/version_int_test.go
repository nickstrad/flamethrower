// Story: a mixed cluster is visible, and an incompatible agent is refused once.
//
// What these tests prove (PLAN.md D38): a real flame-agent built to speak protocol 2,
// started against the real flamed (protocol 1), exits with status 3 within seconds, after
// one Register and no retry, with a message naming both protocol numbers; the systemd
// unit's RestartPreventExitStatus=3 then leaves it down, so it does not loop. An agent
// built with another version string (same protocol) registers; flamed logs a warning
// naming both versions, and `flame node ls` and `flame node ls --json` show the agent's
// version.
// How they probe: the real binaries on the compose Postgres, the agents built with
// -ldflags -X (clustertest.BuildDirWith) and started with --allow-no-vm (no VM: nothing
// here depends on one).
// What they do not prove: the HTTP reply's exact shape (internal/control's
// TestRegisterProtocolOverHTTP) or an agent from before D38 (that test registers one with
// no protocol field; old agents are not built here).
package clustertest_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/clustertest"
	"github.com/nickstrad/flamethrower/internal/vmm/cgroup"
)

func TestAgentProtocolMismatchExits(t *testing.T) {
	cfg := clustertest.Require(t)
	if os.Geteuid() != 0 {
		t.Skip("needs root: the agent creates cgroups")
	}
	const pkg = "github.com/nickstrad/flamethrower/internal/version"
	proto2, err := clustertest.BuildDirWith(t.TempDir(), "-X "+pkg+".protocol=2 -X "+pkg+".version=v-proto2", "flame-agent")
	if err != nil {
		t.Fatal(err)
	}
	other, err := clustertest.BuildDirWith(t.TempDir(), "-X "+pkg+".version=v-other-build", "flame-agent")
	if err != nil {
		t.Fatal(err)
	}
	c := clustertest.New(t, cfg, binaries(t))
	fl := c.StartFlamed("flamed", "")
	agent := func(proc string, bin clustertest.Binaries) *clustertest.Proc {
		name := c.ID + "-" + proc
		t.Cleanup(func() { _ = os.Remove(filepath.Join(cgroup.DefaultRoot, "agent-"+name)) })
		return c.Start(proc, map[string]string{"FLAME_STATE_DIR": filepath.Join(c.Dir, "state", proc), "FLAME_NODE_NAME": name},
			bin.Path(t, "flame-agent"), "--allow-no-vm", "--vcpus", "1", "--mem-mib", "512")
	}

	p2 := agent("agent-proto2", proto2)
	code, ok := p2.WaitExit(20 * time.Second)
	log := p2.LogText()
	if !ok {
		_, _ = p2.Stop(10 * time.Second)
		t.Fatalf("protocol-2 agent still running 20 s after start (it loops on a refusal). Log:\n%s", log)
	}
	if code != 3 || !strings.Contains(log, "agent speaks protocol 2, flamed speaks protocol 1") || !strings.Contains(log, "this agent speaks protocol 2") {
		t.Fatalf("protocol-2 agent: exit %d; want 3 with a message naming both numbers. Log:\n%s", code, log)
	}
	if n := strings.Count(log, "register failed; retrying"); n != 0 {
		t.Fatalf("protocol-2 agent retried Register %d times. Log:\n%s", n, log)
	}
	if strings.Count(log, "flame-agent starting") != 1 {
		t.Fatalf("protocol-2 agent started more than once. Log:\n%s", log)
	}
	t.Logf("protocol-2 agent exited %d: %s", code, strings.TrimSpace(log[strings.LastIndex(strings.TrimSpace(log), "\n")+1:]))

	ov := agent("agent-other-version", other)
	clustertest.Poll(t, 30*time.Second, "the other-version agent registered", func() bool {
		if ov.Exited() {
			t.Fatalf("other-version agent exited:\n%s", ov.LogText())
		}
		return strings.Contains(ov.LogText(), `"registered"`)
	})
	clustertest.Poll(t, 10*time.Second, "flamed's version warning", func() bool {
		return strings.Contains(fl.LogText(), "agent version differs from flamed's") && strings.Contains(fl.LogText(), "v-other-build")
	})
	r := c.CLI(nil, "node", "ls")
	if r.Code != 0 || !strings.Contains(r.Stdout, "VERSION") || !strings.Contains(r.Stdout, "v-other-build") {
		t.Fatalf("flame node ls does not show the agent's version: %s", r)
	}
	r = c.CLI(nil, "node", "ls", "--json")
	var nodes []map[string]any
	if err := json.Unmarshal([]byte(r.Stdout), &nodes); err != nil || r.Code != 0 {
		t.Fatalf("flame node ls --json: %s (%v)", r, err)
	}
	seen := false
	for _, n := range nodes {
		seen = seen || n["agent_version"] == "v-other-build"
	}
	if !seen {
		t.Fatalf("flame node ls --json has no agent_version v-other-build: %s", r.Stdout)
	}
	if code, err := ov.Stop(30 * time.Second); err != nil || code != 0 {
		t.Fatalf("stop: %d %v", code, err)
	}
}
