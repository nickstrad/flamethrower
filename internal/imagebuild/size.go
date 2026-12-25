package imagebuild

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// BlockSize is the ext4 block size every image is built with.
const BlockSize = 4096

// InodeSize is the ext4 inode size every image is built with.
const InodeSize = 256

// DefaultHeadroomPct is the free space added on top of what the tree needs, as a
// percentage of the tree's data blocks; FixedSlack is added on top of that.
const (
	DefaultHeadroomPct = 10
	FixedSlack         = 8 << 20
)

// Usage is what a staged tree needs from a filesystem.
type Usage struct {
	Inodes     int   // distinct inodes, the root included
	DataBlocks int64 // file, directory and long-symlink blocks
}

func ceilDiv(a, b int64) int64 { return (a + b - 1) / b }

// Measure walks a staged tree and counts what it needs. Hard links count once.
func Measure(dir string) (Usage, error) {
	var u Usage
	type ino struct{ dev, ino uint64 }
	seen := map[ino]bool{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && !fi.IsDir() && st.Nlink > 1 {
			k := ino{uint64(st.Dev), st.Ino}
			if seen[k] {
				return nil
			}
			seen[k] = true
		}
		u.Inodes++
		switch {
		case fi.IsDir():
			ents, err := os.ReadDir(p)
			if err != nil {
				return err
			}
			bytes := int64(24) // "." and ".."
			for _, e := range ents {
				bytes += 8 + (int64(len(e.Name()))+3)&^3
			}
			// Entries are not packed perfectly as a directory grows: count half again.
			blocks := ceilDiv(bytes*3/2, BlockSize)
			if blocks > 1 {
				blocks++ // an index or extent block
			}
			u.DataBlocks += blocks
		case fi.Mode()&fs.ModeSymlink != 0:
			if fi.Size() >= 60 { // shorter targets live in the inode
				u.DataBlocks++
			}
		case fi.Mode().IsRegular():
			b := ceilDiv(fi.Size(), BlockSize)
			if b > 0 {
				b += ceilDiv(b, 1024) // extent tree blocks, generously
			}
			u.DataBlocks += b
		}
		return nil
	})
	return u, err
}

// backupGroups counts the groups holding a superblock and descriptor copy under
// sparse_super: group 0, 1 and powers of 3, 5 and 7.
func backupGroups(groups int64) int64 {
	n := int64(0)
	if groups > 0 {
		n++
	}
	if groups > 1 {
		n++
	}
	for _, b := range []int64{3, 5, 7} {
		for p := b; p < groups; p *= b {
			n++
		}
	}
	return n
}

// SizeFor returns the image size in bytes (a whole number of MiB) and the inode count
// to pass to mkfs for a tree with usage u, with headroomPct percent of free data blocks
// plus FixedSlack. The filesystem has no journal and no resize inode (the rootfs is
// read-only in the guest), so its metadata is the inode tables, bitmaps and the
// superblock and descriptor copies, all counted here.
func SizeFor(u Usage, headroomPct int) (int64, int) {
	blocks, inodes := sizeBlocks(u, headroomPct, FixedSlack)
	const mib = 1 << 20
	return ceilDiv(blocks*BlockSize, mib) * mib, inodes
}

// sizeBlocks is the estimate in blocks before rounding to a MiB, with the fixed slack
// as a parameter, so a test can hold the estimate itself to account with no slack.
func sizeBlocks(u Usage, headroomPct int, slack int64) (int64, int) {
	inodes := u.Inodes + 32 // reserved inodes and lost+found
	data := u.DataBlocks + u.DataBlocks*int64(headroomPct)/100 + slack/BlockSize + 4
	itable := ceilDiv(int64(inodes)*InodeSize, BlockSize)
	const perGroup = 8 * BlockSize // blocks per group: one block bitmap's worth
	total := data + itable
	for i := 0; i < 20; i++ {
		groups := ceilDiv(total, perGroup)
		gdt := ceilDiv(groups*64, BlockSize)
		// Per group: two bitmaps, and one inode-table block of rounding.
		meta := groups*3 + backupGroups(groups)*(1+gdt)
		next := data + itable + meta
		// mke2fs (ext2fs_initialize) drops a last group shorter than its overhead
		// plus 50 blocks, and refuses a filesystem of one such group: make the last
		// group long enough. Its overhead is three blocks, its share of the inode
		// table, and a superblock and descriptor copy.
		ipg := ceilDiv(ceilDiv(int64(inodes), groups), BlockSize/InodeSize) * (BlockSize / InodeSize)
		overhead := 3 + ipg*InodeSize/BlockSize + 1 + gdt
		if rem := next % perGroup; rem != 0 && rem < overhead+50 {
			next += overhead + 50 - rem
		}
		if next <= total {
			break
		}
		total = next
	}
	return total, inodes
}
