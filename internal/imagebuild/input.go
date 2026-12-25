package imagebuild

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// Input kinds, as Stage reports them and as --format names them.
const (
	KindAuto       = "auto"
	KindDir        = "dir"         // a root filesystem directory
	KindTar        = "tar"         // a flat root filesystem tar (docker export), optionally gzipped
	KindDockerSave = "docker-save" // a `docker save` archive: manifest.json and layers
	KindOCI        = "oci"         // an OCI image layout, as a directory or a tar of one
)

// maxMetaJSON bounds manifest.json, index.json and OCI manifests.
const maxMetaJSON = 4 << 20

// Stage feeds src into s. kind is one of the Kind constants; KindAuto picks by looking:
// a directory holding an "oci-layout" file is an OCI layout, any other directory a root
// filesystem; a tar (gzipped or not) holding a top-level manifest.json is a docker save
// archive, one holding "oci-layout" and index.json an OCI layout, any other a flat root
// filesystem. scratch is a directory for a decompressed copy of a gzipped image archive.
// It returns the kind it staged.
func Stage(s *Stager, src, kind, scratch string) (string, error) {
	fi, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if fi.IsDir() {
		if kind == KindAuto {
			kind = KindDir
			if _, err := os.Lstat(path.Join(src, "oci-layout")); err == nil {
				kind = KindOCI
			}
		}
		switch kind {
		case KindDir:
			return kind, s.AddDir(src)
		case KindOCI:
			r, err := os.OpenRoot(src)
			if err != nil {
				return "", err
			}
			defer r.Close()
			return kind, stageImage(s, rootFiles{r}, KindOCI)
		}
		return "", fmt.Errorf("%w: %s is a directory, not a %s", ErrFormat, src, kind)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %s is neither a directory nor a file", ErrFormat, src)
	}
	gz, err := isGzip(src)
	if err != nil {
		return "", err
	}
	if kind == KindAuto || kind == KindDockerSave || kind == KindOCI {
		found, err := scanTop(src, gz)
		if err != nil {
			return "", err
		}
		if kind == KindAuto {
			switch {
			case found["manifest.json"]:
				kind = KindDockerSave
			case found["oci-layout"] && found["index.json"]:
				kind = KindOCI
			default:
				kind = KindTar
			}
		}
	}
	switch kind {
	case KindTar:
		f, err := os.Open(src)
		if err != nil {
			return "", err
		}
		defer f.Close()
		r, err := maybeGunzip(f, gz)
		if err != nil {
			return "", err
		}
		return kind, s.AddTar(r, false)
	case KindDockerSave, KindOCI:
		file := src
		if gz {
			if file, err = gunzipTo(src, scratch); err != nil {
				return "", err
			}
			defer os.Remove(file)
		}
		idx, err := indexTar(file)
		if err != nil {
			return "", err
		}
		defer idx.f.Close()
		return kind, stageImage(s, idx, kind)
	}
	return "", fmt.Errorf("%w: unknown input kind %q", ErrFormat, kind)
}

func isGzip(p string) (bool, error) {
	f, err := os.Open(p)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var b [2]byte
	n, _ := io.ReadFull(f, b[:])
	return n == 2 && b[0] == 0x1f && b[1] == 0x8b, nil
}

func maybeGunzip(r io.Reader, gz bool) (io.Reader, error) {
	if !gz {
		return r, nil
	}
	z, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("%w: gzip: %v", ErrFormat, err)
	}
	return z, nil
}

// layerReader opens a layer for AddTar: gzip is undone, zstd is refused.
func layerReader(r io.Reader) (io.Reader, error) {
	br := bufio.NewReader(r)
	head, _ := br.Peek(4)
	switch {
	case len(head) >= 2 && head[0] == 0x1f && head[1] == 0x8b:
		return maybeGunzip(br, true)
	case bytes.Equal(head, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		return nil, fmt.Errorf("%w: zstd-compressed layers are not read; `docker save` writes uncompressed ones", ErrFormat)
	}
	return br, nil
}

// scanTop lists the top-level regular files of a tar (names cleaned).
func scanTop(p string, gz bool) (map[string]bool, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r, err := maybeGunzip(f, gz)
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return found, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: tar: %v", ErrFormat, err)
		}
		n := strings.TrimPrefix(h.Name, "./")
		if (h.Typeflag == tar.TypeReg || h.Typeflag == tar.TypeRegA) && !strings.Contains(n, "/") {
			found[n] = true
		}
	}
}

func gunzipTo(src, scratch string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	z, err := gzip.NewReader(in)
	if err != nil {
		return "", fmt.Errorf("%w: gzip: %v", ErrFormat, err)
	}
	out, err := os.CreateTemp(scratch, "archive-*.tar")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(out, z); err != nil {
		out.Close()
		os.Remove(out.Name())
		return "", fmt.Errorf("%w: gzip: %v", ErrFormat, err)
	}
	if err := out.Close(); err != nil {
		os.Remove(out.Name())
		return "", err
	}
	return out.Name(), nil
}

// files is read access to the members of an image archive or layout, by clean name.
type files interface {
	open(name string) (io.ReadCloser, error)
}

type rootFiles struct{ r *os.Root }

func (f rootFiles) open(name string) (io.ReadCloser, error) {
	fi, err := f.r.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrFormat, name, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrFormat, name)
	}
	return f.r.Open(name)
}

// tarIndex reads members of an uncompressed tar by offset, so layers can be read in the
// order the manifest names them without unpacking the archive.
type tarIndex struct {
	f       *os.File
	members map[string][2]int64 // name -> offset, size
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func indexTar(p string) (*tarIndex, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	cr := &countingReader{r: f}
	tr := tar.NewReader(cr)
	idx := &tarIndex{f: f, members: map[string][2]int64{}}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return idx, nil
		}
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("%w: tar: %v", ErrFormat, err)
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA {
			continue
		}
		name, err := CleanName(h.Name, 4096)
		if err != nil || name == "" {
			continue // never looked up: lookups use clean names
		}
		// archive/tar has read exactly the header blocks when Next returns, so the
		// count is the member's data offset.
		idx.members[name] = [2]int64{cr.n, h.Size}
	}
}

func (t *tarIndex) open(name string) (io.ReadCloser, error) {
	m, ok := t.members[name]
	if !ok {
		return nil, fmt.Errorf("%w: the archive has no member %q", ErrFormat, name)
	}
	return io.NopCloser(io.NewSectionReader(t.f, m[0], m[1])), nil
}

func readJSON(fs files, name string, v any) error {
	rc, err := fs.open(name)
	if err != nil {
		return err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, maxMetaJSON+1))
	if err != nil {
		return err
	}
	if len(b) > maxMetaJSON {
		return fmt.Errorf("%w: %s is larger than %d bytes", ErrLimit, name, maxMetaJSON)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrFormat, name, err)
	}
	return nil
}

type ociDescriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Platform  *struct {
		Architecture string `json:"architecture"`
		OS           string `json:"os"`
	} `json:"platform,omitempty"`
}

type ociIndex struct {
	MediaType string          `json:"mediaType"`
	Manifests []ociDescriptor `json:"manifests"`
	Layers    []ociDescriptor `json:"layers"` // set when the document is an image manifest
}

// blobPath maps an OCI digest to its path in the layout, refusing anything but
// sha256:<64 hex>.
func blobPath(d string) (string, string, error) {
	alg, hexd, ok := strings.Cut(d, ":")
	if !ok || alg != "sha256" || len(hexd) != 64 {
		return "", "", fmt.Errorf("%w: digest %q", ErrFormat, d)
	}
	if _, err := hex.DecodeString(hexd); err != nil || strings.ToLower(hexd) != hexd {
		return "", "", fmt.Errorf("%w: digest %q", ErrFormat, d)
	}
	return "blobs/sha256/" + hexd, hexd, nil
}

const (
	mtOCIIndex      = "application/vnd.oci.image.index.v1+json"
	mtDockerList    = "application/vnd.docker.distribution.manifest.list.v2+json"
	mtOCIManifest   = "application/vnd.oci.image.manifest.v1+json"
	mtDockerManifst = "application/vnd.docker.distribution.manifest.v2+json"
)

// ociLayers walks index.json down to one linux/amd64 image manifest and returns its
// layers' blob paths and expected digests.
func ociLayers(fsys files) ([][2]string, error) {
	var idx ociIndex
	if err := readJSON(fsys, "index.json", &idx); err != nil {
		return nil, err
	}
	for depth := 0; depth < 4; depth++ {
		if len(idx.Layers) > 0 || idx.MediaType == mtOCIManifest || idx.MediaType == mtDockerManifst {
			var out [][2]string
			for _, l := range idx.Layers {
				p, hexd, err := blobPath(l.Digest)
				if err != nil {
					return nil, err
				}
				out = append(out, [2]string{p, hexd})
			}
			return out, nil
		}
		var pick *ociDescriptor
		var cands []ociDescriptor
		for _, m := range idx.Manifests {
			if m.Platform != nil && (m.Platform.Architecture == "unknown" || m.Platform.OS == "unknown") {
				continue // attestation manifests
			}
			cands = append(cands, m)
		}
		for i, m := range cands {
			if m.Platform == nil || (m.Platform.OS == "linux" && m.Platform.Architecture == "amd64") {
				if pick != nil {
					return nil, fmt.Errorf("%w: the layout holds more than one linux/amd64 image; save one", ErrFormat)
				}
				pick = &cands[i]
			}
		}
		if pick == nil {
			return nil, fmt.Errorf("%w: no linux/amd64 image in the layout (x86_64 only, PLAN.md D26)", ErrFormat)
		}
		p, _, err := blobPath(pick.Digest)
		if err != nil {
			return nil, err
		}
		next := ociIndex{}
		if err := readJSON(fsys, p, &next); err != nil {
			return nil, err
		}
		if next.MediaType == "" {
			next.MediaType = pick.MediaType
		}
		idx = next
	}
	return nil, fmt.Errorf("%w: index nesting too deep", ErrFormat)
}

type dockerManifest struct {
	Config string   `json:"Config"`
	Layers []string `json:"Layers"`
}

func dockerLayers(fsys files) ([][2]string, error) {
	var ms []dockerManifest
	if err := readJSON(fsys, "manifest.json", &ms); err != nil {
		return nil, err
	}
	if len(ms) != 1 {
		return nil, fmt.Errorf("%w: the archive holds %d images; save exactly one", ErrFormat, len(ms))
	}
	var out [][2]string
	for _, l := range ms[0].Layers {
		name, err := CleanName(l, 4096)
		if err != nil || name == "" {
			return nil, fmt.Errorf("%w: layer path %q", ErrFormat, l)
		}
		want := ""
		if strings.HasPrefix(name, "blobs/sha256/") {
			want = strings.TrimPrefix(name, "blobs/sha256/")
		}
		out = append(out, [2]string{name, want})
	}
	return out, nil
}

type hashingReader struct {
	r io.Reader
	h hash.Hash
}

func (h hashingReader) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	h.h.Write(p[:n])
	return n, err
}

func stageImage(s *Stager, fsys files, kind string) error {
	var layers [][2]string
	var err error
	if kind == KindDockerSave {
		layers, err = dockerLayers(fsys)
	} else {
		layers, err = ociLayers(fsys)
	}
	if err != nil {
		return err
	}
	if len(layers) == 0 {
		return fmt.Errorf("%w: the image has no layers", ErrFormat)
	}
	if s.lim.MaxLayers > 0 && len(layers) > s.lim.MaxLayers {
		return fmt.Errorf("%w: %d layers, at most %d", ErrLimit, len(layers), s.lim.MaxLayers)
	}
	for _, l := range layers {
		if err := stageLayer(s, fsys, l[0], l[1]); err != nil {
			return fmt.Errorf("layer %s: %w", l[0], err)
		}
	}
	return nil
}

func stageLayer(s *Stager, fsys files, name, wantHex string) error {
	rc, err := fsys.open(name)
	if err != nil {
		return err
	}
	defer rc.Close()
	hr := hashingReader{r: rc, h: sha256.New()}
	lr, err := layerReader(hr)
	if err != nil {
		return err
	}
	if err := s.AddTar(lr, true); err != nil {
		return err
	}
	if wantHex == "" {
		return nil
	}
	// Read to the end so the digest covers the whole blob (tar padding, gzip trailer).
	if _, err := io.Copy(io.Discard, hr); err != nil && !errors.Is(err, fs.ErrClosed) {
		return err
	}
	if got := hex.EncodeToString(hr.h.Sum(nil)); got != wantHex {
		return fmt.Errorf("%w: layer digest %s, want %s", ErrFormat, got, wantHex)
	}
	return nil
}
