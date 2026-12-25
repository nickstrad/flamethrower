// Package version says which build a binary is and which agent protocol it speaks
// (PLAN.md D38). Every command prints Line() for --version; flame-agent sends Get().Version
// and Protocol with Register, and flamed refuses an agent whose protocol differs.
//
// The Makefile sets version and commit with -ldflags -X from `git describe` and `git
// rev-parse`. A build without them (go build, go run, go test, a tree with no VCS) falls
// back to what the Go toolchain stamped into the binary, and then to "devel"/"unknown".
//
// Imports: the standard library only (cmd/flame-init links it; check-imports.sh).
package version

import (
	"fmt"
	"runtime/debug"
	"strconv"
)

// Protocol is the agent/control-plane protocol number. It rises only when an agent and a
// flamed on either side of a change cannot work together (PLAN.md D38). An agent that
// sends no protocol (a build from before D38) speaks protocol 1.
const Protocol = 1

// Set by the Makefile: -ldflags '-X github.com/nickstrad/flamethrower/internal/version.version=…'.
// protocol is a string so a test can build an agent that speaks another number; product
// builds never set it.
var (
	version  string
	commit   string
	protocol string
)

// Info is one binary's identity.
type Info struct {
	Version  string `json:"version"`
	Commit   string `json:"commit"`
	Protocol int    `json:"protocol"`
}

// Get returns this binary's version, commit and protocol number.
func Get() Info {
	in := Info{Version: version, Commit: commit, Protocol: Protocol}
	if p, err := strconv.Atoi(protocol); err == nil && p > 0 {
		in.Protocol = p
	}
	if in.Version == "" || in.Commit == "" {
		bv, bc, dirty := fromBuildInfo()
		if in.Commit == "" {
			in.Commit = bc
		}
		if in.Version == "" {
			switch {
			case bv != "" && bv != "(devel)":
				in.Version = bv
			case bc != "unknown":
				in.Version = "devel-" + short(bc)
				if dirty {
					in.Version += "-dirty"
				}
			default:
				in.Version = "devel"
			}
		}
	}
	return in
}

// Line is what --version prints: "<cmd> <version> (commit <commit>, protocol <n>)".
func Line(cmd string) string {
	in := Get()
	return fmt.Sprintf("%s %s (commit %s, protocol %d)", cmd, in.Version, in.Commit, in.Protocol)
}

// fromBuildInfo reads the module version and VCS stamp the toolchain embedded, if any.
func fromBuildInfo() (ver, rev string, dirty bool) {
	rev = "unknown"
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "", rev, false
	}
	ver = bi.Main.Version
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			if s.Value != "" {
				rev = s.Value
			}
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	return ver, rev, dirty
}

func short(rev string) string {
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}
