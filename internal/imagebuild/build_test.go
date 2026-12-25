// Story: `flame image build` produces an ext4 image mkfs accepts and the guest contract
// holds in, from every input kind, and writes nothing when it refuses one.
//
// What these tests prove: the sizing estimate alone (no headroom, no fixed slack, no
// rounding to a MiB) fits
// every generated tree in an image `mkfs.ext4 -d` accepts and e2fsck passes; owners and
// mode bits the archive asks for (setuid, uid 1234, a name with a space and a quote)
// are in the image whoever runs the build; a docker save archive and an OCI layout (an
// index pointing at a manifest, a gzipped layer, a whiteout) build to the expected
// tree; a hostile archive, a /work that is not a directory and a dynamically linked init
// each fail with nothing in the output directory and the scratch directory left empty.
// How they probe: real mkfs.ext4, debugfs and e2fsck from e2fsprogs on generated trees
// and archives in t.TempDir(); the image is read back with debugfs (StatImage,
// DumpImage), never mounted. The kernel and init are tiny hand-made ELF files.
// What they do not prove: that the image boots (scripts/demo-image.sh boots one per input
// kind on a real VM), or reproducibility of the image bytes (mkfs stamps a UUID and times).
package imagebuild

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func needE2fs(t testing.TB) Tools {
	tl, err := Tools{}.Resolve()
	if err != nil {
		t.Skipf("e2fsprogs not installed: %v", err)
	}
	return tl
}

// tinyELF writes a minimal ELF64 x86_64 executable header with one PT_LOAD (and a
// PT_INTERP when dynamic). It never runs; the build only inspects it.
func tinyELF(t testing.TB, p string, dynamic bool) {
	var b bytes.Buffer
	phnum := uint16(1)
	if dynamic {
		phnum = 2
	}
	b.Write([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	le := binary.LittleEndian
	w := func(v any) { _ = binary.Write(&b, le, v) }
	w(uint16(2))       // ET_EXEC
	w(uint16(62))      // EM_X86_64
	w(uint32(1))       // version
	w(uint64(0x40100)) // entry
	w(uint64(64))      // phoff
	w(uint64(0))       // shoff
	w(uint32(0))       // flags
	w(uint16(64))      // ehsize
	w(uint16(56))      // phentsize
	w(phnum)
	w(uint16(64)) // shentsize
	w(uint16(0))  // shnum
	w(uint16(0))  // shstrndx
	interpOff := uint64(64 + 56*uint64(phnum))
	if dynamic {
		w(uint32(3)) // PT_INTERP
		w(uint32(4))
		w(interpOff)
		w(uint64(0))
		w(uint64(0))
		w(uint64(28))
		w(uint64(28))
		w(uint64(1))
	}
	w(uint32(1)) // PT_LOAD
	w(uint32(5))
	w(uint64(0))
	w(uint64(0x40000))
	w(uint64(0x40000))
	w(uint64(200))
	w(uint64(200))
	w(uint64(0x1000))
	if dynamic {
		b.WriteString("/lib64/ld-linux-x86-64.so.2\x00")
	}
	for b.Len() < 200 {
		b.WriteByte(0)
	}
	if err := os.WriteFile(p, b.Bytes(), 0o755); err != nil {
		t.Fatal(err)
	}
}

type fixture struct {
	dir, init, kernel, scratch string
	tools                      Tools
}

func newFixture(t testing.TB) fixture {
	tl := needE2fs(t)
	d := t.TempDir()
	f := fixture{dir: d, init: filepath.Join(d, "flame-init"), kernel: filepath.Join(d, "vmlinux"),
		scratch: filepath.Join(d, "scratch"), tools: tl}
	tinyELF(t, f.init, false)
	tinyELF(t, f.kernel, false)
	if err := os.Mkdir(f.scratch, 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f fixture) build(t testing.TB, src, kind string) (Result, string, error) {
	out := filepath.Join(f.dir, "out-"+strings.ReplaceAll(t.Name(), "/", "_"))
	os.RemoveAll(out)
	res, err := Build(context.Background(), Options{Source: src, Kind: kind, Init: f.init, Kernel: f.kernel,
		Out: out, Scratch: f.scratch, HeadroomPct: -1, Tools: f.tools})
	return res, out, err
}

func (f fixture) scratchEmpty(t testing.TB) {
	ents, err := os.ReadDir(f.scratch)
	if err != nil || len(ents) != 0 {
		t.Fatalf("scratch directory not empty after the build: %v %v", ents, err)
	}
}

func e2fsck(t testing.TB, image string) {
	out, err := exec.Command("e2fsck", "-fn", image).CombinedOutput()
	if err != nil {
		t.Fatalf("e2fsck -fn %s: %v\n%s", image, err, out)
	}
}

func statIn(t testing.TB, f fixture, image, p string) Stat {
	st, err := StatImage(context.Background(), f.tools, image, p)
	if err != nil {
		t.Fatalf("stat %s: %v", p, err)
	}
	return st
}

// Pins: sizing never produces an image mkfs rejects.
func TestSizingEstimateFitsWithoutSlack(t *testing.T) {
	f := newFixture(t)
	rapid.Check(t, func(rt *rapid.T) {
		root := t.TempDir()
		nDirs := rapid.IntRange(0, 40).Draw(rt, "dirs")
		dirs := []string{root}
		for i := 0; i < nDirs; i++ {
			parent := rapid.SampledFrom(dirs).Draw(rt, "parent")
			d := filepath.Join(parent, fmt.Sprintf("d%d", i))
			if err := os.Mkdir(d, 0o755); err != nil {
				rt.Fatal(err)
			}
			dirs = append(dirs, d)
		}
		// A wide directory with long names stresses directory blocks.
		wide := rapid.IntRange(0, 600).Draw(rt, "wide")
		nameLen := rapid.IntRange(1, 255).Draw(rt, "nameLen")
		var files []string
		for i := 0; i < wide; i++ {
			n := fmt.Sprintf("%d-", i)
			n += strings.Repeat("w", max(0, nameLen-len(n)))
			p := filepath.Join(root, n)
			if err := os.WriteFile(p, nil, 0o644); err != nil {
				rt.Fatal(err)
			}
		}
		nFiles := rapid.IntRange(0, 60).Draw(rt, "files")
		sizes := rapid.SampledFrom([]int{0, 1, 59, 60, 4095, 4096, 4097, 65536, 300000, 1 << 21})
		for i := 0; i < nFiles; i++ {
			p := filepath.Join(rapid.SampledFrom(dirs).Draw(rt, "in"), fmt.Sprintf("f%d", i))
			if err := os.WriteFile(p, bytes.Repeat([]byte{'x'}, sizes.Draw(rt, "size")), 0o644); err != nil {
				rt.Fatal(err)
			}
			files = append(files, p)
		}
		nLinks := rapid.IntRange(0, 30).Draw(rt, "links")
		for i := 0; i < nLinks; i++ {
			p := filepath.Join(rapid.SampledFrom(dirs).Draw(rt, "in"), fmt.Sprintf("l%d", i))
			if len(files) > 0 && rapid.Bool().Draw(rt, "hard") {
				if err := os.Link(rapid.SampledFrom(files).Draw(rt, "to"), p); err != nil {
					rt.Fatal(err)
				}
				continue
			}
			if err := os.Symlink("/"+strings.Repeat("t", rapid.IntRange(1, 300).Draw(rt, "tlen")), p); err != nil {
				rt.Fatal(err)
			}
		}
		u, err := Measure(root)
		if err != nil {
			rt.Fatal(err)
		}
		blocks, inodes := sizeBlocks(u, 0, 0)
		size := blocks * BlockSize
		img := filepath.Join(f.dir, "size.ext4")
		defer os.Remove(img)
		if err := Mkfs(context.Background(), f.tools, root, img, size, inodes); err != nil {
			rt.Fatalf("usage %+v -> %d bytes, %d inodes: %v", u, size, inodes, err)
		}
		e2fsck(t, img)
		os.RemoveAll(root)
	})
}

// Pins: the owners and modes an archive asks for are in the image, whoever builds it.
func TestOwnersAndModesReachTheImage(t *testing.T) {
	f := newFixture(t)
	ents := []tarEntry{
		{h: tar.Header{Typeflag: tar.TypeDir, Name: "usr/", Mode: 0o755}},
		{h: tar.Header{Typeflag: tar.TypeDir, Name: "usr/bin/", Mode: 0o755}},
		{h: tar.Header{Typeflag: tar.TypeReg, Name: "usr/bin/su", Mode: 0o4755}, body: "su"},
		{h: tar.Header{Typeflag: tar.TypeDir, Name: "home/u/", Mode: 0o700, Uid: 1234, Gid: 1234}},
		{h: tar.Header{Typeflag: tar.TypeReg, Name: `home/u/a "quoted" name`, Mode: 0o600, Uid: 1234, Gid: 99}, body: "q"},
		{h: tar.Header{Typeflag: tar.TypeSymlink, Name: "sbin", Linkname: "usr/bin"}},
		{h: tar.Header{Typeflag: tar.TypeDir, Name: "tmp/", Mode: 0o1777}},
	}
	src := filepath.Join(f.dir, "rootfs.tar")
	if err := os.WriteFile(src, writeTar(t, ents), 0o644); err != nil {
		t.Fatal(err)
	}
	res, out, err := f.build(t, src, KindAuto)
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != KindTar {
		t.Fatalf("kind %s", res.Kind)
	}
	img := filepath.Join(out, "rootfs.ext4")
	e2fsck(t, img)
	for p, want := range map[string]Stat{
		"/usr/bin/su":             {Type: "regular", Mode: 0o4755, UID: 0, GID: 0},
		"/home/u":                 {Type: "directory", Mode: 0o700, UID: 1234, GID: 1234},
		`/home/u/a "quoted" name`: {Type: "regular", Mode: 0o600, UID: 1234, GID: 99},
		"/tmp":                    {Type: "directory", Mode: 0o1777},
		"/usr/bin/flame-init":     {Type: "regular", Mode: 0o755},
		"/work":                   {Type: "directory", Mode: 0o755},
		"/":                       {Type: "directory", Mode: 0o755},
	} {
		got := statIn(t, f, img, p)
		got.Size = 0
		if got != want {
			t.Errorf("%s: got %+v, want %+v", p, got, want)
		}
	}
	// flame-init went through the sbin -> usr/bin link, as the kernel will find it.
	var m ImageJSON
	b, _ := os.ReadFile(filepath.Join(out, "image.json"))
	if err := json.Unmarshal(b, &m); err != nil || m.InitContract != 1 || m.Rootfs != "rootfs.ext4" || m.Kernel != "vmlinux" || m.BootArgs != DefaultBootArgs {
		t.Fatalf("image.json %s: %v", b, err)
	}
	sum := sha256.Sum256(mustRead(t, img))
	if m.RootfsSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("rootfs_sha256 does not match the file")
	}
	f.scratchEmpty(t)
}

func mustRead(t testing.TB, p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBuildFromDirectory(t *testing.T) {
	f := newFixture(t)
	src := filepath.Join(f.dir, "src")
	for _, d := range []string{"bin", "etc", "proc"} {
		if err := os.MkdirAll(filepath.Join(src, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "bin", "busybox"), []byte("bb"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("busybox", filepath.Join(src, "bin", "sh")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(src, "bin", "busybox"), filepath.Join(src, "bin", "ls")); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		if err := os.WriteFile(filepath.Join(src, "etc", "owned"), []byte("o"), 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(filepath.Join(src, "etc", "owned"), 4321, 42); err != nil {
			t.Fatal(err)
		}
	}
	res, out, err := f.build(t, src, KindAuto)
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != KindDir {
		t.Fatalf("kind %s", res.Kind)
	}
	img := filepath.Join(out, "rootfs.ext4")
	e2fsck(t, img)
	if st := statIn(t, f, img, "/bin/sh"); st.Type != "symlink" {
		t.Fatalf("/bin/sh %+v", st)
	}
	if st := statIn(t, f, img, "/sbin/flame-init"); st.Type != "regular" || st.Mode != 0o755 {
		t.Fatalf("/sbin/flame-init %+v", st)
	}
	if os.Geteuid() == 0 {
		if st := statIn(t, f, img, "/etc/owned"); st.UID != 4321 || st.GID != 42 || st.Mode != 0o640 {
			t.Fatalf("/etc/owned %+v", st)
		}
	}
	f.scratchEmpty(t)
}

func gz(t testing.TB, b []byte) []byte {
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	z.Write(b)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func digestHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// twoLayers is a base layer and a layer that deletes, makes opaque and adds.
func twoLayers(t testing.TB) ([]byte, []byte) {
	l1 := writeTar(t, []tarEntry{
		{h: tar.Header{Typeflag: tar.TypeDir, Name: "etc/", Mode: 0o755}},
		{h: tar.Header{Typeflag: tar.TypeReg, Name: "etc/gone", Mode: 0o644}, body: "old"},
		{h: tar.Header{Typeflag: tar.TypeDir, Name: "opt/", Mode: 0o755}},
		{h: tar.Header{Typeflag: tar.TypeReg, Name: "opt/lower", Mode: 0o644}, body: "lower"},
		{h: tar.Header{Typeflag: tar.TypeReg, Name: "etc/kept", Mode: 0o644}, body: "kept"},
	})
	l2 := writeTar(t, []tarEntry{
		{h: tar.Header{Typeflag: tar.TypeReg, Name: "etc/.wh.gone"}},
		{h: tar.Header{Typeflag: tar.TypeDir, Name: "opt/", Mode: 0o755}},
		{h: tar.Header{Typeflag: tar.TypeReg, Name: "opt/.wh..wh..opq"}},
		{h: tar.Header{Typeflag: tar.TypeReg, Name: "opt/upper", Mode: 0o755}, body: "upper"},
	})
	return l1, l2
}

func checkTwoLayers(t testing.TB, f fixture, img string) {
	e2fsck(t, img)
	for _, p := range []string{"/etc/gone", "/opt/lower", "/etc/.wh.gone", "/opt/.wh..wh..opq"} {
		if _, err := StatImage(context.Background(), f.tools, img, p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: want absent, got %v", p, err)
		}
	}
	for _, p := range []string{"/etc/kept", "/opt/upper"} {
		statIn(t, f, img, p)
	}
}

func TestBuildFromDockerSave(t *testing.T) {
	f := newFixture(t)
	l1, l2 := twoLayers(t)
	h1, h2 := digestHex(l1), digestHex(l2)
	man, _ := json.Marshal([]map[string]any{{"Config": "blobs/sha256/cfg", "RepoTags": []string{"x:1"},
		"Layers": []string{"blobs/sha256/" + h1, "blobs/sha256/" + h2}}})
	arch := writeTar(t, []tarEntry{
		{h: tar.Header{Typeflag: tar.TypeDir, Name: "blobs/sha256/", Mode: 0o755}},
		{h: tar.Header{Typeflag: tar.TypeReg, Name: "blobs/sha256/" + h1, Mode: 0o644}, body: string(l1)},
		{h: tar.Header{Typeflag: tar.TypeReg, Name: "blobs/sha256/" + h2, Mode: 0o644}, body: string(l2)},
		{h: tar.Header{Typeflag: tar.TypeReg, Name: "manifest.json", Mode: 0o644}, body: string(man)},
	})
	src := filepath.Join(f.dir, "save.tar")
	if err := os.WriteFile(src, arch, 0o644); err != nil {
		t.Fatal(err)
	}
	res, out, err := f.build(t, src, KindAuto)
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != KindDockerSave || res.Layers != 2 {
		t.Fatalf("kind %s layers %d", res.Kind, res.Layers)
	}
	checkTwoLayers(t, f, filepath.Join(out, "rootfs.ext4"))

	// A layer whose bytes do not match its digest is refused.
	bad := bytes.Replace(arch, []byte("upper"), []byte("UPPER"), 1)
	if err := os.WriteFile(src, bad, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, out, err := f.build(t, src, KindAuto); !errors.Is(err, ErrFormat) || exists(out) {
		t.Fatalf("tampered layer: %v (out exists: %v)", err, exists(out))
	}
	f.scratchEmpty(t)
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func TestBuildFromOCILayout(t *testing.T) {
	f := newFixture(t)
	l1, l2 := twoLayers(t)
	l2 = gz(t, l2)
	h1, h2 := digestHex(l1), digestHex(l2)
	manifest, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": mtOCIManifest,
		"layers": []map[string]any{{"mediaType": "application/vnd.oci.image.layer.v1.tar", "digest": "sha256:" + h1},
			{"mediaType": "application/vnd.oci.image.layer.v1.tar+gzip", "digest": "sha256:" + h2}}})
	hm := digestHex(manifest)
	other, _ := json.Marshal(map[string]any{"schemaVersion": 2, "layers": []any{}})
	ho := digestHex(other)
	index, _ := json.Marshal(map[string]any{"schemaVersion": 2, "manifests": []map[string]any{
		{"mediaType": mtOCIManifest, "digest": "sha256:" + ho, "platform": map[string]string{"os": "linux", "architecture": "arm64"}},
		{"mediaType": mtOCIManifest, "digest": "sha256:" + hm, "platform": map[string]string{"os": "linux", "architecture": "amd64"}},
	}})
	layout := filepath.Join(f.dir, "layout")
	for name, body := range map[string][]byte{"oci-layout": []byte(`{"imageLayoutVersion":"1.0.0"}`), "index.json": index,
		"blobs/sha256/" + h1: l1, "blobs/sha256/" + h2: l2, "blobs/sha256/" + hm: manifest, "blobs/sha256/" + ho: other} {
		p := filepath.Join(layout, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res, out, err := f.build(t, layout, KindAuto)
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != KindOCI || res.Layers != 2 {
		t.Fatalf("kind %s layers %d", res.Kind, res.Layers)
	}
	checkTwoLayers(t, f, filepath.Join(out, "rootfs.ext4"))
	f.scratchEmpty(t)
}

// Pins: a hostile archive is refused with nothing written (the demo's oracle, in small).
func TestRefusalsWriteNothing(t *testing.T) {
	f := newFixture(t)
	reg := func(n string) tarEntry {
		return tarEntry{h: tar.Header{Typeflag: tar.TypeReg, Name: n, Mode: 0o644}, body: "x"}
	}
	cases := map[string]struct {
		ents []tarEntry
		kind error
	}{
		"escape":      {[]tarEntry{reg("bin/ok"), reg("../../escaped")}, ErrRefused},
		"device":      {[]tarEntry{reg("bin/ok"), {h: tar.Header{Typeflag: tar.TypeChar, Name: "dev/mem", Devmajor: 1, Devminor: 1}}}, ErrRefused},
		"link-out":    {[]tarEntry{reg("bin/ok"), {h: tar.Header{Typeflag: tar.TypeSymlink, Name: "bin/out", Linkname: "../../etc/shadow"}}}, ErrRefused},
		"work-a-file": {[]tarEntry{reg("bin/ok"), reg("work")}, ErrContract},
		"proc-a-link": {[]tarEntry{reg("bin/ok"), {h: tar.Header{Typeflag: tar.TypeSymlink, Name: "proc", Linkname: "/tmp"}}}, ErrContract},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			src := filepath.Join(f.dir, name+".tar")
			if err := os.WriteFile(src, writeTar(t, c.ents), 0o644); err != nil {
				t.Fatal(err)
			}
			_, out, err := f.build(t, src, KindAuto)
			if !errors.Is(err, c.kind) {
				t.Fatalf("got %v, want %v", err, c.kind)
			}
			if exists(out) {
				t.Fatalf("output directory %s was written", out)
			}
			f.scratchEmpty(t)
		})
	}
	t.Run("dynamic-init", func(t *testing.T) {
		dyn := filepath.Join(f.dir, "dyn-init")
		tinyELF(t, dyn, true)
		src := filepath.Join(f.dir, "ok.tar")
		os.WriteFile(src, writeTar(t, []tarEntry{reg("bin/ok")}), 0o644)
		out := filepath.Join(f.dir, "out-dyn")
		_, err := Build(context.Background(), Options{Source: src, Init: dyn, Kernel: f.kernel, Out: out, Scratch: f.scratch, Tools: f.tools})
		if !errors.Is(err, ErrContract) || exists(out) {
			t.Fatalf("got %v (out exists %v)", err, exists(out))
		}
	})
}

func TestVerifyImageCatchesAMissingInit(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	for _, d := range MountDirs {
		os.Mkdir(filepath.Join(root, d), 0o755)
	}
	img := filepath.Join(f.dir, "noinit.ext4")
	if err := Mkfs(context.Background(), f.tools, root, img, 16<<20, 64); err != nil {
		t.Fatal(err)
	}
	if err := VerifyImage(context.Background(), f.tools, img, ""); !errors.Is(err, ErrContract) || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("got %v", err)
	}
}
