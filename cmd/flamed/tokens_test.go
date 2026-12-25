// Story: flamed will not serve without both tokens unless asked to.
//
// What these tests prove (PLAN.md D37): serveTokens refuses an empty FLAME_JOIN_TOKEN or
// FLAME_API_TOKEN, naming each missing one and --dev-no-auth; with --dev-no-auth it
// returns what is set; the _FILE form counts as set.
// How they probe: serveTokens with the environment set per case (t.Setenv).
// What they do not prove: the refusal through the real binary, before any store is
// opened (internal/clustertest's TestStartupRefusals).
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServeTokens(t *testing.T) {
	for _, c := range []struct {
		join, api string
		dev       bool
		refuse    []string // substrings of the refusal; nil = accepted
	}{
		{join: "j", api: "a"},
		{api: "a", refuse: []string{"FLAME_JOIN_TOKEN", "--dev-no-auth"}},
		{join: "j", refuse: []string{"FLAME_API_TOKEN", "--dev-no-auth"}},
		{refuse: []string{"FLAME_JOIN_TOKEN", "FLAME_API_TOKEN", "--dev-no-auth"}},
		{dev: true},
		{join: "j", dev: true},
	} {
		t.Setenv("FLAME_JOIN_TOKEN", c.join)
		t.Setenv("FLAME_API_TOKEN", c.api)
		t.Setenv("FLAME_JOIN_TOKEN_FILE", "")
		t.Setenv("FLAME_API_TOKEN_FILE", "")
		join, api, err := serveTokens(c.dev)
		if c.refuse == nil {
			if err != nil || join != c.join || api != c.api {
				t.Fatalf("%+v: got %q %q %v", c, join, api, err)
			}
			continue
		}
		if err == nil {
			t.Fatalf("%+v: accepted", c)
		}
		for _, s := range c.refuse {
			if !strings.Contains(err.Error(), s) {
				t.Fatalf("%+v: refusal %q does not name %s", c, err, s)
			}
		}
	}
	// The _FILE form is a token too.
	f := filepath.Join(t.TempDir(), "join")
	if err := os.WriteFile(f, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLAME_JOIN_TOKEN", "")
	t.Setenv("FLAME_JOIN_TOKEN_FILE", f)
	t.Setenv("FLAME_API_TOKEN", "a")
	if join, _, err := serveTokens(false); err != nil || join == "" {
		t.Fatalf("token from file: %q %v", join, err)
	}
}
