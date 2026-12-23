// Package cgroup owns per-attempt cgroup v2 directories (PLAN.md section 2.4, S3): the
// directory is created before the VMM starts, the VMM is born inside it (clone3 with
// CLONE_INTO_CGROUP via SysProcAttr.UseCgroupFD), and it is killed by cgroup membership
// (cgroup.kill, then wait until cgroup.procs is empty) — never by name or pattern.
package cgroup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

// Kill kills every process in the cgroup and waits until cgroup.procs is empty.
func Kill(ctx context.Context, path string) error {
	if err := os.WriteFile(filepath.Join(path, "cgroup.kill"), []byte("1"), 0o644); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("cgroup: kill %s: %w", path, err)
	}
	return WaitEmpty(ctx, path)
}

// WaitEmpty polls cgroup.procs until it is empty.
func WaitEmpty(ctx context.Context, path string) error {
	for {
		p, err := Procs(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("cgroup: read procs of %s: %w", path, err)
		}
		if len(p) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("cgroup: %s still has %d processes: %w", path, len(p), ctx.Err())
		case <-time.After(20 * time.Millisecond):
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
	if rerr := os.Remove(g.Path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return fmt.Errorf("cgroup: remove %s: %w", g.Path, rerr)
	}
	return nil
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
		if err := Kill(ctx, p); err != nil {
			return removed, err
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return removed, fmt.Errorf("cgroup: remove %s: %w", p, err)
		}
		removed = append(removed, e.Name())
	}
	return removed, nil
}
