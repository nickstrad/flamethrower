// Package slots implements the host-wide VM slot locks (PLAN.md section 2.4): every VMM
// launch on a shared host first takes one of N flock slot files under
// /run/lock/flamethrower-vm-slots/ and passes the locked descriptor to the VMM, so the
// slot stays taken while an orphan lives.
package slots

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// DefaultDir is where the slot files live.
const DefaultDir = "/run/lock/flamethrower-vm-slots"

// DefaultCount is the four-VM ceiling on vm-1.
const DefaultCount = 4

// Slot is one held slot. File is the locked descriptor: pass it to the VMM (ExtraFiles)
// so the lock outlives this process if the VMM does.
type Slot struct {
	Index int
	File  *os.File
}

// Release closes this process's descriptor. If a VMM inherited it, the lock is held
// until that VMM exits too.
func (s *Slot) Release() error { return s.File.Close() }

// Acquire takes the first free slot, polling until ctx ends.
func Acquire(ctx context.Context, dir string, count int) (*Slot, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("slots: %w", err)
	}
	for {
		for i := 0; i < count; i++ {
			p := filepath.Join(dir, fmt.Sprintf("slot-%d", i))
			f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o644)
			if err != nil {
				return nil, fmt.Errorf("slots: open %s: %w", p, err)
			}
			if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err == nil {
				return &Slot{Index: i, File: f}, nil
			}
			if err := f.Close(); err != nil {
				return nil, fmt.Errorf("slots: close %s: %w", p, err)
			}
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("slots: no free VM slot: %w", context.Cause(ctx))
		case <-time.After(200 * time.Millisecond):
		}
	}
}
