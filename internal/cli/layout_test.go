// Story: `flame preflight` and `flame run-local` find their pins and guest image whether
// they run from an installed release or from a checkout.
//
// What these tests prove (PLAN.md D35, chunk n2-install): the layout is chosen in one fixed
// order: FLAME_HOME when set; else the release the binary was installed from (a
// `pins.env` beside the binary's `bin/` directory); else a checkout when the working
// directory holds `images/pins.env`; else the default install at /opt/flamethrower. An
// installed layout takes every path (pins, images, Firecracker, jailer) from its home and
// never from a checkout; a checkout takes pins and images from the working directory and
// leaves Firecracker to the pins' FC_PREFIX. The reason given names the rule that chose.
// How they probe: resolveLayout with a fake environment and a fake file system, over
// fixed cases and generated combinations (rapid).
// What they do not prove: that the files found are the right files (preflight's digest
// rows do that), or the real os.Executable lookup.
package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func fakeFS(files ...string) func(string) bool {
	m := map[string]bool{}
	for _, f := range files {
		m[filepath.Clean(f)] = true
	}
	return func(p string) bool { return m[filepath.Clean(p)] }
}

func env(kv ...string) func(string) string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) string { return m[k] }
}

func TestResolveLayoutCases(t *testing.T) {
	cases := []struct {
		name     string
		getenv   func(string) string
		cwd, exe string
		files    []string
		kind     string
		home     string
		why      string
	}{
		{name: "FLAME_HOME wins over everything", getenv: env("FLAME_HOME", "/srv/ft"), cwd: "/src/flamethrower",
			exe: "/opt/x/bin/flame", files: []string{"/src/flamethrower/images/pins.env", "/opt/x/pins.env"},
			kind: "installed", home: "/srv/ft", why: "FLAME_HOME"},
		{name: "installed release beside the binary wins over a checkout cwd", getenv: env(), cwd: "/src/flamethrower",
			exe: "/opt/x/bin/flame", files: []string{"/src/flamethrower/images/pins.env", "/opt/x/pins.env"},
			kind: "installed", home: "/opt/x", why: "beside"},
		{name: "a checkout's own binary in a checkout", getenv: env(), cwd: "/src/flamethrower",
			exe: "/src/flamethrower/bin/flame", files: []string{"/src/flamethrower/images/pins.env"},
			kind: "checkout", home: "/src/flamethrower", why: "images/pins.env"},
		{name: "a dist binary run from a checkout", getenv: env(), cwd: "/src/flamethrower",
			exe: "/src/flamethrower/dist/flame-linux-amd64", files: []string{"/src/flamethrower/images/pins.env"},
			kind: "checkout", home: "/src/flamethrower", why: "images/pins.env"},
		{name: "nothing found: the default install", getenv: env(), cwd: "/root", exe: "/usr/local/bin/flame",
			kind: "installed", home: DefaultHome, why: "default"},
		{name: "empty FLAME_HOME is unset", getenv: env("FLAME_HOME", ""), cwd: "/root", exe: "/usr/local/bin/flame",
			kind: "installed", home: DefaultHome, why: "default"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := resolveLayout(c.getenv, c.cwd, c.exe, fakeFS(c.files...))
			if l.Kind != c.kind || l.Home != c.home || !strings.Contains(l.Why, c.why) {
				t.Fatalf("got %+v, want kind %s home %s why ~%q", l, c.kind, c.home, c.why)
			}
			checkPaths(t, l)
		})
	}
}

// checkPaths: the paths a layout hands out follow from its kind and home.
func checkPaths(t *testing.T, l Layout) {
	t.Helper()
	switch l.Kind {
	case "installed":
		want := Layout{Kind: l.Kind, Home: l.Home, Why: l.Why,
			Pins: filepath.Join(l.Home, "pins.env"), ImageDir: filepath.Join(l.Home, "images", "x86_64"),
			Firecracker: filepath.Join(l.Home, "bin", "firecracker"), Jailer: filepath.Join(l.Home, "bin", "jailer")}
		if l != want {
			t.Fatalf("installed layout paths %+v, want %+v", l, want)
		}
	case "checkout":
		if l.Pins != filepath.Join(l.Home, "images", "pins.env") || l.ImageDir != filepath.Join(l.Home, "images", "out", "x86_64") ||
			l.Firecracker != "" || l.Jailer != "" {
			t.Fatalf("checkout layout paths %+v", l)
		}
	default:
		t.Fatalf("unknown kind %q", l.Kind)
	}
}

// The precedence, over generated combinations of what is present.
func TestResolveLayoutPrecedenceProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		dir := rapid.SampledFrom([]string{"/a", "/b/c", "/opt/flamethrower", "/src/ft"})
		home := ""
		if rapid.Bool().Draw(t, "flame_home_set") {
			home = dir.Draw(t, "flame_home")
		}
		cwd := dir.Draw(t, "cwd")
		exeHome := dir.Draw(t, "exe_home")
		exe := filepath.Join(exeHome, "bin", "flame")
		var files []string
		besideExe := rapid.Bool().Draw(t, "pins_beside_exe")
		if besideExe {
			files = append(files, filepath.Join(exeHome, "pins.env"))
		}
		checkout := rapid.Bool().Draw(t, "checkout_cwd")
		if checkout {
			files = append(files, filepath.Join(cwd, "images", "pins.env"))
		}
		l := resolveLayout(env("FLAME_HOME", home), cwd, exe, fakeFS(files...))
		var wantKind, wantHome string
		switch {
		case home != "":
			wantKind, wantHome = "installed", home
		case besideExe:
			wantKind, wantHome = "installed", exeHome
		case checkout:
			wantKind, wantHome = "checkout", cwd
		default:
			wantKind, wantHome = "installed", DefaultHome
		}
		if l.Kind != wantKind || l.Home != wantHome {
			t.Fatalf("got %s at %s, want %s at %s (files %v)", l.Kind, l.Home, wantKind, wantHome, files)
		}
		if l.Why == "" {
			t.Fatalf("no reason given: %+v", l)
		}
		// A checkout under an installed binary's home never leaks into an installed layout.
		if l.Kind == "installed" && strings.Contains(l.Pins, filepath.Join("images", "pins.env")) {
			t.Fatalf("installed layout uses checkout pins: %+v", l)
		}
	})
}
