package cli

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/guestio"
	"github.com/nickstrad/flamethrower/internal/preflight"
	"github.com/nickstrad/flamethrower/internal/vmm"
	"github.com/nickstrad/flamethrower/internal/vmm/cgroup"
	"github.com/nickstrad/flamethrower/internal/vmm/firecracker"
	"github.com/nickstrad/flamethrower/internal/vmm/slots"
)

// hostArch names the image directory and pin suffix for this host. The platform is
// x86_64 only (PLAN.md D26); preflight fails on any other host.
func hostArch() string {
	return "x86_64"
}

func preflightCmd(env *Env) *cobra.Command {
	var o preflight.Options
	var pins, imageDir string
	var remote, noServices bool
	c := &cobra.Command{Use: "preflight", Short: "Check this host can run Flamethrower (KVM, pinned Firecracker and images, cgroups, launcher qualification, services)",
		Long: `Prints one row per check: PASS, FAIL or PENDING with its evidence, then a verdict:
PASS only if every row passed. Paths and digests default from --pins and --image-dir.
--remote adds the network checks of PLAN.md section 4.2 (flamed's advertised URL, the
advertised S3 endpoint, a signed round trip), run on the node as the service user.
Output (--json): {host, arch, rows[{name,status,evidence,leg}], verdict, elapsed}.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := preflight.ReadPins(pins)
			if err != nil && pins != "" {
				fmt.Fprintf(env.Err, "flame: pins: %v\n", err)
			}
			up := strings.ToUpper(hostArch())
			def := func(v *string, d string) {
				if *v == "" {
					*v = d
				}
			}
			prefix := p["FC_PREFIX"]
			if prefix == "" {
				prefix = "/opt/lab-firecracker"
			}
			def(&o.Firecracker, prefix+"/bin/firecracker")
			def(&o.FirecrackerSHA256, p["FC_BIN_SHA256_"+up])
			def(&o.Jailer, envOr("FLAME_JAILER", prefix+"/bin/jailer"))
			def(&o.JailerSHA256, p["JAILER_BIN_SHA256_"+up])
			def(&o.KernelSHA256, p["KERNEL_SHA256_"+up])
			if imageDir != "" {
				if m, err := readImageDir(imageDir); err == nil {
					def(&o.Kernel, filepath.Join(imageDir, m.Kernel))
					def(&o.Rootfs, filepath.Join(imageDir, m.Rootfs))
					def(&o.BootArgs, m.BootArgs)
					if b, err := os.ReadFile(filepath.Join(imageDir, "image.json")); err == nil {
						if i := strings.Index(string(b), `"rootfs_sha256":"`); i >= 0 {
							def(&o.RootfsSHA256, string(b[i+17:i+17+64]))
						}
					}
				}
			}
			def(&o.CgroupRoot, filepath.Join(cgroup.DefaultRoot, fmt.Sprintf("preflight-%d", os.Getpid())))
			def(&o.SlotDir, slots.DefaultDir)
			defer os.Remove(o.CgroupRoot)
			if !noServices {
				o.Services = preflight.Services(preflight.ServiceOptions{PGURL: os.Getenv("FLAME_PG_URL"),
					S3Endpoint: os.Getenv("FLAME_S3_ENDPOINT"), S3Bucket: envOr("FLAME_S3_BUCKET", "flamethrower"),
					S3AccessKey: os.Getenv("FLAME_S3_ACCESS_KEY"), S3Secret: os.Getenv("FLAME_S3_SECRET_KEY")})
			}
			if remote {
				inner := o.Services
				o.Services = func(r *preflight.Report) {
					if inner != nil {
						inner(r)
					}
					remoteRows(env, r)
				}
			}
			rep := preflight.Host(o)
			if env.JSON {
				if err := env.printJSON(rep); err != nil {
					return err
				}
			} else {
				fmt.Fprintf(env.Out, "flame preflight on %s (%s)\n", rep.Host, rep.Arch)
				for _, r := range rep.Rows {
					fmt.Fprintf(env.Out, "  %-8s %-70s %s\n", r.Status, r.Name, r.Evidence)
				}
				fmt.Fprintf(env.Out, "VERDICT: %s (%s)\n", rep.Verdict, rep.Elapsed)
			}
			if rep.Verdict == "FAIL" {
				return fmt.Errorf("preflight failed")
			}
			return nil
		}}
	f := c.Flags()
	f.StringVar(&pins, "pins", "images/pins.env", "pins file (KEY=VALUE)")
	f.StringVar(&imageDir, "image-dir", filepath.Join("images", "out", hostArch()), "image directory (image.json)")
	f.StringVar(&o.Firecracker, "firecracker", "", "firecracker binary path")
	f.StringVar(&o.FirecrackerSHA256, "firecracker-sha256", "", "expected firecracker digest (hex)")
	f.StringVar(&o.Kernel, "kernel", "", "guest kernel path")
	f.StringVar(&o.KernelSHA256, "kernel-sha256", "", "expected kernel digest (hex)")
	f.StringVar(&o.Rootfs, "rootfs", "", "guest rootfs path")
	f.StringVar(&o.RootfsSHA256, "rootfs-sha256", "", "expected rootfs digest (hex)")
	f.BoolVar(&o.SkipVM, "skip-vm", false, "skip the launcher qualification (reported PENDING)")
	f.BoolVar(&o.Jailed, "jailed", os.Getenv("FLAME_JAILER") != "", "also qualify the sdk launcher under the jailer (default on when FLAME_JAILER is set)")
	f.IntVar(&o.JailUID, "jail-uid", envIntOr("FLAME_JAIL_UID", 0), "uid of a jailed VMM; 0 = 64000 (env FLAME_JAIL_UID)")
	f.IntVar(&o.JailGID, "jail-gid", envIntOr("FLAME_JAIL_GID", 0), "gid of a jailed VMM; 0 = 64000 (env FLAME_JAIL_GID)")
	f.BoolVar(&remote, "remote", false, "also check flamed and the object store as a node sees them")
	f.BoolVar(&noServices, "no-services", false, "skip the Postgres and object-store rows")
	return c
}

func remoteRows(env *Env, r *preflight.Report) {
	add := func(name, st, ev string) {
		r.Rows = append(r.Rows, preflight.Row{Name: name, Status: st, Evidence: ev})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	u, err := url.Parse(env.URL)
	if err != nil || u.Host == "" {
		add("remote: flamed URL", preflight.Fail, "bad --url")
		return
	}
	if _, err := net.DefaultResolver.LookupHost(ctx, u.Hostname()); err != nil {
		add("remote: DNS", preflight.Fail, err.Error())
	} else {
		add("remote: DNS", preflight.Pass, u.Hostname()+" resolves")
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, env.URL+"/v1/healthz", nil)
	if resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req); err != nil || resp.StatusCode != 200 {
		add("remote: flamed reachable", preflight.Fail, fmt.Sprintf("GET /v1/healthz: %v", err))
		return
	} else {
		resp.Body.Close()
		add("remote: flamed reachable", preflight.Pass, env.URL)
	}
	if ev, err := signedRoundTrip(ctx, env.client(), &http.Client{Timeout: 15 * time.Second}); err != nil {
		add("remote: signed round trip", preflight.Fail, err.Error())
	} else {
		add("remote: signed round trip", preflight.Pass, ev)
	}
}

func runLocalCmd(env *Env) *cobra.Command {
	var imageDir, out, launcher string
	var jail firecracker.Jail
	var inputs []string
	var res agent.Resources
	var timeout time.Duration
	c := &cobra.Command{Use: "run-local --image DIR [--input NAME=PATH]... -- COMMAND [ARGS...]",
		Short: "Boot one microVM on this host and run a command (no control plane, database or bucket)",
		Long: `Builds the input drive, boots Firecracker with the image in DIR (images/out/<arch>),
runs the command, prints the classification, exit code and console log, and leaves the
verified output in --out. Killing this process kills the VM (parent-death signal and
cgroup). Output (--json): {attempt_id, state, reason, exit_code, output_sha256, log_bytes, log_truncated}.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return UsageError{fmt.Errorf("a command is required after --")}
			}
			m, err := readImageDir(imageDir)
			if err != nil {
				return err
			}
			p, _ := preflight.ReadPins("images/pins.env")
			prefix := p["FC_PREFIX"]
			if prefix == "" {
				prefix = "/opt/lab-firecracker"
			}
			root, err := cgroup.Open(filepath.Join(cgroup.DefaultRoot, fmt.Sprintf("run-local-%d", os.Getpid())))
			if err != nil {
				return err
			}
			defer os.Remove(root.Path)
			fc := firecracker.Config{Binary: envOr("FLAME_FIRECRACKER", prefix+"/bin/firecracker"), Cgroups: root, Jail: jail}
			var runner vmm.Runner
			if launcher == "config-file" {
				runner, err = firecracker.New(fc)
			} else {
				runner, err = firecracker.NewSDK(fc)
			}
			if err != nil {
				return err
			}
			var ins []agent.InputFile
			for _, in := range inputs {
				name, path, ok := strings.Cut(in, "=")
				if !ok {
					name, path = filepath.Base(in), in
				}
				ins = append(ins, agent.InputFile{Name: name, Path: path})
			}
			work, err := os.MkdirTemp("", "flamethrower-run-local-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(work)
			plan := agent.AttemptPlan{AttemptID: domain.NewAttemptID(),
				Image:   agent.Image{Kernel: filepath.Join(imageDir, m.Kernel), Rootfs: filepath.Join(imageDir, m.Rootfs), BootArgs: m.BootArgs},
				Command: args, Inputs: ins, Resources: res, RunTimeout: timeout, Dir: filepath.Join(work, "attempt")}
			if !env.JSON {
				plan.Console = env.Out
				jailed := ""
				if jail.Enabled() {
					jailed = ", jailed"
				}
				fmt.Fprintf(env.Err, "flame: attempt %s booting (%s launcher%s)\n", plan.AttemptID, launcher, jailed)
			}
			ctx, cancel := context.WithCancelCause(cmd.Context())
			defer cancel(nil)
			sig := make(chan os.Signal, 1)
			signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
			defer signal.Stop(sig)
			go func() {
				if _, ok := <-sig; ok {
					cancel(&vmm.KillError{Cause: vmm.KilledStop})
				}
			}()
			rep, err := agent.RunAttempt(ctx, runner, plan)
			if err != nil {
				return err
			}
			if out != "" && rep.OutputPath != "" {
				b, err := os.ReadFile(rep.OutputPath)
				if err != nil {
					return err
				}
				if err := os.MkdirAll(out, 0o755); err != nil {
					return err
				}
				if err := guestio.ExtractTar(b, rep.Entries, out, guestio.DefaultLimits()); err != nil {
					return err
				}
			}
			code := "-"
			if rep.ExitCode != nil {
				code = fmt.Sprint(*rep.ExitCode)
			}
			state := string(rep.Class.State)
			if rep.Class.Stopped {
				state = "STOPPED"
			}
			if env.JSON {
				return env.printJSON(map[string]any{"attempt_id": plan.AttemptID.String(), "state": state, "reason": rep.Class.Reason,
					"exit_code": rep.ExitCode, "output_sha256": digestOrEmpty(rep.OutputDigest), "output_len": rep.OutputLen,
					"log_bytes": rep.LogRecorded, "log_truncated": rep.LogTruncated, "log_dropped": rep.LogDropped,
					"elapsed": rep.Ended.Sub(rep.Started).String()})
			}
			fmt.Fprintf(env.Err, "flame: %s %s exit=%s output=%s log=%dB truncated=%v (%s)\n", state, rep.Class.Reason, code,
				rep.OutputDigest, rep.LogRecorded, rep.LogTruncated, rep.Ended.Sub(rep.Started).Round(time.Millisecond))
			return nil
		}}
	f := c.Flags()
	f.StringVar(&imageDir, "image", filepath.Join("images", "out", hostArch()), "image directory")
	f.StringArrayVar(&inputs, "input", nil, "input NAME=PATH (repeatable)")
	f.StringVar(&out, "out", "", "unpack the verified output here")
	f.StringVar(&launcher, "launcher", "sdk", "sdk or config-file")
	f.StringVar(&jail.Binary, "jailer", os.Getenv("FLAME_JAILER"), "run Firecracker under this jailer binary, e.g. /opt/lab-firecracker/bin/jailer; empty = off (env FLAME_JAILER)")
	f.IntVar(&jail.UID, "jail-uid", envIntOr("FLAME_JAIL_UID", 0), "uid of the jailed VMM; 0 = 64000 (env FLAME_JAIL_UID)")
	f.IntVar(&jail.GID, "jail-gid", envIntOr("FLAME_JAIL_GID", 0), "gid of the jailed VMM; 0 = 64000 (env FLAME_JAIL_GID)")
	f.DurationVar(&timeout, "timeout", 60*time.Second, "run timeout")
	f.IntVar(&res.VCPUs, "vcpus", 1, "vCPUs")
	f.IntVar(&res.MemMiB, "mem-mib", 256, "guest memory MiB")
	f.IntVar(&res.ScratchMiB, "scratch-mib", 128, "/work tmpfs MiB")
	f.IntVar(&res.OutputMiB, "output-mib", 64, "output cap MiB")
	f.IntVar(&res.LogMiB, "log-mib", 16, "console log cap MiB")
	return c
}

func digestOrEmpty(d domain.Digest) string {
	if d.IsZero() {
		return ""
	}
	return d.String()
}

// envIntOr reads an integer environment variable; unset or unparsable gives def.
func envIntOr(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return n
	}
	return def
}

// verifyBoot boots the image in dir once, as run-local does (SDK launcher, unjailed, a
// host-wide VM slot), and runs command. It answers "PASS (...)" when the command exited
// 0, "PENDING (no usable /dev/kvm)" when this host cannot boot a VM, and an error
// otherwise.
func verifyBoot(ctx context.Context, env *Env, dir string, command []string) (string, error) {
	if f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0); err != nil {
		return fmt.Sprintf("PENDING (no usable /dev/kvm: %v)", err), nil
	} else {
		f.Close()
	}
	m, err := readImageDir(dir)
	if err != nil {
		return "", err
	}
	p, _ := preflight.ReadPins("images/pins.env")
	prefix := p["FC_PREFIX"]
	if prefix == "" {
		prefix = "/opt/lab-firecracker"
	}
	root, err := cgroup.Open(filepath.Join(cgroup.DefaultRoot, fmt.Sprintf("image-verify-%d", os.Getpid())))
	if err != nil {
		return "", err
	}
	defer os.Remove(root.Path)
	runner, err := firecracker.NewSDK(firecracker.Config{Binary: envOr("FLAME_FIRECRACKER", prefix+"/bin/firecracker"), Cgroups: root})
	if err != nil {
		return "", err
	}
	work, err := os.MkdirTemp("", "flamethrower-image-verify-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	plan := agent.AttemptPlan{AttemptID: domain.NewAttemptID(),
		Image:   agent.Image{Kernel: filepath.Join(dir, m.Kernel), Rootfs: filepath.Join(dir, m.Rootfs), BootArgs: m.BootArgs},
		Command: command, RunTimeout: 60 * time.Second, Dir: filepath.Join(work, "attempt"),
		// run-local's defaults.
		Resources: agent.Resources{VCPUs: 1, MemMiB: 256, ScratchMiB: 128, OutputMiB: 64, LogMiB: 16}}
	rep, err := agent.RunAttempt(ctx, runner, plan)
	if err != nil {
		return "", err
	}
	if rep.Class.State == domain.AttemptSucceeded {
		return fmt.Sprintf("PASS (booted, %q exited 0 in %s)", strings.Join(command, " "), rep.Ended.Sub(rep.Started).Round(time.Millisecond)), nil
	}
	code := "-"
	if rep.ExitCode != nil {
		code = fmt.Sprint(*rep.ExitCode)
	}
	return "", fmt.Errorf("the image booted but %q ended %s %s exit=%s (choose a command the image has with --verify-cmd)",
		strings.Join(command, " "), rep.Class.State, rep.Class.Reason, code)
}
