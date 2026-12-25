// Story: the pins a binary carries are the pins in images/pins.env.
//
// What these tests prove: Pin reads the embedded pins.env, so flame-agent's jailer digest
// check (PLAN.md D36) uses the same digest preflight checks against the file.
// How they probe: compares Pin against the file read from disk, line by line.
// What they do not prove: that the pinned jailer is the one installed (flame-agent and
// flame preflight check that on the host).
package images

import (
	"os"
	"strings"
	"testing"
)

func TestPinMatchesFile(t *testing.T) {
	b, err := os.ReadFile("pins.env")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		n++
		if got := Pin(k); got != v {
			t.Errorf("Pin(%q) = %q, file says %q", k, got, v)
		}
	}
	if n == 0 || len(Pin("JAILER_BIN_SHA256_X86_64")) != 64 {
		t.Fatalf("no pins read (%d), or no jailer digest", n)
	}
	if Pin("NO_SUCH_PIN") != "" {
		t.Fatal("an absent key must read empty")
	}
}
