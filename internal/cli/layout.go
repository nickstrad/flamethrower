package cli

import (
	"os"
	"path/filepath"
)

// DefaultHome is where install-node.sh puts a node's release, pins, guest image,
// Firecracker and jailer (PLAN.md D35).
const DefaultHome = "/opt/flamethrower"

// Layout says where `flame preflight` and `flame run-local` find the pins, the guest image
// and the Firecracker pair: an installed release, or a checkout.
type Layout struct {
	Kind     string // "installed" or "checkout"
	Home     string // installed: the release prefix; checkout: the working directory
	Pins     string
	ImageDir string
	// Installed: <home>/bin/{firecracker,jailer}. Checkout: empty, so the pins'
	// FC_PREFIX (/opt/lab-firecracker on vm-1) decides.
	Firecracker, Jailer string
	Why                 string // the rule that chose, for the preflight INFO row
}

// resolveLayout picks the layout in one fixed order (PLAN.md D35, chunk n2-install):
//  1. FLAME_HOME, when set: an installed release there.
//  2. The release the binary was installed from: <dir>/bin/flame with <dir>/pins.env.
//  3. A checkout: the working directory holds images/pins.env.
//  4. The default install, /opt/flamethrower.
func resolveLayout(getenv func(string) string, cwd, exe string, exists func(string) bool) Layout {
	installed := func(home, why string) Layout {
		return Layout{Kind: "installed", Home: home, Why: why,
			Pins: filepath.Join(home, "pins.env"), ImageDir: filepath.Join(home, "images", "x86_64"),
			Firecracker: filepath.Join(home, "bin", "firecracker"), Jailer: filepath.Join(home, "bin", "jailer")}
	}
	if h := getenv("FLAME_HOME"); h != "" {
		return installed(h, "installed release at FLAME_HOME="+h)
	}
	if exe != "" {
		if h := filepath.Dir(filepath.Dir(exe)); exists(filepath.Join(h, "pins.env")) {
			return installed(h, "installed release: pins.env beside this binary's bin/ in "+h)
		}
	}
	if cwd != "" && exists(filepath.Join(cwd, "images", "pins.env")) {
		return Layout{Kind: "checkout", Home: cwd, Why: "checkout: the working directory holds images/pins.env",
			Pins: filepath.Join(cwd, "images", "pins.env"), ImageDir: filepath.Join(cwd, "images", "out", "x86_64")}
	}
	return installed(DefaultHome, "installed release at the default "+DefaultHome+" (no FLAME_HOME, no pins.env beside the binary, no checkout here)")
}

// hostLayout resolves the layout for this process.
func hostLayout() Layout {
	cwd, _ := os.Getwd()
	exe, err := os.Executable()
	if err == nil {
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
	} else {
		exe = ""
	}
	return resolveLayout(os.Getenv, cwd, exe, func(p string) bool {
		fi, err := os.Stat(p)
		return err == nil && fi.Mode().IsRegular()
	})
}
