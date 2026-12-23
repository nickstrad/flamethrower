// Story: a guest's console is recorded into numbered segment files that a live follower
// and the final upload read. Whatever the chunking of console writes, whenever the
// segment is sealed early (Flush, every 2 s while the VM runs) and wherever the host is
// lost, the sealed segments are numbered 1..k without gaps, their concatenation is a
// prefix of the console bytes up to the cap, and once closed it is exactly the first
// min(captured, cap) bytes with the byte count and truncation right (PLAN.md slice 6).
package agent

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"pgregory.net/rapid"
)

func readSegments(t *rapid.T, s *LogSpool, upto []int) []byte {
	var out []byte
	for i, seq := range upto {
		if seq != i+1 {
			t.Fatalf("sealed segments %v are not 1..k without gaps", upto)
		}
		b, err := os.ReadFile(s.SegmentPath(seq))
		if err != nil {
			t.Fatalf("segment %d: %v", seq, err)
		}
		if len(b) == 0 {
			t.Fatalf("segment %d is empty", seq)
		}
		out = append(out, b...)
	}
	return out
}

func TestLogSpoolPropertySegmentsArePrefixOfConsole(t *testing.T) {
	base := t.TempDir()
	n := 0
	rapid.Check(t, func(t *rapid.T) {
		n++
		dir := filepath.Join(base, fmt.Sprint(n))
		capBytes := rapid.Int64Range(0, 4096).Draw(t, "cap")
		segSize := rapid.Int64Range(1, 1024).Draw(t, "segment")
		s, err := NewLogSpool(dir, capBytes, segSize)
		if err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var sealed []int
		s.OnSeal(func(seq int) { mu.Lock(); sealed = append(sealed, seq); mu.Unlock() })
		var console []byte
		steps := rapid.IntRange(0, 40).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			if rapid.IntRange(0, 4).Draw(t, "op") == 0 {
				s.Flush()
			} else {
				p := rapid.SliceOfN(rapid.Byte(), 0, 700).Draw(t, "chunk")
				if w, err := s.Write(p); w != len(p) || err != nil {
					t.Fatalf("Write = %d, %v; the console must never block or fail", w, err)
				}
				console = append(console, p...)
			}
			// A host lost here: what a follower or the bucket can hold is the sealed segments.
			mu.Lock()
			got := readSegments(t, s, sealed)
			mu.Unlock()
			limit := min(int64(len(console)), capBytes)
			if !bytes.Equal(got, console[:len(got)]) || int64(len(got)) > limit {
				t.Fatalf("sealed segments (%d bytes) are not a prefix of the console up to the cap", len(got))
			}
		}
		k, err := s.Close()
		if err != nil {
			t.Fatal(err)
		}
		all := make([]int, k)
		for i := range all {
			all[i] = i + 1
		}
		got := readSegments(t, s, all)
		want := console[:min(int64(len(console)), capBytes)]
		if !bytes.Equal(got, want) {
			t.Fatalf("closed log is %d bytes, want the first %d console bytes", len(got), len(want))
		}
		rec, dropped, segs := s.Stats()
		if rec != int64(len(want)) || dropped != int64(len(console))-rec || segs != k {
			t.Fatalf("Stats = %d recorded, %d dropped, %d segments; want %d, %d, %d", rec, dropped, segs, len(want), len(console)-len(want), k)
		}
		if truncated := dropped > 0; truncated != (int64(len(console)) > capBytes) {
			t.Fatalf("truncation flag wrong")
		}
	})
}
