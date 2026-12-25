package control

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// ImageTag is one tag as GET /v1/images lists it (PLAN.md section 2.5, N4).
type ImageTag struct {
	Ref    domain.ImageRef
	Digest domain.Digest // of the manifest, as GET /v1/images/{name}/tags/{tag} reports it
	Archs  []string      // the manifest's architectures, sorted
	// Written is when the tag's manifest object was last written (created or moved),
	// from the bucket's listing.
	Written time.Time
}

// Image list page sizes: the default and the most one page holds.
const (
	DefaultImagePage = 100
	MaxImagePage     = 500
)

// ListImages pages through the bucket's images/ prefix in key order: every tag, or
// only name's when name is set. after is the last "name:tag" of the previous page ("" for
// the first); next is the cursor for the following page, "" when there is none.
func (s *Service) ListImages(ctx context.Context, name, after string, limit int) ([]ImageTag, string, error) {
	if limit <= 0 || limit > MaxImagePage {
		limit = DefaultImagePage
	}
	prefix := "images/"
	if name != "" {
		if _, err := domain.NewImageRef(name, "x"); err != nil {
			return nil, "", fmt.Errorf("%w: image name %q", domain.ErrValidation, name)
		}
		prefix += name + "/"
	}
	start := ""
	if after != "" {
		i := strings.LastIndexByte(after, ':')
		if i < 0 {
			return nil, "", fmt.Errorf("%w: after must be name:tag", domain.ErrValidation)
		}
		ref, err := domain.NewImageRef(after[:i], after[i+1:])
		if err != nil {
			return nil, "", fmt.Errorf("%w: after: %v", domain.ErrValidation, err)
		}
		start = domain.ImageTagKey(ref).String()
	}
	items, more, err := s.obj.List(ctx, prefix, start, limit)
	if err != nil {
		return nil, "", err
	}
	out := make([]ImageTag, 0, len(items))
	last := ""
	for _, it := range items {
		k, err := domain.ParseKey(it.Key)
		if err != nil || k.Kind != domain.KeyImageTag {
			continue // not a tag; nothing else is written under images/
		}
		last = k.Image.String()
		b, _, err := s.obj.Get(ctx, it.Key, domain.MaxManifestBytes)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		m, err := domain.DecodeManifest(b)
		if err != nil {
			return nil, "", fmt.Errorf("image tag %s: %w", k.Image, err)
		}
		archs := make([]string, 0, len(m.Archs))
		for a := range m.Archs {
			archs = append(archs, a)
		}
		sort.Strings(archs)
		out = append(out, ImageTag{Ref: k.Image, Digest: domain.DigestOf(domain.Encode(m)), Archs: archs, Written: it.Modified})
	}
	next := ""
	if more != "" {
		next = last
		// next stays "" only if a whole page held no tag key, which nothing writes;
		// the listing then ends rather than loop.
	}
	return out, next, nil
}
