// Story: the Firecracker runner keeps the runner contract on a real microVM.
//
// What these tests prove: the config-file launcher boots the pinned v1.19.0 Firecracker
// with the 6.1 guest kernel and the Flamethrower rootfs (flame-init as PID 1), inside a
// per-attempt cgroup holding a host-wide slot, and every contract case is classified as
// the plan's table says: success with verified output, empty output, non-zero exit, run
// timeout, stop, guest crash, output too large, children left running, log cap. After
// each case no process is left in the attempt's cgroup.
// How they probe: real VMs, one at a time (FLAME_TEST_KVM=1, `make test-vm`); images from
// images/build-images.sh.
// The jailed variants (slice 8) run the same cases with Firecracker under the jailer
// (chroot, uid 64000, default seccomp), for both launchers; jail_test.go proves the
// confinement itself and the launcher-kill case.
// What they do not prove: anything beyond the x86_64 image (the platform is x86_64 only, PLAN.md D26).
package runnertest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/vmm"
	"github.com/nickstrad/flamethrower/internal/vmm/cgroup"
	"github.com/nickstrad/flamethrower/internal/vmm/firecracker"
)

// FirecrackerImage loads images/out/<arch>/image.json, skipping the test if absent.
func FirecrackerImage(t testing.TB) agent.Image {
	t.Helper()
	if runtime.GOARCH != "amd64" {
		t.Skipf("Firecracker images are x86_64 only, host is %s", runtime.GOARCH)
	}
	dir := filepath.Join("..", "..", "..", "images", "out", "x86_64")
	b, err := os.ReadFile(filepath.Join(dir, "image.json"))
	if err != nil {
		t.Skipf("no image (run images/build-images.sh): %v", err)
	}
	var m struct {
		Kernel, Rootfs string
		BootArgs       string `json:"boot_args"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs(dir)
	return agent.Image{Kernel: filepath.Join(abs, m.Kernel), Rootfs: filepath.Join(abs, m.Rootfs), BootArgs: m.BootArgs}
}

// NewFirecracker builds the shipped runner for tests, with its own cgroup root.
func NewFirecracker(t testing.TB) *firecracker.Runner {
	t.Helper()
	if os.Getenv("FLAME_TEST_KVM") != "1" {
		t.Skip("set FLAME_TEST_KVM=1 to boot real microVMs")
	}
	bin := os.Getenv("FLAME_FIRECRACKER")
	if bin == "" {
		bin = "/opt/lab-firecracker/bin/firecracker"
	}
	root, err := cgroup.Open(filepath.Join(cgroup.DefaultRoot, "test-"+filepath.Base(t.TempDir())))
	if err != nil {
		t.Skipf("no cgroup v2 delegation: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(root.Path) })
	r, err := firecracker.New(firecracker.Config{Binary: bin, Cgroups: root})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestFirecrackerRunnerContract(t *testing.T) {
	r := NewFirecracker(t)
	img := FirecrackerImage(t)
	Run(t, r, img, time.Second)
}

// TestFirecrackerSDKRunnerContract runs the same contract through the Go SDK launcher
// (the slice 0 qualification's second candidate).
func TestFirecrackerSDKRunnerContract(t *testing.T) {
	_ = NewFirecracker(t) // skips unless FLAME_TEST_KVM=1
	root, err := cgroup.Open(filepath.Join(cgroup.DefaultRoot, "test-sdk-"+filepath.Base(t.TempDir())))
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = os.Remove(root.Path) })
	bin := os.Getenv("FLAME_FIRECRACKER")
	if bin == "" {
		bin = "/opt/lab-firecracker/bin/firecracker"
	}
	r, err := firecracker.NewSDK(firecracker.Config{Binary: bin, Cgroups: root})
	if err != nil {
		t.Fatal(err)
	}
	Run(t, r, FirecrackerImage(t), time.Second)
}

// jailCfg returns the jailer settings for the jailed variants, skipping when the jailer
// binary is absent. FLAME_JAILER overrides the path.
func jailCfg(t testing.TB) firecracker.Jail {
	t.Helper()
	bin := os.Getenv("FLAME_JAILER")
	if bin == "" {
		bin = "/opt/lab-firecracker/bin/jailer"
	}
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("no jailer: %v", err)
	}
	return firecracker.Jail{Binary: bin}
}

// newJailed builds a jailed runner of either launcher with its own cgroup root.
func newJailed(t testing.TB, sdkLauncher bool) (vmm.Runner, *cgroup.Root) {
	t.Helper()
	_ = NewFirecracker(t) // skips unless FLAME_TEST_KVM=1
	root, err := cgroup.Open(filepath.Join(cgroup.DefaultRoot, "test-jail-"+filepath.Base(t.TempDir())))
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = os.Remove(root.Path) })
	bin := os.Getenv("FLAME_FIRECRACKER")
	if bin == "" {
		bin = "/opt/lab-firecracker/bin/firecracker"
	}
	cfg := firecracker.Config{Binary: bin, Cgroups: root, Jail: jailCfg(t)}
	var r vmm.Runner
	if sdkLauncher {
		r, err = firecracker.NewSDK(cfg)
	} else {
		r, err = firecracker.New(cfg)
	}
	if err != nil {
		t.Fatal(err)
	}
	return r, root
}

// TestFirecrackerJailedRunnerContract runs the contract with the config-file launcher
// under the jailer (slice 8).
func TestFirecrackerJailedRunnerContract(t *testing.T) {
	r, _ := newJailed(t, false)
	Run(t, r, FirecrackerImage(t), time.Second)
}

// TestFirecrackerSDKJailedRunnerContract runs the contract with the SDK launcher (the
// default) under the jailer.
func TestFirecrackerSDKJailedRunnerContract(t *testing.T) {
	r, _ := newJailed(t, true)
	Run(t, r, FirecrackerImage(t), time.Second)
}
