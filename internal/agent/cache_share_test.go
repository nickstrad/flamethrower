// Story: a jailed node's cache entries can be linked into a jail without being exposed.
//
// What these tests prove (PLAN.md D36): without sharing, every entry is mode 0600 in the
// agent's own group; after ShareWithGroup(gid), every entry already present and every one
// fetched later is mode 0440, group gid, owner unchanged, so the jail's group can read it
// and nobody can write it; reopening the cache without sharing makes entries private
// again. The cache directory stays 0700 throughout.
// How they probe: the real cache on real files with the fake transfer; as root, so the
// group can be set to the default jail id 64000.
// What they do not prove: that the runner links instead of copying (the firecracker
// package's jail tests), or that a jailed VMM boots from a linked entry (the jailed
// runner contract and demo-s8).
package agent

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func entryMode(t *testing.T, p string) (os.FileMode, uint32, uint32) {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	sys := st.Sys().(*syscall.Stat_t)
	return st.Mode().Perm(), sys.Uid, sys.Gid
}

func TestCacheShareWithGroup(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to give entries the jail's group")
	}
	const jailGID = 64000
	refs, tr := newBlobs([]int{100, 200})
	dir := filepath.Join(t.TempDir(), "cache")
	c, err := NewBlobCache(dir, 1<<20, tr)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.Acquire(ctx, refs[0]); err != nil {
		t.Fatal(err)
	}
	if m, _, g := entryMode(t, c.Path(refs[0].Digest)); m != 0o600 || g != uint32(os.Getegid()) {
		t.Fatalf("private entry: mode %o gid %d, want 600 gid %d", m, g, os.Getegid())
	}
	// An entry present before sharing, and one fetched after it.
	if err := c.ShareWithGroup(jailGID); err != nil {
		t.Fatal(err)
	}
	if err := c.Acquire(ctx, refs[1]); err != nil {
		t.Fatal(err)
	}
	for _, r := range refs {
		m, u, g := entryMode(t, c.Path(r.Digest))
		if m != 0o440 || g != jailGID || u != uint32(os.Geteuid()) {
			t.Fatalf("shared entry %s: mode %o uid %d gid %d, want 440 uid %d gid %d", r.Digest, m, u, g, os.Geteuid(), jailGID)
		}
		checkBlob(t, c, r)
	}
	if m, _, _ := entryMode(t, dir); m != 0o700 {
		t.Fatalf("cache directory mode %o, want 700", m)
	}
	// A later life without the jailer makes them private again.
	c2, err := NewBlobCache(dir, 1<<20, tr)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range refs {
		if m, _, g := entryMode(t, c2.Path(r.Digest)); m != 0o600 || g != uint32(os.Getegid()) {
			t.Fatalf("reopened unshared entry: mode %o gid %d, want 600 gid %d", m, g, os.Getegid())
		}
	}
}
