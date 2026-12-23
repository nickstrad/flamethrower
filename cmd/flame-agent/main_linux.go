//go:build linux

// Command flame-agent runs on each node: it registers with flamed, heartbeats, claims
// attempts and runs each one in a Firecracker microVM (PLAN.md sections 2.4 and 4).
//
//	flame-agent --url URL --state-dir DIR [--name NAME] [--vcpus N] [--mem-mib N] ...
//
// Secrets: FLAME_JOIN_TOKEN (or FLAME_JOIN_TOKEN_FILE, mode 0600). FLAME_CRASH_AT arms
// crash points. Killing the agent kills its VMs (parent-death signal and the cgroup).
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
	"syscall"
	"time"

	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/crashpoint"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
	"github.com/nickstrad/flamethrower/internal/secret"
	"github.com/nickstrad/flamethrower/internal/vmm"
	"github.com/nickstrad/flamethrower/internal/vmm/cgroup"
	"github.com/nickstrad/flamethrower/internal/vmm/firecracker"
)

func main() {
	err := run(os.Args[1:])
	switch {
	case err == nil:
	case errors.Is(err, agent.ErrSuperseded), errors.Is(err, agent.ErrNodeBusy):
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

func goArch() string {
	if runtime.GOARCH == "arm64" {
		return "arm64"
	}
	return "amd64"
}

func run(args []string) error {
	host, _ := os.Hostname()
	fs := flag.NewFlagSet("flame-agent", flag.ContinueOnError)
	url := fs.String("url", envOr("FLAME_URL", "http://127.0.0.1:7700"), "flamed URL")
	stateDir := fs.String("state-dir", "/var/lib/flamethrower/agent", "state directory (identity, cache, attempts)")
	name := fs.String("name", host, "node name (also names this agent's cgroup)")
	vcpus := fs.Int("vcpus", runtime.NumCPU(), "vCPUs offered")
	mem := fs.Int("mem-mib", 4096, "guest memory offered (MiB)")
	disk := fs.Int("disk-mib", 8192, "attempt disk offered (MiB)")
	cacheMiB := fs.Int64("cache-mib", 4096, "blob cache cap (MiB)")
	reserveMiB := fs.Int64("disk-reserve-mib", 1024, "free disk kept back (MiB)")
	launcher := fs.String("launcher", "sdk", "sdk or config-file (PLAN.md 6.1)")
	fcBin := fs.String("firecracker", envOr("FLAME_FIRECRACKER", "/opt/lab-firecracker/bin/firecracker"), "firecracker binary")
	fcVersion := fs.String("firecracker-version", "v1.19.0", "reported Firecracker version")
	cgRoot := fs.String("cgroup-root", cgroup.DefaultRoot, "cgroup v2 directory this agent may create children in")
	allowNoVM := fs.Bool("allow-no-vm", false, "start without KVM/Firecracker; register with no firecracker capability (PLAN.md 6.2)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})).With("node", *name)
	token, err := secret.Get("FLAME_JOIN_TOKEN")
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
	root, err := cgroup.Open(filepath.Join(*cgRoot, "agent-"+*name))
	if err != nil {
		return err
	}
	fc := firecracker.Config{Binary: *fcBin, Cgroups: root}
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
	cfg := agent.Config{StateDir: *stateDir, Name: *name, Arch: goArch(), FCVersion: *fcVersion, Capabilities: caps,
		Capacity:   agent.Capacity{VCPUs: *vcpus, MemMiB: *mem, DiskMiB: *disk},
		CacheBytes: *cacheMiB << 20, DiskReserve: *reserveMiB << 20}
	n := agent.NewNode(httpapi.NewClient(*url, token), tr, runner, cache, cfg, log, crashpoint.Hit, root.Sweep)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("flame-agent starting", "pid", os.Getpid(), "url", *url, "launcher", *launcher, "state_dir", *stateDir)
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
