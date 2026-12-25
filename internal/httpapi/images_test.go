// Story: `flame image ls` (GET /v1/images) lists every image tag exactly once, in name
// then tag order, however it is paged, with the digest `image get` reports and when the
// tag was last written (PLAN.md 2.5 and 13.4, N4).
//
// What these tests prove: for generated sets of published tags (some moved with
// --expect at a later time), paging through the list with any page size, with or without
// a name filter, yields exactly the published tags in key order, no duplicates and no
// gaps; each row's digest equals GetTag's for that tag, its archs are the manifest's and
// its written time is the store's time of the tag's last write. Page sizes past 500 or
// below 1 fall back to 100; a bad cursor or name is a 400.
// How they probe: the real handler and typed client over httptest, the real control
// Service on the in-memory object store with a settable clock.
// What they do not prove: SeaweedFS's LastModified (the S3 adapter maps it; demo-image
// lists tags from SeaweedFS), or listing while tags are written concurrently.
package httpapi

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
)

type imageEnv struct {
	mem *objstore.Memory
	svc *control.Service
	cl  *Client
	now time.Time
	k   domain.Digest
}

func newImageEnv(t testing.TB) *imageEnv {
	e := &imageEnv{mem: objstore.NewMemory("t/"), now: time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)}
	e.mem.SetClock(func() time.Time { return e.now })
	e.svc = control.New(nil, objstore.ForControl{S: e.mem}, nil, control.DefaultConfig(), slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	srv := httptest.NewServer(NewServer(e.svc, ServerConfig{}, slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(srv.Close)
	e.cl = NewClient(srv.URL, "")
	body := []byte("kernel")
	e.k = domain.DigestOf(body)
	if err := e.mem.Put(context.Background(), domain.BlobKey(e.k).String(), body); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *imageEnv) publish(t testing.TB, ref domain.ImageRef, rootfs string, expect *domain.Digest) domain.Digest {
	r := []byte(rootfs)
	rd := domain.DigestOf(r)
	if err := e.mem.Put(context.Background(), domain.BlobKey(rd).String(), r); err != nil {
		t.Fatal(err)
	}
	m := domain.Manifest{Version: 1, Name: ref.Name, Tag: ref.Tag, InitContract: 1,
		Archs: map[string]domain.ArchImage{domain.ArchAMD64: {Kernel: e.k, Rootfs: rd, BootArgs: "console=ttyS0"}}}
	d, err := e.svc.PutTag(context.Background(), m, expect)
	if err != nil {
		t.Fatalf("publish %s: %v", ref, err)
	}
	return d
}

type listedTag struct {
	digest  string
	written time.Time
}

// Pins: the list endpoint paginates (every tag once, in order, under any page size).
func TestImageListPaginates(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		e := newImageEnv(t)
		names := []string{"alpine", "alpine.x", "py", "py3", "tools"}
		tags := []string{"1", "1.0", "2", "latest", "v-1"}
		want := map[string]listedTag{}
		n := rapid.IntRange(0, 25).Draw(rt, "n")
		for i := 0; i < n; i++ {
			ref, _ := domain.NewImageRef(rapid.SampledFrom(names).Draw(rt, "name"), rapid.SampledFrom(tags).Draw(rt, "tag"))
			e.now = e.now.Add(time.Duration(rapid.IntRange(1, 100).Draw(rt, "dt")) * time.Second)
			var expect *domain.Digest
			if cur, ok := want[ref.String()]; ok {
				d, _ := domain.ParseDigest(cur.digest)
				expect = &d
			}
			d := e.publish(t, ref, rapid.StringN(1, 20, -1).Draw(rt, "rootfs"), expect)
			if cur, ok := want[ref.String()]; ok && cur.digest == d.String() {
				continue // republished unchanged: nothing written
			}
			want[ref.String()] = listedTag{digest: d.String(), written: e.now}
		}
		filter := ""
		if rapid.Bool().Draw(rt, "filter") {
			filter = rapid.SampledFrom(names).Draw(rt, "filterName")
		}
		var keys []string
		for k := range want {
			if name, _, _ := strings.Cut(k, ":"); filter == "" || name == filter {
				keys = append(keys, k)
			}
		}
		// Key order: images/<name>/<tag>.json.
		sort.Slice(keys, func(i, j int) bool { return tagKey(keys[i]) < tagKey(keys[j]) })
		limit := rapid.IntRange(1, 8).Draw(rt, "limit")
		var got []string
		after := ""
		for pages := 0; ; pages++ {
			if pages > len(keys)+2 {
				rt.Fatalf("paging does not end")
			}
			page, err := e.cl.Images(context.Background(), filter, after, limit)
			if err != nil {
				rt.Fatal(err)
			}
			if len(page.Images) > limit {
				rt.Fatalf("page of %d for limit %d", len(page.Images), limit)
			}
			for _, it := range page.Images {
				ref := it.Name + ":" + it.Tag
				got = append(got, ref)
				w := want[ref]
				if it.Digest != w.digest || !it.Written.Equal(w.written) || len(it.Archs) != 1 || it.Archs[0] != "amd64" {
					rt.Fatalf("%s: got %+v, want %+v", ref, it, w)
				}
				g, err := e.cl.GetTag(context.Background(), it.Name, it.Tag)
				if err != nil || g.Digest != it.Digest {
					rt.Fatalf("%s: GetTag %v %v, list says %s", ref, g.Digest, err, it.Digest)
				}
			}
			if page.Next == "" {
				break
			}
			after = page.Next
		}
		if strings.Join(got, " ") != strings.Join(keys, " ") {
			rt.Fatalf("listed %v, want %v", got, keys)
		}
	})
}

func tagKey(ref string) string {
	name, tag, _ := strings.Cut(ref, ":")
	return "images/" + name + "/" + tag + ".json"
}

func TestImageListBounds(t *testing.T) {
	e := newImageEnv(t)
	for i := 0; i < 103; i++ {
		ref, _ := domain.NewImageRef("many", fmt.Sprintf("t%03d", i))
		e.publish(t, ref, fmt.Sprintf("r%d", i), nil)
	}
	for _, limit := range []int{0, -1, 501} {
		page, err := e.cl.Images(context.Background(), "", "", limit)
		if err != nil || len(page.Images) != control.DefaultImagePage || page.Next != "many:t099" {
			t.Fatalf("limit %d: %d rows next %q err %v", limit, len(page.Images), page.Next, err)
		}
	}
	page, err := e.cl.Images(context.Background(), "", "", 500)
	if err != nil || len(page.Images) != 103 || page.Next != "" {
		t.Fatalf("limit 500: %d rows next %q err %v", len(page.Images), page.Next, err)
	}
	empty, err := e.cl.Images(context.Background(), "none", "", 10)
	if err != nil || empty.Images == nil || len(empty.Images) != 0 {
		t.Fatalf("empty list: %+v %v", empty, err)
	}
	for _, bad := range [][2]string{{"Bad Name", ""}, {"", "no-colon"}, {"", "x:"}} {
		_, err := e.cl.Images(context.Background(), bad[0], bad[1], 10)
		if err == nil || !strings.Contains(err.Error(), "validation") && !strings.Contains(err.Error(), "400") {
			t.Fatalf("%v: want a validation error, got %v", bad, err)
		}
	}
}
