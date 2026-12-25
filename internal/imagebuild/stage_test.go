// Story: the host-side unpacker of `flame image build` stages exactly the tree an
// archive describes and nothing else, and refuses every hostile archive before it can
// write outside its staging directory (PLAN.md 13.4, N4; I9's classes for this decoder).
//
// What these tests prove: for generated valid trees (directories, files, links inside the
// tree, hard links), the staged tree equals the model entry for entry, with the owners
// and modes the archive asked for recorded. For generated hostile archives, one class at a
// time and hidden among valid entries (an absolute name, a ".." escape, a write through a
// link, a link whose target climbs out, a hard link to a missing or outside file, a
// device node, a FIFO, a duplicate name, a control character, past the entry, byte and
// name-length limits), staging fails with ErrRefused or ErrLimit and nothing appears
// outside the staging directory. With DropSpecial, device nodes and FIFOs are dropped and
// named. Layers apply in order with whiteouts and opaque directories, against a reference
// computed in the test.
// How they probe: rapid generators build archives with archive/tar; the stager runs on
// a real directory under t.TempDir() whose sibling "outside" holds a sentinel; the staged
// tree is read back with Lstat/Readlink/ReadFile.
// What they do not prove: that mkfs.ext4 records the tree (build_test.go does), or
// anything about xattrs, which are not carried.
package imagebuild

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// node is one entry of the model tree.
type node struct {
	kind   byte // 'd', 'f', 'l' (symlink)
	data   string
	target string
	mode   uint32
	uid    int
}

type tree map[string]node

// tarEntry is one header plus body, written in order.
type tarEntry struct {
	h    tar.Header
	body string
}

func writeTar(t testing.TB, ents []tarEntry) []byte {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range ents {
		h := e.h
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(e.body))
		}
		if h.Format == tar.FormatUnknown {
			h.Format = tar.FormatPAX
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatalf("write header %q: %v", h.Name, err)
		}
		if e.body != "" {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

var nameGen = rapid.SampledFrom([]string{"a", "b", "bin", "etc", "lib", "x y", `q"t`, "über", "long-" + strings.Repeat("n", 40), ".wh.x"})

// genTree draws a valid tree: parents always directories, links confined, hard links
// to files already drawn. It returns the entries in tar order and the model.
func genTree(t *rapid.T) ([]tarEntry, tree, []string) {
	m := tree{}
	var order []string
	var ents []tarEntry
	var hardlinks []string
	dirs := []string{""}
	n := rapid.IntRange(0, 25).Draw(t, "n")
	for i := 0; i < n; i++ {
		parent := rapid.SampledFrom(dirs).Draw(t, "parent")
		base := nameGen.Draw(t, "base")
		p := base
		if parent != "" {
			p = parent + "/" + base
		}
		if _, ok := m[p]; ok {
			continue
		}
		uid := rapid.SampledFrom([]int{0, 0, 100, 65534}).Draw(t, "uid")
		mode := rapid.SampledFrom([]uint32{0o644, 0o755, 0o600, 0o4755, 0o2755, 0o1777, 0o400}).Draw(t, "mode")
		var files []string
		for _, q := range order {
			if m[q].kind == 'f' {
				files = append(files, q)
			}
		}
		kinds := []byte{'d', 'f', 'l'}
		if len(files) > 0 {
			kinds = append(kinds, 'h')
		}
		switch rapid.SampledFrom(kinds).Draw(t, "kind") {
		case 'd':
			m[p] = node{kind: 'd', mode: mode &^ 0o6000, uid: uid}
			dirs = append(dirs, p)
			ents = append(ents, tarEntry{h: tar.Header{Typeflag: tar.TypeDir, Name: p + "/", Mode: int64(mode &^ 0o6000), Uid: uid}})
		case 'f':
			data := rapid.StringN(0, 300, -1).Draw(t, "data")
			m[p] = node{kind: 'f', data: data, mode: mode, uid: uid}
			ents = append(ents, tarEntry{h: tar.Header{Typeflag: tar.TypeReg, Name: p, Mode: int64(mode), Uid: uid}, body: data})
		case 'l':
			depth := strings.Count(p, "/")
			up := rapid.IntRange(0, depth).Draw(t, "up")
			target := strings.Repeat("../", up) + nameGen.Draw(t, "target")
			if rapid.Bool().Draw(t, "abs") {
				target = "/" + strings.Repeat("../", rapid.IntRange(0, 3).Draw(t, "absup")) + "usr/bin"
			}
			m[p] = node{kind: 'l', target: target, uid: uid}
			ents = append(ents, tarEntry{h: tar.Header{Typeflag: tar.TypeSymlink, Name: p, Linkname: target, Uid: uid}})
		case 'h':
			to := rapid.SampledFrom(files).Draw(t, "to")
			m[p] = m[to]
			hardlinks = append(hardlinks, p+"\x00"+to)
			ents = append(ents, tarEntry{h: tar.Header{Typeflag: tar.TypeLink, Name: "./" + p, Linkname: to}})
		}
		order = append(order, p)
	}
	return ents, m, hardlinks
}

// readTree reads a staged directory back into a model (owners from the stager's meta).
func readTree(t testing.TB, dir string, meta map[string]Meta) tree {
	got := tree{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		mt := meta[rel]
		switch {
		case fi.IsDir():
			got[rel] = node{kind: 'd', mode: mt.Mode, uid: mt.UID}
		case fi.Mode()&fs.ModeSymlink != 0:
			tg, _ := os.Readlink(p)
			got[rel] = node{kind: 'l', target: tg, uid: mt.UID}
		case fi.Mode().IsRegular():
			b, _ := os.ReadFile(p)
			got[rel] = node{kind: 'f', data: string(b), mode: mt.Mode, uid: mt.UID}
		default:
			got[rel] = node{kind: '?'}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func diffTrees(want, got tree) string {
	var keys []string
	for k := range want {
		keys = append(keys, k)
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		w, wok := want[k]
		g, gok := got[k]
		if wok != gok || w != g {
			fmt.Fprintf(&b, "%q: want %+v (%v), got %+v (%v)\n", k, w, wok, g, gok)
		}
	}
	return b.String()
}

// newStage makes work/{tree,outside} with a sentinel outside, and a stager on tree.
func newStage(t testing.TB, lim Limits, drop bool) (*Stager, string) {
	work := t.TempDir()
	treeDir := filepath.Join(work, "tree")
	if err := os.Mkdir(treeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(work, "outside"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "outside", "sentinel"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := NewStager(treeDir, lim, drop)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, work
}

// outsideUntouched checks the work directory holds only tree/ and outside/sentinel.
func outsideUntouched(t testing.TB, work string) {
	ents, err := os.ReadDir(work)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 2 {
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Fatalf("work dir holds %v, want only tree and outside", names)
	}
	o, err := os.ReadDir(filepath.Join(work, "outside"))
	if err != nil || len(o) != 1 || o[0].Name() != "sentinel" {
		t.Fatalf("outside changed: %v %v", o, err)
	}
	if b, _ := os.ReadFile(filepath.Join(work, "outside", "sentinel")); string(b) != "s" {
		t.Fatalf("sentinel changed")
	}
	if _, err := os.Lstat("/etc/flamethrower-escaped"); err == nil {
		t.Fatalf("an escape reached /etc")
	}
}

// Pins: I9 (valid values round-trip) for the rootfs unpacker.
func TestValidTreeStagesExactly(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		ents, want, hard := genTree(rt)
		s, work := newStage(t, DefaultLimits(), false)
		if err := s.AddTar(bytes.NewReader(writeTar(t, ents)), false); err != nil {
			rt.Fatalf("valid tree refused: %v", err)
		}
		got := readTree(t, s.Dir(), s.Meta())
		if d := diffTrees(want, got); d != "" {
			rt.Fatalf("staged tree differs:\n%s", d)
		}
		for _, h := range hard {
			a, b, _ := strings.Cut(h, "\x00")
			fa, _ := os.Stat(filepath.Join(s.Dir(), a))
			fb, _ := os.Stat(filepath.Join(s.Dir(), b))
			if !os.SameFile(fa, fb) {
				rt.Fatalf("hard link %s -> %s is not the same file", a, b)
			}
		}
		outsideUntouched(t, work)
	})
}

// hostile is one malformed class: entries to place among valid ones, and the error kind.
type hostile struct {
	name string
	ents []tarEntry
	kind error
}

func hostileClasses() []hostile {
	reg := func(n string) tarEntry {
		return tarEntry{h: tar.Header{Typeflag: tar.TypeReg, Name: n, Mode: 0o644}, body: "x"}
	}
	return []hostile{
		{"absolute", []tarEntry{reg("/etc/flamethrower-escaped")}, ErrRefused},
		{"dotdot", []tarEntry{reg("../outside/evil")}, ErrRefused},
		{"dotdot-inner", []tarEntry{reg("a/../../outside/evil")}, ErrRefused},
		{"through-link", []tarEntry{
			{h: tar.Header{Typeflag: tar.TypeSymlink, Name: "esc", Linkname: "/"}},
			reg("esc/outside-evil")}, ErrRefused},
		{"through-relative-link", []tarEntry{
			{h: tar.Header{Typeflag: tar.TypeDir, Name: "d/", Mode: 0o755}},
			{h: tar.Header{Typeflag: tar.TypeSymlink, Name: "d/up", Linkname: "."}},
			reg("d/up/evil")}, ErrRefused},
		{"symlink-climbs-out", []tarEntry{{h: tar.Header{Typeflag: tar.TypeSymlink, Name: "out", Linkname: "../outside/sentinel"}}}, ErrRefused},
		{"symlink-climbs-out-deep", []tarEntry{
			{h: tar.Header{Typeflag: tar.TypeDir, Name: "a/b/", Mode: 0o755}},
			{h: tar.Header{Typeflag: tar.TypeSymlink, Name: "a/b/out", Linkname: "../../../x"}}}, ErrRefused},
		{"hardlink-outside", []tarEntry{{h: tar.Header{Typeflag: tar.TypeLink, Name: "hl", Linkname: "../outside/sentinel"}}}, ErrRefused},
		{"hardlink-absolute", []tarEntry{{h: tar.Header{Typeflag: tar.TypeLink, Name: "hl", Linkname: "/etc/passwd"}}}, ErrRefused},
		{"hardlink-missing", []tarEntry{{h: tar.Header{Typeflag: tar.TypeLink, Name: "hl", Linkname: "nothing-here"}}}, ErrRefused},
		{"hardlink-to-link", []tarEntry{
			{h: tar.Header{Typeflag: tar.TypeSymlink, Name: "sl", Linkname: "/etc/passwd"}},
			{h: tar.Header{Typeflag: tar.TypeLink, Name: "hl", Linkname: "sl"}}}, ErrRefused},
		{"char-device", []tarEntry{{h: tar.Header{Typeflag: tar.TypeChar, Name: "dev/null", Devmajor: 1, Devminor: 3, Mode: 0o666}}}, ErrRefused},
		{"block-device", []tarEntry{{h: tar.Header{Typeflag: tar.TypeBlock, Name: "dev/sda", Devmajor: 8, Mode: 0o660}}}, ErrRefused},
		{"fifo", []tarEntry{{h: tar.Header{Typeflag: tar.TypeFifo, Name: "run/fifo", Mode: 0o600}}}, ErrRefused},
		{"duplicate", []tarEntry{reg("dup"), reg("dup")}, ErrRefused},
		{"control-char", []tarEntry{reg("bad\nname")}, ErrRefused},
		{"long-name", []tarEntry{reg("a/" + strings.Repeat("n", 200) + "/" + strings.Repeat("m", 100))}, ErrLimit},
		{"long-component", []tarEntry{reg(strings.Repeat("c", 256))}, ErrLimit},
	}
}

// Pins: I9 (escaping, duplicate, link and special entries; over-limit counts and sizes
// are rejected) for the rootfs unpacker.
func TestHostileArchiveRefusedNothingOutside(t *testing.T) {
	classes := hostileClasses()
	rapid.Check(t, func(rt *rapid.T) {
		valid, _, _ := genTree(rt)
		// Keep the valid part free of the hostile names and of directories they reuse.
		var pre []tarEntry
		for _, e := range valid {
			n := strings.TrimPrefix(strings.TrimSuffix(e.h.Name, "/"), "./")
			if n == "a" || n == "d" || n == "dup" || n == "dev" || n == "run" || n == "esc" || n == "out" ||
				n == "hl" || n == "sl" || strings.HasPrefix(n, "a/") || e.h.Typeflag == tar.TypeLink {
				continue
			}
			pre = append(pre, e)
		}
		c := rapid.SampledFrom(classes).Draw(rt, "class")
		at := rapid.IntRange(0, len(pre)).Draw(rt, "at")
		ents := append(append(append([]tarEntry{}, pre[:at]...), c.ents...), pre[at:]...)
		lim := DefaultLimits()
		lim.MaxPathLen = 255
		s, work := newStage(t, lim, false)
		err := s.AddTar(bytes.NewReader(writeTar(t, ents)), false)
		if !errors.Is(err, c.kind) {
			rt.Fatalf("class %s: got %v, want %v", c.name, err, c.kind)
		}
		outsideUntouched(t, work)
	})
}

// Pins: I9 (over-limit counts and sizes).
func TestLimitsRefuse(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		n := rapid.IntRange(1, 30).Draw(rt, "n")
		size := rapid.IntRange(0, 50).Draw(rt, "size")
		var ents []tarEntry
		for i := 0; i < n; i++ {
			ents = append(ents, tarEntry{h: tar.Header{Typeflag: tar.TypeReg, Name: fmt.Sprintf("f%d", i), Mode: 0o644}, body: strings.Repeat("z", size)})
		}
		lim := DefaultLimits()
		lim.MaxEntries = rapid.IntRange(1, 30).Draw(rt, "maxEntries")
		lim.MaxTotalBytes = int64(rapid.IntRange(0, 1500).Draw(rt, "maxBytes"))
		s, work := newStage(t, lim, false)
		err := s.AddTar(bytes.NewReader(writeTar(t, ents)), false)
		over := n > lim.MaxEntries || int64(n*size) > lim.MaxTotalBytes
		if over != errors.Is(err, ErrLimit) || (!over && err != nil) {
			rt.Fatalf("n=%d size=%d lim=%+v: err %v", n, size, lim, err)
		}
		outsideUntouched(t, work)
	})
}

func TestDropSpecialNamesEachEntry(t *testing.T) {
	ents := []tarEntry{
		{h: tar.Header{Typeflag: tar.TypeDir, Name: "dev/", Mode: 0o755}},
		{h: tar.Header{Typeflag: tar.TypeChar, Name: "dev/null", Devmajor: 1, Devminor: 3, Mode: 0o666}},
		{h: tar.Header{Typeflag: tar.TypeFifo, Name: "dev/initctl", Mode: 0o600}},
		{h: tar.Header{Typeflag: tar.TypeReg, Name: "etc/hostname", Mode: 0o644}, body: "h\n"},
	}
	s, work := newStage(t, DefaultLimits(), true)
	if err := s.AddTar(bytes.NewReader(writeTar(t, ents)), false); err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(s.Notes(), "\n")
	if !strings.Contains(notes, `"dev/null": character device`) || !strings.Contains(notes, `"dev/initctl": FIFO`) {
		t.Fatalf("notes %q", notes)
	}
	got := readTree(t, s.Dir(), s.Meta())
	if _, ok := got["dev/null"]; ok {
		t.Fatal("device staged")
	}
	if got["etc/hostname"].data != "h\n" {
		t.Fatalf("file lost: %+v", got)
	}
	outsideUntouched(t, work)
}

// ---- layers and whiteouts ----

// applyLayerModel is the reference: OCI layer semantics on the model tree.
func applyLayerModel(m tree, opaque, whiteouts []string, adds []tarEntry) {
	under := func(p, dir string) bool { return dir == "" || strings.HasPrefix(p, dir+"/") }
	for _, d := range opaque {
		for k := range m {
			if under(k, d) && k != d {
				delete(m, k)
			}
		}
	}
	for _, w := range whiteouts {
		for k := range m {
			if k == w || strings.HasPrefix(k, w+"/") {
				delete(m, k)
			}
		}
	}
	for _, e := range adds {
		p := strings.TrimSuffix(e.h.Name, "/")
		if cur, ok := m[p]; ok && (cur.kind != 'd' || e.h.Typeflag != tar.TypeDir) {
			for k := range m {
				if strings.HasPrefix(k, p+"/") {
					delete(m, k)
				}
			}
		}
		switch e.h.Typeflag {
		case tar.TypeDir:
			m[p] = node{kind: 'd', mode: uint32(e.h.Mode)}
		case tar.TypeReg:
			m[p] = node{kind: 'f', data: e.body, mode: uint32(e.h.Mode)}
		case tar.TypeSymlink:
			m[p] = node{kind: 'l', target: e.h.Linkname}
		}
	}
}

// Pins: layer application with whiteouts equals the reference computed here.
func TestLayersWithWhiteoutsMatchReference(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		s, work := newStage(t, DefaultLimits(), false)
		model := tree{}
		names := []string{"a", "b", "c", "d"}
		nLayers := rapid.IntRange(1, 5).Draw(rt, "layers")
		for l := 0; l < nLayers; l++ {
			var existing []string
			for k := range model {
				existing = append(existing, k)
			}
			sort.Strings(existing)
			var opaque, whiteouts []string
			var marks []tarEntry
			if len(existing) > 0 && l > 0 {
				for _, w := range rapid.SliceOfNDistinct(rapid.SampledFrom(existing), 0, 3, func(s string) string { return s }).Draw(rt, "wh") {
					if model[w].kind == 'd' && rapid.Bool().Draw(rt, "opq") {
						opaque = append(opaque, w)
						marks = append(marks, tarEntry{h: tar.Header{Typeflag: tar.TypeReg, Name: w + "/" + whOpaque}})
						continue
					}
					whiteouts = append(whiteouts, w)
					dir, base := path.Split(w)
					marks = append(marks, tarEntry{h: tar.Header{Typeflag: tar.TypeReg, Name: dir + whPrefix + base}})
				}
			}
			// Adds: paths of up to three components; never at or under a whiteout.
			blocked := func(p string) bool {
				for _, w := range whiteouts {
					if p == w || strings.HasPrefix(p, w+"/") || strings.HasPrefix(w, p+"/") {
						return true
					}
				}
				return false
			}
			added := map[string]bool{}
			var adds []tarEntry
			nAdds := rapid.IntRange(0, 6).Draw(rt, "adds")
			for i := 0; i < nAdds; i++ {
				depth := rapid.IntRange(1, 3).Draw(rt, "depth")
				var parts []string
				for j := 0; j < depth; j++ {
					parts = append(parts, rapid.SampledFrom(names).Draw(rt, "c"))
				}
				p := strings.Join(parts, "/")
				if blocked(p) || added[p] {
					continue
				}
				kind := rapid.IntRange(0, 2).Draw(rt, "kind")
				if kind != 0 && underAny(opaque, p) {
					continue // an opaque directory, and its parents, stay directories in its own layer
				}
				// Every ancestor is listed as a directory, as layer diffs list them.
				ok := true
				for j := 1; j < depth; j++ {
					anc := strings.Join(parts[:j], "/")
					if added[anc] && !strings.HasSuffix(findName(adds, anc), "/") {
						ok = false // already added as a file in this layer
					}
				}
				if !ok {
					continue
				}
				for j := 1; j < depth; j++ {
					anc := strings.Join(parts[:j], "/")
					if !added[anc] {
						added[anc] = true
						adds = append(adds, tarEntry{h: tar.Header{Typeflag: tar.TypeDir, Name: anc + "/", Mode: 0o755}})
					}
				}
				added[p] = true
				switch kind {
				case 0:
					adds = append(adds, tarEntry{h: tar.Header{Typeflag: tar.TypeDir, Name: p + "/", Mode: 0o700}})
				case 1:
					adds = append(adds, tarEntry{h: tar.Header{Typeflag: tar.TypeReg, Name: p, Mode: 0o644}, body: fmt.Sprintf("L%d %s", l, p)})
				case 2:
					adds = append(adds, tarEntry{h: tar.Header{Typeflag: tar.TypeSymlink, Name: p, Linkname: "/" + p + "-target"}})
				}
			}
			// A later entry under a path added as a file or link would be "under a
			// non-directory": drop such adds, as a real layer never has them.
			adds = consistent(adds)
			// Whiteout marks go anywhere in the layer.
			ents := append([]tarEntry{}, adds...)
			for _, mk := range marks {
				at := rapid.IntRange(0, len(ents)).Draw(rt, "markAt")
				ents = append(ents[:at], append([]tarEntry{mk}, ents[at:]...)...)
			}
			applyLayerModel(model, opaque, whiteouts, adds)
			if err := s.AddTar(bytes.NewReader(writeTar(t, ents)), true); err != nil {
				var ns []string
				for _, e := range ents {
					ns = append(ns, fmt.Sprintf("%c:%s", e.h.Typeflag, e.h.Name))
				}
				rt.Fatalf("layer %d refused: %v\nentries %v\nmodel before %v", l, err, ns, existing)
			}
		}
		got := readTree(t, s.Dir(), s.Meta())
		for k, v := range got { // the model does not track owners
			v.uid = 0
			got[k] = v
		}
		if d := diffTrees(model, got); d != "" {
			rt.Fatalf("staged tree differs from the reference:\n%s", d)
		}
		outsideUntouched(t, work)
	})
}

// underAny reports whether p is one of dirs or an ancestor of one.
func underAny(dirs []string, p string) bool {
	for _, d := range dirs {
		if d == p || strings.HasPrefix(d, p+"/") {
			return true
		}
	}
	return false
}

func findName(ents []tarEntry, p string) string {
	for _, e := range ents {
		if strings.TrimSuffix(e.h.Name, "/") == p {
			return e.h.Name
		}
	}
	return ""
}

// consistent drops entries that would sit under an entry of the same layer that is not
// a directory.
func consistent(ents []tarEntry) []tarEntry {
	nondir := map[string]bool{}
	var out []tarEntry
	for _, e := range ents {
		p := strings.TrimSuffix(e.h.Name, "/")
		bad := false
		for q := range nondir {
			if strings.HasPrefix(p, q+"/") {
				bad = true
			}
		}
		if bad {
			continue
		}
		if e.h.Typeflag != tar.TypeDir {
			nondir[p] = true
		}
		out = append(out, e)
	}
	return out
}

func TestLinkConfined(t *testing.T) {
	for _, c := range []struct {
		name, target string
		ok           bool
	}{
		{"bin/sh", "busybox", true},
		{"bin/sh", "/bin/busybox", true},
		{"bin/sh", "../usr/bin/x", true},
		{"bin/sh", "../../x", false},
		{"a", "..", false},
		{"a/b/c", "../../x", true},
		{"a/b/c", "../../../x", false},
		{"a/b/c", "x/../../../y", true},
		{"a/b/c", "x/../../../../y", false},
		{"lib", "usr/lib", true},
		{"x", "", false},
	} {
		if got := LinkConfined(c.name, c.target); got != c.ok {
			t.Errorf("LinkConfined(%q, %q) = %v, want %v", c.name, c.target, got, c.ok)
		}
	}
}
