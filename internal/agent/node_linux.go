package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// lockStateDir holds an exclusive flock on the state directory for the agent's life, so
// one host cannot run two agents on one identity (PLAN.md section 2.4).
func lockStateDir(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("state directory %s is locked by another agent: %w", dir, err)
	}
	return func() { f.Close() }, nil
}

func diskFree(dir string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// LockCgroupRoot takes an exclusive, non-blocking flock keyed by the cgroup root's path
// under /run/lock, held for the agent's life. The startup sweep kills everything in the
// root, and the root is named by the node name, so two agents given one name and
// different state directories would otherwise kill each other's VMs.
func LockCgroupRoot(path string) (func(), error) {
	sum := sha256.Sum256([]byte(path))
	dir := "/run/lock/flamethrower-agent-cgroups"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	lp := filepath.Join(dir, hex.EncodeToString(sum[:8])+".lock")
	f, err := os.OpenFile(lp, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("%w: %s (lock %s): give each agent its own --name", ErrCgroupInUse, path, lp)
	}
	_ = f.Truncate(0)
	_, _ = f.WriteString(path + "\n")
	return func() { f.Close() }, nil
}
