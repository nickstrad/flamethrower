package cgroup

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// AttemptName is the name of an attempt's cgroup under the agent's root. Both launchers
// and the guard use it, so they name the same directory.
func AttemptName(attemptID string) string { return "attempt-" + attemptID }

// guardScript is the guard's whole program. $0 is the attempt's cgroup directory, $1 the
// attempt directory. A line on stdin means the owner stood the guard down: exit and touch
// nothing. EOF means every write end is closed, which happens only when the owner's
// process has died (the owner never closes it without writing first): kill whatever is
// left in the cgroup, wait (at most 30 s) until it is empty, remove the cgroup, then the
// attempt directory. Every step tolerates a path that is already gone, so a restarted
// agent's startup sweep may race it.
const guardScript = `if read -r _; then exit 0; fi
echo 1 > "$0/cgroup.kill" 2>/dev/null
i=0
while [ -e "$0/cgroup.procs" ] && read -r _ < "$0/cgroup.procs" 2>/dev/null; do
  i=$((i+1)); [ "$i" -ge 600 ] && break
  sleep 0.05
done
rmdir "$0" 2>/dev/null
rm -rf -- "$1"`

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
	return startGuard(filepath.Join(r.Path, name), filepath.Clean(dir))
}

func startGuard(cgPath, dir string) (*Guard, error) {
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("/bin/sh", "-c", guardScript, cgPath, dir)
	cmd.Stdin = pr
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
