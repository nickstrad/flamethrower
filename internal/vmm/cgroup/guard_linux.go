package cgroup

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// AttemptName is the name of an attempt's cgroup under the agent's root. Both launchers
// and the guard use it, so they name the same directory.
func AttemptName(attemptID string) string { return "attempt-" + attemptID }

// guardScript is the guard's whole program. $0 is the attempt's cgroup directory, $1 the
// attempt directory, $2 the bound in milliseconds on retrying the cgroup's removal. A line on stdin means the owner stood the guard down: exit and touch
// nothing. EOF means every write end is closed, which happens only when the owner's
// process has died (the owner never closes it without writing first): kill whatever is
// left in the cgroup, remove the cgroup, then the attempt directory.
//
// The cgroup is removed by retrying rmdir until the directory is gone, not by waiting for
// an empty cgroup.procs and trying once (F1, 2026-12-23 review): a dying VMM leaves
// cgroup.procs before its threads have finished exiting, and until they have the cgroup
// is populated and rmdir fails with EBUSY. rmdir succeeding (or the directory being gone)
// is the one reliable sign. Each retry re-arms cgroup.kill, the delay backs off from
// 10 ms to 200 ms, and the whole wait is bounded ($2: RemoveWait). A cgroup still
// there after that, or an attempt directory that cannot be removed, is reported on the
// guard's stderr (the agent's, inherited) and the guard exits 1.
//
// Every step tolerates a path that is already gone, so a restarted agent's startup
// sweep may race it.
const guardScript = `if read -r _; then exit 0; fi
rc=0
echo 1 > "$0/cgroup.kill" 2>/dev/null
waited=0 d=10
while [ -d "$0" ]; do
  rmdir "$0" 2>/dev/null && break
  [ -d "$0" ] || break
  if [ "$waited" -ge "$2" ]; then
    echo "flame-agent attempt guard: cannot remove cgroup $0 after ${waited} ms: $(rmdir "$0" 2>&1); procs: $(cat "$0/cgroup.procs" 2>&1 | tr '\n' ' ')" >&2
    rc=1
    break
  fi
  echo 1 > "$0/cgroup.kill" 2>/dev/null
  sleep "0.$(printf '%03d' "$d")"
  waited=$((waited + d))
  d=$((d * 2)); [ "$d" -gt 200 ] && d=200
done
if ! rm -rf -- "$1"; then
  echo "flame-agent attempt guard: cannot remove attempt directory $1" >&2
  rc=1
fi
exit $rc`

// Guard keeps one attempt's local state (its cgroup and its attempt directory) from
// outliving the agent that owns it (PLAN.md slice 4: no attempt directory or cgroup is
// left on any node, including one left down; SOL-1).
//
// The agent's own code removes both on every path it lives through. The one path it
// cannot run is its own death: a SIGKILLed agent's VMM dies with it (parent-death signal,
// or the jailer watchdog), but the directory and the empty cgroup stayed until the
// agent's next start. The guard is a tiny shell, started with the attempt and outside
// its cgroup (a cgroup cannot be removed by a process inside it), holding the read end of
// a pipe whose only write end the agent keeps (close-on-exec, so no VMM or other child
// inherits it). On the normal path the agent removes the state itself and then calls
// Release, which writes a line: the guard exits without acting. If the agent dies first,
// the guard reads EOF and removes that one attempt's state.
//
// It cannot race live work: it acts only after its owner is dead, and only on paths
// named by its own attempt ID, which is never reused (a later attempt on this node has
// another ID, so another directory and cgroup).
type Guard struct {
	cmd  *exec.Cmd
	w    *os.File
	once sync.Once
}

// StartGuard starts the guard for the attempt whose cgroup is <r.Path>/<name> (it need
// not exist yet) and whose directory is dir (absolute; need not exist yet).
func (r *Root) StartGuard(name, dir string) (*Guard, error) {
	if name == "" || strings.ContainsAny(name, "/\x00") || name == "." || name == ".." {
		return nil, fmt.Errorf("cgroup: bad name %q", name)
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) == "/" {
		return nil, fmt.Errorf("cgroup: guard needs an absolute attempt directory, got %q", dir)
	}
	return startGuard(filepath.Join(r.Path, name), filepath.Clean(dir), RemoveWait)
}

func startGuard(cgPath, dir string, wait time.Duration) (*Guard, error) {
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("/bin/sh", "-c", guardScript, cgPath, dir, strconv.FormatInt(wait.Milliseconds(), 10))
	cmd.Stdin = pr
	// A failure to clean up is reported where the agent's own log goes. The guard's other
	// output is discarded.
	cmd.Stderr = os.Stderr
	// Its own session: a signal to the agent's process group (Ctrl-C) must not take it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		pr.Close()
		pw.Close()
		return nil, fmt.Errorf("cgroup: start attempt guard: %w", err)
	}
	pr.Close()
	return &Guard{cmd: cmd, w: pw}, nil
}

// PID is the guard's process ID.
func (g *Guard) PID() int { return g.cmd.Process.Pid }

// Release stands the guard down and reaps it. The caller removes the attempt's state
// itself (before Release, so a death in between still leaves the guard to do it). Safe
// to call more than once; a nil Guard is a no-op.
func (g *Guard) Release() {
	if g == nil {
		return
	}
	g.once.Do(func() {
		_, _ = g.w.Write([]byte("release\n"))
		g.w.Close()
		_ = g.cmd.Wait()
	})
}
