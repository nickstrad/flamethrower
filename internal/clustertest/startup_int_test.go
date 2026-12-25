// Story: the real flamed and flame-agent refuse to start in an unsafe default, and say how
// to ask for it.
//
// What these tests prove (PLAN.md D36, D37): `flamed serve` with an empty join token, an
// empty API token or both exits non-zero within seconds, naming each empty token and
// --dev-no-auth, and with --dev-no-auth it serves; flame-agent with an empty join token
// exits non-zero naming FLAME_JOIN_TOKEN and --dev-no-auth; flame-agent with no --jailer
// on a host where no jailer sits beside its Firecracker binary exits non-zero naming
// --jailer=off, and with a jailer there whose digest is not the pin it exits non-zero
// naming the pin; with --jailer=off it starts and registers.
// How they probe: the real binaries on the compose Postgres (own schema) with the
// cluster's environment; Firecracker is a stand-in script in the cluster's directory
// (the agent never launches it). A process that is still running after its deadline is
// a failure: before D36/D37 every one of these started. This file uses only clustertest
// APIs from before D36-D38, so it also ran against that code as the witness.
// What they do not prove: a jailed VMM (demo-s5, demo-s8 and the jailed runner contract),
// or the refusal of a non-root agent (cmd/flame-agent's TestResolveJailer: the test runs
// as root).
package clustertest_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/clustertest"
	"github.com/nickstrad/flamethrower/internal/vmm/cgroup"
)

// mustRefuse waits for p to exit non-zero and requires its log to name every want.
func mustRefuse(t *testing.T, p *clustertest.Proc, wants ...string) {
	t.Helper()
	code, ok := p.WaitExit(20 * time.Second)
	if !ok {
		_, _ = p.Stop(10 * time.Second)
		t.Fatalf("%s is still running 20 s after start; want a refusal naming %q. Log:\n%s", p.Name, wants, p.LogText())
	}
	log := p.LogText()
	if code == 0 {
		t.Fatalf("%s exited 0; want a refusal naming %q. Log:\n%s", p.Name, wants, log)
	}
	for _, w := range wants {
		if !strings.Contains(log, w) {
			t.Fatalf("%s exited %d without naming %q. Log:\n%s", p.Name, code, w, log)
		}
	}
	t.Logf("%s refused (exit %d): %s", p.Name, code, strings.TrimSpace(log))
}

func TestStartupRefusals(t *testing.T) {
	cfg := clustertest.Require(t)
	if os.Geteuid() != 0 {
		t.Skip("needs root: the agent creates cgroups")
	}
	if f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0); err != nil {
		t.Skipf("the agent refuses to start without /dev/kvm: %v", err)
	} else {
		f.Close()
	}
	c := clustertest.New(t, cfg, binaries(t))
	c.Migrate()
	flamed := c.Bin.Path(t, "flamed")

	// D37: flamed.
	mustRefuse(t, c.Start("flamed-no-tokens", map[string]string{"FLAME_JOIN_TOKEN": "", "FLAME_API_TOKEN": ""}, flamed, "serve"),
		"FLAME_JOIN_TOKEN", "FLAME_API_TOKEN", "--dev-no-auth")
	mustRefuse(t, c.Start("flamed-no-api-token", map[string]string{"FLAME_API_TOKEN": ""}, flamed, "serve"),
		"FLAME_API_TOKEN", "--dev-no-auth")
	mustRefuse(t, c.Start("flamed-no-join-token", map[string]string{"FLAME_JOIN_TOKEN": ""}, flamed, "serve"),
		"FLAME_JOIN_TOKEN", "--dev-no-auth")
	dev := c.Start("flamed-dev", map[string]string{"FLAME_JOIN_TOKEN": "", "FLAME_API_TOKEN": ""}, flamed, "serve", "--dev-no-auth")
	c.WaitHealthy(dev, 30*time.Second)
	if r := c.CLI(map[string]string{"FLAME_API_TOKEN": ""}, "node", "ls"); r.Code != 0 {
		t.Fatalf("flamed --dev-no-auth: flame node ls without a token: %s", r)
	}
	if code, err := dev.Stop(10 * time.Second); err != nil {
		t.Fatalf("stop flamed --dev-no-auth: code %d, %v", code, err)
	}
	c.StartFlamed("flamed", "")

	// D36 and D37: flame-agent. Firecracker is a stand-in the agent never runs.
	fcDir := filepath.Join(c.Dir, "fc")
	if err := os.MkdirAll(fcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(fcDir, "firecracker")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	agentBin := c.Bin.Path(t, "flame-agent")
	agent := func(proc string, extra map[string]string, args ...string) *clustertest.Proc {
		name := c.ID + "-" + proc
		cgRoot := filepath.Join(cgroup.DefaultRoot, "agent-"+name)
		t.Cleanup(func() { _ = os.Remove(cgRoot) })
		env := map[string]string{"FLAME_STATE_DIR": filepath.Join(c.Dir, "state", proc), "FLAME_NODE_NAME": name}
		for k, v := range extra {
			env[k] = v
		}
		return c.Start(proc, env, agentBin, append([]string{"--firecracker", fake, "--vcpus", "1", "--mem-mib", "512"}, args...)...)
	}
	mustRefuse(t, agent("agent-no-token", map[string]string{"FLAME_JOIN_TOKEN": ""}, "--jailer=off"),
		"FLAME_JOIN_TOKEN", "--dev-no-auth")
	mustRefuse(t, agent("agent-no-jailer", nil), filepath.Join(fcDir, "jailer"), "--jailer=off")
	if err := os.WriteFile(filepath.Join(fcDir, "jailer"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustRefuse(t, agent("agent-wrong-jailer", nil), "not the pinned sha256:", "--jailer=off")

	// Unjailed on purpose: it starts and registers.
	ok := agent("agent-unjailed", nil, "--jailer=off")
	clustertest.Poll(t, 30*time.Second, "the unjailed agent registered", func() bool {
		if ok.Exited() {
			t.Fatalf("agent --jailer=off exited:\n%s", ok.LogText())
		}
		return strings.Contains(ok.LogText(), `"registered"`)
	})
	if code, err := ok.Stop(30 * time.Second); err != nil || code != 0 {
		t.Fatalf("stop agent --jailer=off: code %d, %v\n%s", code, err, ok.LogText())
	}
}
