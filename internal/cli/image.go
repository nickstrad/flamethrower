package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/nickstrad/flamethrower/internal/httpapi"
	"github.com/nickstrad/flamethrower/internal/imagebuild"
	"github.com/nickstrad/flamethrower/internal/preflight"
)

// imageJSON is an image directory's image.json, as images/build-images.sh and
// `flame image build` write it.
type imageJSON struct {
	Arch         string `json:"arch"`
	Kernel       string `json:"kernel"`
	Rootfs       string `json:"rootfs"`
	BootArgs     string `json:"boot_args"`
	InitContract int    `json:"init_contract"`
}

func readImageDir(dir string) (imageJSON, error) {
	var m imageJSON
	b, err := os.ReadFile(filepath.Join(dir, "image.json"))
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

// pushImage uploads each image directory's kernel and rootfs and publishes the tag.
func pushImage(ctx context.Context, env *Env, name, tag, expect string, dirs []string) (httpapi.PutTagResponse, error) {
	cl := env.client()
	req := httpapi.PutTagRequest{Expect: expect, InitContract: 1, Archs: map[string]httpapi.ArchImageDTO{}}
	for _, dir := range dirs {
		m, err := readImageDir(dir)
		if err != nil {
			return httpapi.PutTagResponse{}, err
		}
		goarch := map[string]string{"x86_64": "amd64"}[m.Arch]
		if goarch == "" {
			return httpapi.PutTagResponse{}, fmt.Errorf("%s: unknown arch %q", dir, m.Arch)
		}
		kd, _, err := uploadBlob(ctx, cl, filepath.Join(dir, m.Kernel))
		if err != nil {
			return httpapi.PutTagResponse{}, err
		}
		rd, _, err := uploadBlob(ctx, cl, filepath.Join(dir, m.Rootfs))
		if err != nil {
			return httpapi.PutTagResponse{}, err
		}
		req.Archs[goarch] = httpapi.ArchImageDTO{Kernel: kd.String(), Rootfs: rd.String(), BootArgs: m.BootArgs}
	}
	return cl.PutTag(ctx, name, tag, req)
}

func imageCmd(env *Env) *cobra.Command {
	c := &cobra.Command{Use: "image", Short: "Build, push, list and show images"}
	var expect string
	push := &cobra.Command{Use: "push NAME:TAG DIR...", Short: "Upload kernels and rootfs images (one DIR per architecture) and publish the tag",
		Long: `Each DIR is an image directory (image.json, kernel, rootfs): images/out/<arch> or the
output of 'flame image build'. The blobs are uploaded through signed URLs, then the tag is
published create-if-absent, or moved with --expect <current manifest digest>.
Output (--json): {digest, manifest}.`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, tag, ok := cut(args[0])
			if !ok {
				return UsageError{fmt.Errorf("want NAME:TAG")}
			}
			out, err := pushImage(cmd.Context(), env, name, tag, expect, args[1:])
			if err != nil {
				return err
			}
			if env.JSON {
				return env.printJSON(out)
			}
			fmt.Fprintf(env.Out, "%s:%s %s\n", name, tag, out.Digest)
			return nil
		}}
	push.Flags().StringVar(&expect, "expect", "", "move the tag only if its manifest digest is this")
	c.AddCommand(push, imageBuildCmd(env), imageLsCmd(env), &cobra.Command{Use: "get NAME:TAG", Short: "Show a tag's manifest", Args: cobra.ExactArgs(1),
		Long: "Output (always JSON): {digest, manifest}.",
		RunE: func(cmd *cobra.Command, args []string) error {
			name, tag, ok := cut(args[0])
			if !ok {
				return UsageError{fmt.Errorf("want NAME:TAG")}
			}
			out, err := env.client().GetTag(cmd.Context(), name, tag)
			if err != nil {
				return err
			}
			return env.printJSON(out)
		}})
	return c
}

func imageLsCmd(env *Env) *cobra.Command {
	var limit int
	var after string
	c := &cobra.Command{Use: "ls [NAME]", Short: "List image tags with their manifest digest, architectures and when each was written",
		Long: `Lists the bucket's image tags in name, then tag order (GET /v1/images), one page of
--limit (at most 500); a further page starts --after the last NAME:TAG shown, which the
table prints on stderr when there is one.
Output (--json): {images: [{name, tag, digest, archs, written}], next}.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			out, err := env.client().Images(cmd.Context(), name, after, limit)
			if err != nil {
				return err
			}
			if env.JSON {
				return env.printJSON(out)
			}
			tw := tabwriter.NewWriter(env.Out, 2, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tTAG\tDIGEST\tARCHS\tWRITTEN")
			for _, t := range out.Images {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", t.Name, t.Tag, t.Digest, strings.Join(t.Archs, ","), ago(t.Written))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			if out.Next != "" {
				fmt.Fprintf(env.Err, "flame: more tags: --after %s\n", out.Next)
			}
			return nil
		}}
	c.Flags().IntVar(&limit, "limit", 100, "page size (at most 500)")
	c.Flags().StringVar(&after, "after", "", "list tags after this NAME:TAG")
	return c
}

// parseSize reads 123, 64K, 512M or 2G (powers of 1024).
func parseSize(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	mult := int64(1)
	switch strings.ToUpper(s[len(s)-1:]) {
	case "K":
		mult = 1 << 10
	case "M":
		mult = 1 << 20
	case "G":
		mult = 1 << 30
	}
	if mult != 1 {
		s = s[:len(s)-1]
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("size %q: want a positive number with an optional K, M or G", s)
	}
	return n * mult, nil
}

func sha256File(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// defaultKernel is the pinned guest kernel: under FC_PREFIX, else in the image cache
// images/build-images.sh fills, checked against the pin either way.
// The pins file is --pins, else images/pins.env of the checkout the flame binary was
// built into (bin/flame), so the command works from any directory.
func defaultKernel(pinsPath string, given bool) (string, error) {
	p, err := preflight.ReadPins(pinsPath)
	if err != nil && !given {
		if exe, xerr := os.Executable(); xerr == nil {
			alt := filepath.Join(filepath.Dir(exe), "..", "images", "pins.env")
			if q, qerr := preflight.ReadPins(alt); qerr == nil {
				p, err = q, nil
			}
		}
	}
	if err != nil {
		return "", fmt.Errorf("no --kernel given and the pins file %s cannot be read: %v", pinsPath, err)
	}
	want := p["KERNEL_SHA256_X86_64"]
	cache := os.Getenv("FLAME_IMAGE_CACHE")
	if cache == "" {
		cache = "/var/tmp/flamethrower-image-cache"
	}
	cands := []string{filepath.Join(p["FC_PREFIX"], "images", "x86_64", p["KERNEL_NAME"]),
		filepath.Join(cache, p["KERNEL_NAME"]+"-x86_64")}
	for _, c := range cands {
		if got, err := sha256File(c); err == nil {
			if got != want {
				return "", fmt.Errorf("pinned kernel %s hashes to %s, not the pin %s", c, got, want)
			}
			return c, nil
		}
	}
	return "", fmt.Errorf("pinned kernel %s not found at %s; pass --kernel or run images/build-images.sh",
		p["KERNEL_NAME"], strings.Join(cands, " or "))
}

// defaultInit is flame-init beside the running flame binary (make build puts both in bin/).
func defaultInit() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	p := filepath.Join(filepath.Dir(exe), "flame-init")
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("no --init given and %s does not exist; build it (make build) or pass --init", p)
	}
	return p, nil
}

func imageBuildCmd(env *Env) *cobra.Command {
	var o imagebuild.Options
	var size, pins, pushRef, expect string
	var verify bool
	var verifyCmd []string
	c := &cobra.Command{Use: "build SOURCE (--out DIR | --push NAME:TAG)",
		Short: "Build a guest image from a root filesystem directory, a tar, a docker save archive or an OCI layout",
		Long: `Turns a root filesystem into an image directory (image.json, vmlinux, rootfs.ext4) that
'flame run-local --image' and 'flame image push' accept, with flame-init injected at
/sbin/flame-init (docs/knowledge/guest-contract.md).

SOURCE is a directory, a tar of a root filesystem (as 'docker export' writes it; gzip is
undone), a 'docker save' archive, or an OCI image layout (a directory or a tar of one);
--format names it when the guess is wrong. Layers are applied in order with whiteouts
honoured. Nothing is pulled: get an image in with
  docker pull alpine:3.21 && docker save alpine:3.21 -o alpine.tar
or 'docker create' then 'docker export'. Only linux/amd64 images are read.

Nothing from SOURCE is executed and no step needs root: the tree is unpacked into a
scratch directory under the rules for untrusted archives (no path out of the tree, no
write through a link, links confined to the tree, hard links only to files already in
it), then packed with 'mkfs.ext4 -d' (no loop mount) and the archive's owners and modes
are written into the image with debugfs. Device nodes and FIFOs are refused, because an
unprivileged build cannot make them and the guest's /dev is devtmpfs; --drop-special
drops them instead, naming each. The image is sized to fit: the tree's blocks plus
--headroom percent plus 8 MiB, with inodes to match; --size overrides.

Before anything is written the result is checked against the guest contract without
booting: /sbin/flame-init is a static x86_64 executable identical to --init, and /proc,
/sys, /dev and /work are directories (created when absent). --verify also boots it once
on this host, as run-local does, running --verify-cmd (default: true); it reports
PENDING when the host has no usable /dev/kvm.

--push NAME:TAG uploads and publishes the result (as 'flame image push', with --expect)
and removes it unless --out was given.
Output (--json): {dir, kind, entries, bytes, layers, size, inodes, rootfs_sha256,
kernel_sha256, notes, verify, digest}.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.Source = args[0]
			var name, tag string
			if pushRef != "" {
				var ok bool
				if name, tag, ok = cut(pushRef); !ok {
					return UsageError{fmt.Errorf("--push wants NAME:TAG")}
				}
			}
			if o.Out == "" && pushRef == "" {
				return UsageError{fmt.Errorf("give --out DIR, --push NAME:TAG, or both")}
			}
			switch o.Kind {
			case imagebuild.KindAuto, imagebuild.KindDir, imagebuild.KindTar, imagebuild.KindDockerSave, imagebuild.KindOCI:
			default:
				return UsageError{fmt.Errorf("--format %q: want auto, dir, tar, docker-save or oci", o.Kind)}
			}
			var err error
			if o.Size, err = parseSize(size); err != nil {
				return UsageError{err}
			}
			if o.Kernel == "" {
				if o.Kernel, err = defaultKernel(pins, cmd.Flags().Changed("pins")); err != nil {
					return err
				}
			}
			if o.Init == "" {
				if o.Init, err = defaultInit(); err != nil {
					return err
				}
			}
			removeOut := false
			if o.Out == "" {
				if o.Out, err = os.MkdirTemp(o.Scratch, "flamethrower-image-"); err != nil {
					return err
				}
				removeOut = true
			}
			defer func() {
				if removeOut {
					os.RemoveAll(o.Out)
				}
			}()
			if !env.JSON {
				o.Log = env.Err
			}
			res, err := imagebuild.Build(cmd.Context(), o)
			if err != nil {
				return err
			}
			out := map[string]any{"dir": res.Dir, "kind": res.Kind, "entries": res.Entries, "bytes": res.Bytes,
				"layers": res.Layers, "size": res.Size, "inodes": res.Inodes, "rootfs_sha256": res.Image.RootfsSHA256,
				"kernel_sha256": res.Image.KernelSHA256, "notes": append([]string{}, res.Notes...)}
			if removeOut {
				out["dir"] = ""
			}
			if !env.JSON {
				where := res.Dir
				if removeOut {
					where = "image" // a scratch directory, removed after the push
				}
				fmt.Fprintf(env.Err, "flame: built %s (rootfs sha256:%s, %d MiB)\n", where, res.Image.RootfsSHA256, res.Size>>20)
			}
			if verify {
				v, err := verifyBoot(cmd.Context(), env, res.Dir, verifyCmd)
				if err != nil {
					return fmt.Errorf("verify: %w", err)
				}
				out["verify"] = v
				if !env.JSON {
					fmt.Fprintf(env.Err, "flame: verify %s\n", v)
				}
			}
			if pushRef != "" {
				p, err := pushImage(cmd.Context(), env, name, tag, expect, []string{res.Dir})
				if err != nil {
					return err
				}
				out["digest"] = p.Digest
				if !env.JSON {
					fmt.Fprintf(env.Out, "%s:%s %s\n", name, tag, p.Digest)
				}
			} else if !env.JSON {
				fmt.Fprintln(env.Out, res.Dir)
			}
			if env.JSON {
				return env.printJSON(out)
			}
			return nil
		}}
	f := c.Flags()
	f.StringVar(&o.Out, "out", "", "write the image directory here (must not exist or be empty)")
	f.StringVar(&pushRef, "push", "", "push the result as NAME:TAG")
	f.StringVar(&expect, "expect", "", "with --push: move the tag only if its manifest digest is this")
	f.StringVar(&o.Kind, "format", imagebuild.KindAuto, "SOURCE format: auto, dir, tar, docker-save or oci")
	f.StringVar(&size, "size", "", "image size (e.g. 512M); default: sized to fit")
	f.IntVar(&o.HeadroomPct, "headroom", imagebuild.DefaultHeadroomPct, "free space in percent of the tree's data blocks, plus 8 MiB")
	f.StringVar(&o.Kernel, "kernel", "", "guest kernel (vmlinux); default: the pinned kernel named in --pins")
	f.StringVar(&pins, "pins", "images/pins.env", "pins file naming the default kernel and its digest (default: also tried beside the flame binary, ../images/pins.env)")
	f.StringVar(&o.Init, "init", "", "flame-init binary to inject; default: flame-init beside this flame binary")
	f.StringVar(&o.BootArgs, "boot-args", imagebuild.DefaultBootArgs, "kernel command line (flame-init's own arguments are added per attempt)")
	f.BoolVar(&o.DropSpecial, "drop-special", false, "drop device nodes and FIFOs, naming each, instead of refusing the input")
	f.StringVar(&o.Scratch, "scratch", "", "directory for the staging tree (default: $TMPDIR); needs room for the unpacked tree and the image")
	f.BoolVar(&verify, "verify", false, "boot the image once on this host (needs /dev/kvm and a VM slot)")
	f.StringArrayVar(&verifyCmd, "verify-cmd", []string{"true"}, "command --verify runs in the guest (repeat for each argument)")
	return c
}

func cut(s string) (string, string, bool) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ':' {
			return s[:i], s[i+1:], i > 0 && i < len(s)-1
		}
	}
	return "", "", false
}
