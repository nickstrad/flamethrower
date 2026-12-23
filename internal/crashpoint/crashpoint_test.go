// Story: a crash point is a no-op unless FLAME_CRASH_AT named it at start; the list is
// comma-separated and tolerant of spaces. The exiting branch is exercised by the slice 3
// kill-point harness with the real binaries.
package crashpoint

import "testing"

func TestParse(t *testing.T) {
	if parse("") != nil {
		t.Fatal("empty must be nil")
	}
	m := parse("a, b,,c ")
	if !m["a"] || !m["b"] || !m["c"] || len(m) != 3 {
		t.Fatalf("got %v", m)
	}
	Hit("not-armed") // must return
}
