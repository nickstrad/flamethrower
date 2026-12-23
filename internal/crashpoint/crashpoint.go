// Package crashpoint makes a process exit at a named point (PLAN.md section 7, layer 4).
// It is a no-op unless FLAME_CRASH_AT is set when the process starts.
package crashpoint

import (
	"fmt"
	"os"
	"strings"
)

// ExitCode is the status a crash point exits with, so harnesses can tell it from a fault.
const ExitCode = 86

var armed = parse(os.Getenv("FLAME_CRASH_AT"))

func parse(v string) map[string]bool {
	if v == "" {
		return nil
	}
	m := map[string]bool{}
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			m[p] = true
		}
	}
	return m
}

// Hit exits the process immediately (no deferred calls, no flush) if point is armed.
func Hit(point string) {
	if armed[point] {
		fmt.Fprintf(os.Stderr, "crashpoint: exiting at %s\n", point)
		os.Exit(ExitCode)
	}
}

// Armed reports whether any crash point is set.
func Armed() bool { return len(armed) > 0 }
