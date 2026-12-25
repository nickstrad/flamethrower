package imagebuild

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// The guest contract (docs/knowledge/guest-contract.md, init_contract 1) as the build
// checks it.
const (
	InitPath     = "/sbin/flame-init"
	InitContract = 1
	// DefaultBootArgs are images/build-images.sh's; flame-init's own arguments are
	// added per attempt by the agent.
	DefaultBootArgs = "console=ttyS0 reboot=k panic=1 pci=off quiet loglevel=1 sysctl.vm.panic_on_oom=1"
)

// MountDirs are the directories flame-init mounts over (proc, sysfs, devtmpfs, the work
// tmpfs). They must be directories in the image; the build creates them when absent.
var MountDirs = []string{"proc", "sys", "dev", "work"}

// ImageJSON is the image directory's image.json, the file `flame image push` and
// `flame run-local --image` read.
type ImageJSON struct {
	Arch         string `json:"arch"`
	Kernel       string `json:"kernel"`
	KernelSHA256 string `json:"kernel_sha256"`
	Rootfs       string `json:"rootfs"`
	RootfsSHA256 string `json:"rootfs_sha256"`
	BootArgs     string `json:"boot_args"`
	InitContract int    `json:"init_contract"`
}

// Options is one build.
type Options struct {
	Source      string // directory, tar, docker save archive or OCI layout
	Kind        string // KindAuto or one of the kinds
	Init        string // the flame-init binary to inject (static, x86_64)
	Kernel      string // the guest kernel (vmlinux) to put beside the rootfs
	BootArgs    string // "" = DefaultBootArgs
	Size        int64  // bytes; 0 = sized to fit with HeadroomPct
	HeadroomPct int    // < 0 = DefaultHeadroomPct
	Out         string // output directory: must not exist or be empty
	Scratch     string // parent of the staging directory; "" = os.TempDir()
	DropSpecial bool
	Limits      Limits
	Tools       Tools
	Log         io.Writer // progress and dropped-entry notes; nil = discard
}

// Result describes a finished build.
type Result struct {
	Dir     string
	Image   ImageJSON
	Kind    string
	Size    int64
	Inodes  int
	Entries int
	Bytes   int64
	Layers  int
	Fixups  int
	Notes   []string
}

// CheckStaticELF reports whether p is a static x86_64 ELF executable: no interpreter
// and no needed libraries, so it runs in any root filesystem.
func CheckStaticELF(p string) error {
	f, err := elf.Open(p)
	if err != nil {
		return fmt.Errorf("%w: %s is not an ELF executable: %v", ErrContract, p, err)
	}
	defer f.Close()
	if f.Class != elf.ELFCLASS64 || f.Machine != elf.EM_X86_64 {
		return fmt.Errorf("%w: %s is %v %v, want a 64-bit x86_64 executable", ErrContract, p, f.Class, f.Machine)
	}
	if f.Type != elf.ET_EXEC && f.Type != elf.ET_DYN {
		return fmt.Errorf("%w: %s is %v, not an executable", ErrContract, p, f.Type)
	}
	for _, prog := range f.Progs {
		if prog.Type == elf.PT_INTERP {
			return fmt.Errorf("%w: %s is dynamically linked (has an interpreter); flame-init must be static", ErrContract, p)
		}
	}
	if libs, _ := f.ImportedLibraries(); len(libs) > 0 {
		return fmt.Errorf("%w: %s needs shared libraries %v; flame-init must be static", ErrContract, p, libs)
	}
	return nil
}

func fileSHA256(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// VerifyImage checks a built rootfs against the guest contract as far as can be done
// without booting it: InitPath resolves to a regular, executable, static x86_64 ELF
// (identical to wantInit when given) and every MountDirs entry is a directory.
func VerifyImage(ctx context.Context, t Tools, image, wantInitSHA256 string) error {
	t, err := t.Resolve()
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "flamethrower-verify-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	dumped := filepath.Join(tmp, "flame-init")
	st, err := StatImage(ctx, t, image, InitPath)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %s is missing from the image", ErrContract, InitPath)
	}
	if err != nil {
		return err
	}
	if st.Type == "symlink" {
		// The kernel follows it; dump follows it too.
	} else if st.Type != "regular" {
		return fmt.Errorf("%w: %s is a %s, not a regular file", ErrContract, InitPath, st.Type)
	} else if st.Mode&0o111 == 0 {
		return fmt.Errorf("%w: %s is not executable (mode %04o)", ErrContract, InitPath, st.Mode)
	}
	if err := DumpImage(ctx, t, image, InitPath, dumped); err != nil {
		return fmt.Errorf("%w: %s cannot be read back: %v", ErrContract, InitPath, err)
	}
	if err := CheckStaticELF(dumped); err != nil {
		return err
	}
	if wantInitSHA256 != "" {
		got, _, err := fileSHA256(dumped)
		if err != nil {
			return err
		}
		if got != wantInitSHA256 {
			return fmt.Errorf("%w: %s in the image hashes to %s, not the injected %s", ErrContract, InitPath, got, wantInitSHA256)
		}
	}
	for _, d := range MountDirs {
		st, err := StatImage(ctx, t, image, "/"+d)
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: /%s is missing (flame-init mounts over it)", ErrContract, d)
		}
		if err != nil {
			return err
		}
		if st.Type != "directory" {
			return fmt.Errorf("%w: /%s is a %s, not a directory (flame-init mounts over it)", ErrContract, d, st.Type)
		}
	}
	return nil
}

// Build stages the source, injects flame-init, packs and checks the image and writes the
// image directory. On any error nothing is left in Out (it is created only after the
// input has been staged and accepted) and the staging directory is removed.
func Build(ctx context.Context, o Options) (res Result, err error) {
	logw := o.Log
	if logw == nil {
		logw = io.Discard
	}
	if o.Kind == "" {
		o.Kind = KindAuto
	}
	if o.BootArgs == "" {
		o.BootArgs = DefaultBootArgs
	}
	if o.HeadroomPct < 0 {
		o.HeadroomPct = DefaultHeadroomPct
	}
	if o.Limits == (Limits{}) {
		o.Limits = DefaultLimits()
	}
	tools, err := o.Tools.Resolve()
	if err != nil {
		return res, err
	}
	if err := CheckStaticELF(o.Init); err != nil {
		return res, fmt.Errorf("--init: %w", err)
	}
	if _, err := elf.Open(o.Kernel); err != nil {
		return res, fmt.Errorf("--kernel %s: not an ELF vmlinux: %v", o.Kernel, err)
	}
	if ents, err := os.ReadDir(o.Out); err == nil && len(ents) > 0 {
		return res, fmt.Errorf("output directory %s is not empty", o.Out)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, err
	}
	work, err := os.MkdirTemp(o.Scratch, "flamethrower-image-build-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(work)
	tree := filepath.Join(work, "tree")
	if err := os.Mkdir(tree, 0o755); err != nil {
		return res, err
	}
	st, err := NewStager(tree, o.Limits, o.DropSpecial)
	if err != nil {
		return res, err
	}
	defer st.Close()
	kind, err := Stage(st, o.Source, o.Kind, work)
	if err != nil {
		return res, fmt.Errorf("%s: %w", o.Source, err)
	}
	res.Kind, res.Entries, res.Bytes, res.Layers, res.Notes = kind, st.Entries(), st.Bytes(), st.Layers(), st.Notes()
	for _, n := range res.Notes {
		fmt.Fprintf(logw, "image build: %s\n", n)
	}
	initSum, initSize, err := fileSHA256(o.Init)
	if err != nil {
		return res, err
	}
	initF, err := os.Open(o.Init)
	if err != nil {
		return res, err
	}
	err = st.Inject(InitPath[1:], initF, initSize, 0o755)
	initF.Close()
	if err != nil {
		return res, fmt.Errorf("inject %s: %w", InitPath, err)
	}
	for _, d := range MountDirs {
		if err := st.EnsureDir(d, 0o755); err != nil {
			return res, err
		}
	}
	meta := st.Meta()
	if _, ok := meta[""]; !ok {
		meta[""] = Meta{Mode: 0o755}
	}
	u, err := Measure(tree)
	if err != nil {
		return res, err
	}
	size, inodes := SizeFor(u, o.HeadroomPct)
	if o.Size > 0 {
		size = o.Size
	}
	res.Size, res.Inodes = size, inodes
	part := filepath.Join(work, "rootfs.ext4")
	fmt.Fprintf(logw, "image build: %s input, %d entries, %d bytes of files; image %d MiB, %d inodes\n",
		kind, res.Entries, res.Bytes, size>>20, inodes)
	if err := Mkfs(ctx, tools, tree, part, size, inodes); err != nil {
		return res, err
	}
	if res.Fixups, err = FixOwnership(ctx, tools, tree, part, meta); err != nil {
		return res, err
	}
	if err := VerifyImage(ctx, tools, part, initSum); err != nil {
		return res, err
	}
	fmt.Fprintf(logw, "image build: guest contract checked without booting: %s static x86_64, identical to --init; /%s, /%s, /%s, /%s are directories\n",
		InitPath, MountDirs[0], MountDirs[1], MountDirs[2], MountDirs[3])

	// Only now is anything written to Out.
	_, statErr := os.Stat(o.Out)
	if err := os.MkdirAll(o.Out, 0o755); err != nil {
		return res, err
	}
	created := []string{}
	defer func() {
		if err != nil {
			for _, p := range created {
				os.Remove(p)
			}
			if statErr != nil {
				os.Remove(o.Out)
			}
		}
	}()
	rootfs := filepath.Join(o.Out, "rootfs.ext4")
	if err = os.Rename(part, rootfs); err != nil {
		// Different filesystems: copy instead.
		if err = copyFile(part, rootfs, 0o644); err != nil {
			return res, err
		}
	}
	created = append(created, rootfs)
	kernel := filepath.Join(o.Out, "vmlinux")
	if err = copyFile(o.Kernel, kernel, 0o644); err != nil {
		return res, err
	}
	created = append(created, kernel)
	ks, _, err := fileSHA256(kernel)
	if err != nil {
		return res, err
	}
	rs, _, err := fileSHA256(rootfs)
	if err != nil {
		return res, err
	}
	res.Image = ImageJSON{Arch: "x86_64", Kernel: "vmlinux", KernelSHA256: ks, Rootfs: "rootfs.ext4", RootfsSHA256: rs,
		BootArgs: o.BootArgs, InitContract: InitContract}
	b, err := json.Marshal(res.Image)
	if err != nil {
		return res, err
	}
	ij := filepath.Join(o.Out, "image.json")
	if err = os.WriteFile(ij, append(b, '\n'), 0o644); err != nil {
		return res, err
	}
	created = append(created, ij)
	res.Dir = o.Out
	return res, nil
}
