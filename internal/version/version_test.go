// Story: every binary says which build it is and which protocol it speaks.
//
// What these tests prove (PLAN.md D38): `--version` on flame, flamed, flame-agent and
// flame-init prints "<cmd> <version> (commit <commit>, protocol 1)" with the values the
// Makefile stamps; a build with nothing stamped and no VCS information (a tree without
// git, or `go build -buildvcs=false`) prints "devel" and "unknown" instead of failing;
// flame-init answers --version without being PID 1. A build stamped with another protocol
// number (only tests do that) reports it.
// How they probe: builds the real commands with `go build` into a temp dir and runs them.
// What they do not prove: that `make build` passes these flags (the gate's static builds
// and every demo use bin/ built by make; `make build && bin/flame --version` is in the
// work log), or what Register does with the numbers (internal/control and
// internal/clustertest).
package version

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestGetFallback(t *testing.T) {
	// A test binary carries no -X stamp and no VCS stamp.
	in := Get()
	if in.Protocol != Protocol || Protocol != 1 {
		t.Fatalf("protocol %d (const %d), want 1", in.Protocol, Protocol)
	}
	if in.Version == "" || in.Commit == "" {
		t.Fatalf("empty fallback: %+v", in)
	}
	if !strings.HasPrefix(Line("x"), "x "+in.Version+" (commit "+in.Commit+", protocol 1)") {
		t.Fatalf("line %q", Line("x"))
	}
}

func build(t *testing.T, dir, cmd string, ldflags string) string {
	t.Helper()
	out := filepath.Join(dir, cmd)
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..")
	c := exec.Command("go", "build", "-buildvcs=false", "-ldflags", ldflags, "-o", out, "./cmd/"+cmd)
	c.Dir = root
	c.Env = append(c.Environ(), "CGO_ENABLED=0")
	if b, err := c.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", cmd, err, b)
	}
	return out
}

func TestBinariesPrintVersion(t *testing.T) {
	if testing.Short() {
		t.Skip("builds four binaries")
	}
	const pkg = "github.com/nickstrad/flamethrower/internal/version"
	d := t.TempDir()
	stamped := "-X " + pkg + ".version=v9.8.7-test -X " + pkg + ".commit=0123456789abcdef"
	for _, cmd := range []string{"flame", "flamed", "flame-agent", "flame-init"} {
		bin := build(t, d, cmd, stamped)
		out, err := exec.Command(bin, "--version").CombinedOutput()
		want := cmd + " v9.8.7-test (commit 0123456789abcdef, protocol 1)\n"
		if err != nil || string(out) != want {
			t.Fatalf("%s --version: %v\n got %q\nwant %q", cmd, err, out, want)
		}
	}
	// Nothing stamped and no VCS information: the fallback, not an error.
	bin := build(t, t.TempDir(), "flamed", "")
	if out, err := exec.Command(bin, "--version").CombinedOutput(); err != nil || string(out) != "flamed devel (commit unknown, protocol 1)\n" {
		t.Fatalf("unstamped flamed --version: %v %q", err, out)
	}
	// A test build speaking another protocol says so.
	bin = build(t, t.TempDir(), "flame-agent", "-X "+pkg+".protocol=2")
	if out, err := exec.Command(bin, "--version").CombinedOutput(); err != nil || !strings.HasSuffix(string(out), ", protocol 2)\n") {
		t.Fatalf("protocol-2 flame-agent --version: %v %q", err, out)
	}
}
