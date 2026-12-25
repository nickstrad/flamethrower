//go:build linux

// Command flame-agent runs on each node: it registers with flamed, heartbeats, claims
// attempts and runs each one in a Firecracker microVM (PLAN.md sections 2.4 and 4).
//
//	flame-agent --url URL --state-dir DIR [--name NAME] [--vcpus N] [--mem-mib N] ...
//	flame-agent --version
//
// Every VMM runs under the jailer unless --jailer=off (PLAN.md D36); a jailer that cannot
// be used (not root, binary missing, digest not the pin) stops the agent at start.
// Secrets: FLAME_JOIN_TOKEN (or FLAME_JOIN_TOKEN_FILE, mode 0600), required unless
// --dev-no-auth (D37). FLAME_CRASH_AT arms crash points. Killing the agent kills its VMs
// (parent-death signal and the cgroup), and each attempt's guard then removes that
// attempt's directory and cgroup.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nickstrad/flamethrower/images"
	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/crashpoint"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
	"github.com/nickstrad/flamethrower/internal/secret"
	"github.com/nickstrad/flamethrower/internal/version"
	"github.com/nickstrad/flamethrower/internal/vmm"
	"github.com/nickstrad/flamethrower/internal/vmm/cgroup"
	"github.com/nickstrad/flamethrower/internal/vmm/firecracker"
)

func main() {
	err := run(os.Args[1:])
	switch {
	case err == nil:
	case errors.Is(err, agent.ErrSuperseded), errors.Is(err, agent.ErrNodeBusy), errors.Is(err, agent.ErrCgroupInUse),
		errors.Is(err, agent.ErrProtocolMismatch):
		// Exit 3: restarting would meet the same answer (the unit's RestartPreventExitStatus).
		fmt.Fprintf(os.Stderr, "flame-agent: %v\n", err)
		os.Exit(3)
	default:
		fmt.Fprintf(os.Stderr, "flame-agent: %v\n", err)
		os.Exit(1)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// hostArch is the node's architecture. The platform is x86_64 only (PLAN.md D26): an
// agent built for anything else refuses to start rather than register.
func hostArch() (string, error) {
	if runtime.GOARCH != "amd64" {
		return "", fmt.Errorf("flame-agent runs on x86_64 (amd64) hosts only, not %s", runtime.GOARCH)
	}
	return "amd64", nil
}

func run(args []string) error {
	host, _ := os.Hostname()
	fs := flag.NewFlagSet("flame-agent", flag.ContinueOnError)
	url := fs.String("url", envOr("FLAME_URL", "http://127.0.0.1:7700"), "flamed URL (env FLAME_URL)")
	stateDir := fs.String("state-dir", envOr("FLAME_STATE_DIR", "/var/lib/flamethrower/agent"), "state directory: identity, cache, attempts (env FLAME_STATE_DIR)")
	name := fs.String("name", envOr("FLAME_NODE_NAME", host), "node name, also names this agent's cgroup (env FLAME_NODE_NAME)")
	vcpus := fs.Int("vcpus", envInt("FLAME_VCPUS", runtime.NumCPU()), "vCPUs offered (env FLAME_VCPUS)")
	mem := fs.Int("mem-mib", envInt("FLAME_MEM_MIB", 4096), "guest memory offered, MiB (env FLAME_MEM_MIB)")
	disk := fs.Int("disk-mib", envInt("FLAME_DISK_MIB", 8192), "attempt disk offered, MiB (env FLAME_DISK_MIB)")
	cacheMiB := fs.Int64("cache-mib", int64(envInt("FLAME_CACHE_MIB", 4096)), "blob cache cap, MiB (env FLAME_CACHE_MIB)")
	reserveMiB := fs.Int64("disk-reserve-mib", int64(envInt("FLAME_DISK_RESERVE_MIB", 2048)), "free disk kept back, MiB; PLAN.md section 4 step 3 (env FLAME_DISK_RESERVE_MIB)")
	launcher := fs.String("launcher", envOr("FLAME_LAUNCHER", "sdk"), "sdk or config-file, PLAN.md 6.1 (env FLAME_LAUNCHER)")
	fcBin := fs.String("firecracker", envOr("FLAME_FIRECRACKER", "/opt/lab-firecracker/bin/firecracker"), "firecracker binary (env FLAME_FIRECRACKER)")
	jailer := fs.String("jailer", os.Getenv("FLAME_JAILER"), "jailer binary every VMM runs under (chroot, dropped privileges, seccomp; PLAN.md D36); default: the jailer beside --firecracker; \"off\" runs VMMs unjailed (env FLAME_JAILER)")
	jailerSHA := fs.String("jailer-sha256", envOr("FLAME_JAILER_SHA256", images.Pin("JAILER_BIN_SHA256_X86_64")), "digest the jailer must have; default: the pin in images/pins.env (env FLAME_JAILER_SHA256)")
	jailUID := fs.Int("jail-uid", envInt("FLAME_JAIL_UID", 0), "uid of a jailed VMM; 0 = 64000 (env FLAME_JAIL_UID)")
	jailGID := fs.Int("jail-gid", envInt("FLAME_JAIL_GID", 0), "gid of a jailed VMM; 0 = 64000 (env FLAME_JAIL_GID)")
	fcVersion := fs.String("firecracker-version", envOr("FLAME_FIRECRACKER_VERSION", "v1.19.0"), "reported Firecracker version")
	cgRoot := fs.String("cgroup-root", envOr("FLAME_CGROUP_ROOT", cgroup.DefaultRoot),
		"cgroup v2 directory this agent creates its children in; \"self\" = the agent's own (systemd Delegate=yes) cgroup (env FLAME_CGROUP_ROOT)")
	allowNoVM := fs.Bool("allow-no-vm", os.Getenv("FLAME_ALLOW_NO_VM") == "1", "start without KVM/Firecracker; register with no firecracker capability, PLAN.md 6.2 (env FLAME_ALLOW_NO_VM=1)")
	devNoAuth := fs.Bool("dev-no-auth", false, "development only: start without a join token, against a flamed started with --dev-no-auth (PLAN.md D37)")
	showVersion := fs.Bool("version", false, "print the version, commit and protocol number, and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Println(version.Line("flame-agent"))
		return nil
	}
	arch, err := hostArch()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})).With("node", *name)
	token, err := secret.Get("FLAME_JOIN_TOKEN")
	if err != nil {
		return err
	}
	if err := joinToken(token, *devNoAuth); err != nil {
		return err
	}
	jail, err := resolveJailer(*jailer, *fcBin, *jailerSHA, os.Geteuid(), *allowNoVM)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*stateDir, 0o700); err != nil {
		return err
	}
	// PLAN.md 6.2: check KVM and Firecracker at start; refuse without them unless
	// --allow-no-vm, which registers with no firecracker capability.
	var caps []string
	if !*allowNoVM {
		if err := checkVM(*fcBin); err != nil {
			return fmt.Errorf("%w (use --allow-no-vm to join without the firecracker capability)", err)
		}
		caps = []string{domain.CapFirecracker}
	}
	base := *cgRoot
	if base == "self" {
		if base, err = ownCgroup(); err != nil {
			return err
		}
	}
	root, err := cgroup.Open(filepath.Join(base, "agent-"+*name))
	if err != nil {
		return err
	}
	// The cgroup root is named by the node name, and the startup sweep kills everything
	// in it. Two agents given one name and different state directories would otherwise
	// kill each other's VMs: hold a host-wide lock on the root for the agent's life.
	unlockRoot, err := agent.LockCgroupRoot(root.Path)
	if err != nil {
		return err
	}
	defer unlockRoot()
	fcJail := firecracker.Jail{Binary: jail.Binary, UID: *jailUID, GID: *jailGID}
	fc := firecracker.Config{Binary: *fcBin, Cgroups: root, Jail: fcJail}
	var runner vmm.Runner
	if *launcher == "config-file" {
		runner, err = firecracker.New(fc)
	} else {
		runner, err = firecracker.NewSDK(fc)
	}
	if err != nil {
		return err
	}
	tr := httpapi.NewTransfer()
	cache, err := agent.NewBlobCache(filepath.Join(*stateDir, "cache"), *cacheMiB<<20, tr)
	if err != nil {
		return err
	}
	if fcJail.Enabled() {
		// A jailed VMM reads its kernel and rootfs through hard links into its chroot,
		// so cache entries are readable by the jail's group (D36): no ~110 MB copy per
		// attempt. Read-only to everyone; the cache directory stays 0700.
		_, gid := fcJail.IDs()
		if err := cache.ShareWithGroup(gid); err != nil {
			return err
		}
	}
	vi := version.Get()
	cfg := agent.Config{StateDir: *stateDir, Name: *name, Arch: arch, FCVersion: *fcVersion, Capabilities: caps,
		AgentVersion: vi.Version, Protocol: vi.Protocol,
		Capacity:   agent.Capacity{VCPUs: *vcpus, MemMiB: *mem, DiskMiB: *disk},
		CacheBytes: *cacheMiB << 20, DiskReserve: *reserveMiB << 20,
		// If this process dies mid-attempt, the guard removes that attempt's directory
		// and cgroup (slice 4: nothing is left on a node left down).
		Guard: func(id domain.AttemptID, dir string) (func(), error) {
			g, err := root.StartGuard(cgroup.AttemptName(id.String()), dir)
			if err != nil {
				return nil, err
			}
			return g.Release, nil
		}}
	n := agent.NewNode(httpapi.NewClient(*url, token), tr, runner, cache, cfg, log, crashpoint.Hit, root.Sweep)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	jailed := jail.Binary
	if jailed == "" {
		jailed = jailerOff
	}
	log.Info("flame-agent starting", "pid", os.Getpid(), "url", *url, "launcher", *launcher, "jailer", jailed, "state_dir", *stateDir,
		"version", vi.Version, "commit", vi.Commit, "protocol", vi.Protocol)
	start := time.Now()
	err = n.Run(ctx)
	log.Info("flame-agent stopped", "after", time.Since(start).Round(time.Millisecond).String(), "err", fmt.Sprint(err))
	if ctx.Err() != nil && (err == nil || errors.Is(err, context.Canceled)) {
		return nil
	}
	return err
}

func checkVM(fcBin string) error {
	f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("KVM unusable: %w", err)
	}
	f.Close()
	fi, err := os.Stat(fcBin)
	if err != nil || fi.Mode()&0o111 == 0 {
		return fmt.Errorf("firecracker binary %s not executable: %v", fcBin, err)
	}
	return nil
}

func envInt(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// ownCgroup is the agent's own cgroup v2 directory. Under systemd with Delegate=yes the
// agent may create children there; no controllers are enabled, so the agent process can
// stay in the parent (cgroup.kill needs none).
func ownCgroup() (string, error) {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "0::"); ok {
			return filepath.Join("/sys/fs/cgroup", rest), nil
		}
	}
	return "", fmt.Errorf("no cgroup v2 entry in /proc/self/cgroup")
}
