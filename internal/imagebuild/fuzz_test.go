// Story: the rootfs unpacker, fed any bytes as a tar or a layer, terminates with a staged
// tree or a typed error and never writes outside its staging directory (PLAN.md I9 for
// this decoder).
//
// What these tests prove: for fuzzed byte strings (seeded with valid trees, every hostile
// class and layers with whiteouts), AddTar never panics, every error wraps ErrRefused,
// ErrLimit or ErrFormat, and the work directory still holds only the staging tree and
// the untouched sentinel.
// How they probe: `go test -fuzz FuzzStageTar` explores; plain `go test` runs the seeds.
// What they do not prove: anything about mkfs (build_test.go).
package imagebuild

import (
	"bytes"
	"errors"
	"testing"
)

func FuzzStageTar(f *testing.F) {
	for _, h := range hostileClasses() {
		f.Add(writeTar(f, h.ents), false)
	}
	l1, l2 := twoLayers(f)
	f.Add(l1, true)
	f.Add(l2, true)
	f.Add([]byte{}, false)
	f.Add(bytes.Repeat([]byte{0}, 1024), true)
	f.Fuzz(func(t *testing.T, b []byte, layer bool) {
		lim := DefaultLimits()
		lim.MaxEntries, lim.MaxTotalBytes, lim.MaxPathLen = 200, 1<<20, 255
		s, work := newStage(t, lim, false)
		err := s.AddTar(bytes.NewReader(b), layer)
		if err != nil && !errors.Is(err, ErrRefused) && !errors.Is(err, ErrLimit) && !errors.Is(err, ErrFormat) {
			t.Fatalf("untyped error: %v", err)
		}
		outsideUntouched(t, work)
	})
}
