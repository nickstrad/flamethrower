// Package cgroup owns per-attempt cgroup v2 directories (PLAN.md section 2.4, S3): the
// directory is created before the VMM starts, the VMM is born inside it (clone3 with
// CLONE_INTO_CGROUP via SysProcAttr.UseCgroupFD), and it is killed by cgroup membership
// (cgroup.kill, then wait until cgroup.events says it is no longer populated) — never by
// name or pattern.
package cgroup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Root is a cgroup v2 directory this process owns, holding one child per attempt. It must
// contain no processes itself (cgroup v2's no-internal-processes rule).
type Root struct{ Path string }

// DefaultRoot is the base used on a host where the agent runs as root without systemd
// delegation.
const DefaultRoot = "/sys/fs/cgroup/flamethrower"

// Open creates the root directory if needed and checks it supports cgroup.kill.
func Open(path string) (*Root, error) {
	if err := os.MkdirAll(path, 0o755); err != nil {
		return nil, fmt.Errorf("cgroup: create root %s: %w", path, err)
	}
	if _, err := os.Stat(filepath.Join(path, "cgroup.kill")); err != nil {
		return nil, fmt.Errorf("cgroup: %s has no cgroup.kill (cgroup v2 with kernel ≥5.14 required): %w", path, err)
	}
	return &Root{Path: path}, nil
}

// Group is one attempt's cgroup.
type Group struct {
	Path string
	dir  *os.File
}

// Create makes the attempt's cgroup. name must be a single path component.
func (r *Root) Create(name string) (*Group, error) {
	if name == "" || strings.ContainsAny(name, "/\x00") || name == "." || name == ".." {
		return nil, fmt.Errorf("cgroup: bad name %q", name)
	}
	p := filepath.Join(r.Path, name)
	if err := os.Mkdir(p, 0o755); err != nil {
		return nil, fmt.Errorf("cgroup: create %s: %w", p, err)
	}
	d, err := os.Open(p)
	if err != nil {
		return nil, fmt.Errorf("cgroup: open %s: %w", p, err)
	}
	return &Group{Path: p, dir: d}, nil
}

// FD is the directory descriptor to pass as SysProcAttr.CgroupFD.
func (g *Group) FD() int { return int(g.dir.Fd()) }

// Procs lists the PIDs in the group.
func Procs(path string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(path, "cgroup.procs"))
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(bytes.TrimSpace(b))), nil
}

// Kill kills every process in the cgroup and waits until the cgroup is no longer populated.
func Kill(ctx context.Context, path string) error {
	if err := os.WriteFile(filepath.Join(path, "cgroup.kill"), []byte("1"), 0o644); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("cgroup: kill %s: %w", path, err)
	}
	return WaitEmpty(ctx, path)
}

// WaitEmpty waits until the cgroup is no longer populated ("populated 0" in
// cgroup.events), or is gone.
//
// An empty cgroup.procs is not enough (F1, 2026-12-23 review): a process killed while it
// holds a lot of memory or many threads, as a running VMM does, leaves cgroup.procs as
// soon as its thread group starts dying, while its threads are still exiting and still
// count as members. Until they finish, the cgroup is populated and rmdir fails with
// EBUSY.
func WaitEmpty(ctx context.Context, path string) error {
	for {
		pop, err := populated(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !pop {
			return nil
		}
		select {
		case <-ctx.Done():
			p, _ := Procs(path)
			return fmt.Errorf("cgroup: %s still populated (procs %v): %w", path, p, ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// populated reports the "populated" key of the cgroup's cgroup.events.
func populated(path string) (bool, error) {
	b, err := os.ReadFile(filepath.Join(path, "cgroup.events"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		return false, fmt.Errorf("cgroup: read events of %s: %w", path, err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) == 2 && f[0] == "populated" {
			return f[1] != "0", nil
		}
	}
	return false, fmt.Errorf("cgroup: %s/cgroup.events has no populated key: %q", path, b)
}

// RemoveWait bounds how long removeDir retries a cgroup that is still busy, whatever the
// caller's context allows. It matches the attempt guard's bound.
const RemoveWait = 30 * time.Second

// removeDir removes an (emptied) cgroup directory. The kernel refuses with EBUSY while
// the cgroup is still populated or has child cgroups, which a just-killed process can
// cause for a moment after WaitEmpty saw it empty; so EBUSY is retried, with backoff,
// until the directory is gone, the context ends or RemoveWait passes. Any other error,
// and a cgroup still busy at the end, is returned. A directory already gone is success.
func removeDir(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, RemoveWait)
	defer cancel()
	delay := 5 * time.Millisecond
	for {
		err := os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if !errors.Is(err, syscall.EBUSY) {
			return fmt.Errorf("cgroup: %w", err)
		}
		select {
		case <-ctx.Done():
			p, _ := Procs(path)
			return fmt.Errorf("cgroup: remove %s: still busy after retrying (procs %v): %w (%v)", path, p, syscall.EBUSY, ctx.Err())
		case <-time.After(delay):
		}
		if delay < 200*time.Millisecond {
			delay *= 2
		}
	}
}

// Kill kills the group's processes and waits until it is empty.
func (g *Group) Kill(ctx context.Context) error { return Kill(ctx, g.Path) }

// Remove kills anything left, then removes the directory.
func (g *Group) Remove(ctx context.Context) error {
	err := Kill(ctx, g.Path)
	if cerr := g.dir.Close(); cerr != nil && err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return removeDir(ctx, g.Path)
}

// Sweep kills and removes every child cgroup of the root: what a starting agent does
// before it registers (leftovers from a previous life). It returns the names removed.
func (r *Root) Sweep(ctx context.Context) ([]string, error) {
	ents, err := os.ReadDir(r.Path)
	if err != nil {
		return nil, fmt.Errorf("cgroup: list %s: %w", r.Path, err)
	}
	var removed []string
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(r.Path, e.Name())
		// Bounded per leftover: a starting agent's context has no deadline of its own.
		cctx, cancel := context.WithTimeout(ctx, RemoveWait)
		err := Kill(cctx, p)
		if err == nil {
			err = removeDir(cctx, p)
		}
		cancel()
		if err != nil {
			return removed, err
		}
		removed = append(removed, e.Name())
	}
	return removed, nil
}
