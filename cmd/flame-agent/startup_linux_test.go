//go:build linux

// Story: flame-agent jails its VMMs unless told not to, and will not start without a
// usable jailer or a join token.
//
// What these tests prove (PLAN.md D36, D37): with no --jailer value the agent uses the
// jailer beside the Firecracker binary; "off" turns it off and so does --allow-no-vm
// (nothing is ever jailed); with the jailer on, a non-root agent, a missing or
// non-executable jailer and a jailer whose digest is not the pin are each refused with a
// message that names the fix (--jailer=off among them); an empty join token is refused
// unless --dev-no-auth. The pinned digest is the one in images/pins.env.
// How they probe: resolveJailer and joinToken on real files in a temp dir; the euid is a
// parameter, so the non-root case runs as root.
// What they do not prove: the refusal through the real binary (internal/clustertest's
// TestStartupRefusals) or a jailed VMM (the jailed runner contract, demo-s5, demo-s8).
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nickstrad/flamethrower/images"
)

func TestResolveJailer(t *testing.T) {
	d := t.TempDir()
	fc := filepath.Join(d, "firecracker")
	body := []byte("#!/bin/sh\nexit 0\n")
	sum := sha256.Sum256(body)
	pin := hex.EncodeToString(sum[:])
	if err := os.WriteFile(fc, body, 0o755); err != nil {
		t.Fatal(err)
	}
	beside := filepath.Join(d, "jailer")
	other := filepath.Join(d, "other-jailer")
	for _, p := range []string{beside, other} {
		if err := os.WriteFile(p, body, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	noexec := filepath.Join(d, "noexec")
	if err := os.WriteFile(noexec, body, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name    string
		value   string
		fc      string
		want    string
		euid    int
		noVM    bool
		wantBin string
		refuse  string // substring of the error; "" = accepted
	}{
		{name: "default is the jailer beside firecracker", fc: fc, want: pin, wantBin: beside},
		{name: "a named jailer", value: other, fc: fc, want: pin, wantBin: other},
		{name: "a pin with its sha256: prefix", value: other, fc: fc, want: "sha256:" + pin, wantBin: other},
		{name: "off", value: "off", fc: fc, want: pin},
		{name: "off needs nothing", value: "off", fc: "/nonexistent/firecracker", euid: 1000},
		{name: "no VM, nothing to jail", fc: "/nonexistent/firecracker", euid: 1000, noVM: true},
		{name: "not root", fc: fc, want: pin, euid: 1000, refuse: "needs root"},
		{name: "missing", fc: "/nonexistent/firecracker", want: pin, refuse: "/nonexistent/jailer cannot be used"},
		{name: "not executable", value: noexec, fc: fc, want: pin, refuse: "not an executable file"},
		{name: "a directory", value: d, fc: fc, want: pin, refuse: "not an executable file"},
		{name: "digest is not the pin", fc: fc, want: strings.Repeat("0", 64), refuse: "not the pinned sha256:" + strings.Repeat("0", 64)},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := resolveJailer(c.value, c.fc, c.want, c.euid, c.noVM)
			if c.refuse == "" {
				if err != nil || got.Binary != c.wantBin {
					t.Fatalf("got %+v, %v; want binary %q", got, err, c.wantBin)
				}
				return
			}
			if err == nil {
				t.Fatalf("accepted (%+v), want a refusal containing %q", got, c.refuse)
			}
			if !strings.Contains(err.Error(), c.refuse) || !strings.Contains(err.Error(), "--jailer=off") {
				t.Fatalf("refusal %q: want it to contain %q and to name --jailer=off", err, c.refuse)
			}
		})
	}
}

func TestJoinTokenRequired(t *testing.T) {
	if err := joinToken("", false); err == nil || !strings.Contains(err.Error(), "--dev-no-auth") || !strings.Contains(err.Error(), "FLAME_JOIN_TOKEN") {
		t.Fatalf("empty token: %v; want a refusal naming FLAME_JOIN_TOKEN and --dev-no-auth", err)
	}
	if err := joinToken("", true); err != nil {
		t.Fatalf("empty token with --dev-no-auth: %v", err)
	}
	if err := joinToken("t", false); err != nil {
		t.Fatalf("a token: %v", err)
	}
}

func TestJailerPinIsCarried(t *testing.T) {
	if p := images.Pin("JAILER_BIN_SHA256_X86_64"); len(p) != 64 {
		t.Fatalf("jailer pin %q", p)
	}
}
