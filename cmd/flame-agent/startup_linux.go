//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// jailerOff is the --jailer value (and FLAME_JAILER value) that runs VMMs unjailed.
const jailerOff = "off"

// jailerChoice is what --jailer resolved to.
type jailerChoice struct {
	Binary string // "" = off
}

// resolveJailer applies PLAN.md D36: the jailer is on unless value is "off". An empty
// value means the default, the `jailer` beside the Firecracker binary. With the jailer on
// the agent must be root (the jailer creates a chroot, device nodes and drops to the jail
// ids), and the binary must exist, be executable and hash to wantSHA. Otherwise the agent
// refuses to start and the error says what to do. noVM (--allow-no-vm: no VMM is ever
// started) skips the checks: there is nothing to jail.
func resolveJailer(value, fcBin, wantSHA string, euid int, noVM bool) (jailerChoice, error) {
	if value == jailerOff || noVM {
		return jailerChoice{}, nil
	}
	bin := value
	if bin == "" {
		bin = filepath.Join(filepath.Dir(fcBin), "jailer")
	}
	how := "install the pinned jailer, name another with --jailer PATH (env FLAME_JAILER), " +
		"or pass --jailer=off (env FLAME_JAILER=off) to run VMMs unjailed"
	if euid != 0 {
		return jailerChoice{}, fmt.Errorf("the jailer is on (the default, PLAN.md D36) and needs root, but this agent runs as uid %d: "+
			"run flame-agent as root, or pass --jailer=off (env FLAME_JAILER=off) to run VMMs unjailed", euid)
	}
	fi, err := os.Stat(bin)
	if err != nil {
		return jailerChoice{}, fmt.Errorf("the jailer is on (the default, PLAN.md D36) but %s cannot be used: %v; %s", bin, err, how)
	}
	if !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
		return jailerChoice{}, fmt.Errorf("the jailer is on (the default, PLAN.md D36) but %s is not an executable file; %s", bin, how)
	}
	got, err := fileSHA256(bin)
	if err != nil {
		return jailerChoice{}, fmt.Errorf("the jailer is on (the default, PLAN.md D36) but %s cannot be read: %v; %s", bin, err, how)
	}
	if want := strings.ToLower(strings.TrimPrefix(wantSHA, "sha256:")); got != want {
		return jailerChoice{}, fmt.Errorf("the jailer is on (the default, PLAN.md D36) but %s has sha256:%s, not the pinned sha256:%s "+
			"(images/pins.env JAILER_BIN_SHA256_X86_64); install the pinned release, set --jailer-sha256 (env FLAME_JAILER_SHA256) "+
			"to the digest of a jailer you trust, or pass --jailer=off", bin, got, want)
	}
	return jailerChoice{Binary: bin}, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read-only
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// joinToken applies PLAN.md D37 on the agent side: an empty join token is refused
// unless devNoAuth.
func joinToken(token string, devNoAuth bool) error {
	if token == "" && !devNoAuth {
		return fmt.Errorf("refusing to start without a join token: set FLAME_JOIN_TOKEN, or FLAME_JOIN_TOKEN_FILE naming a 0600 file; " +
			"--dev-no-auth starts without one, for development against a flamed that also runs --dev-no-auth")
	}
	return nil
}
