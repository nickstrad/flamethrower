package objstore

import (
	"context"
	"io"
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
)

// ForControl adapts a Store to control.Objects, translating this package's types into the
// control plane's at the boundary.
type ForControl struct{ S Store }

var _ control.Objects = ForControl{}

func (f ForControl) CreateIfAbsent(ctx context.Context, key string, body []byte) error {
	return f.S.CreateIfAbsent(ctx, key, body)
}

func (f ForControl) ReplaceIfMatch(ctx context.Context, key string, body []byte, etag string) (string, error) {
	return f.S.ReplaceIfMatch(ctx, key, body, etag)
}

func (f ForControl) Get(ctx context.Context, key string, maxBytes int64) ([]byte, string, error) {
	return f.S.Get(ctx, key, maxBytes)
}

func (f ForControl) GetStream(ctx context.Context, key string) (io.ReadCloser, control.ObjectInfo, error) {
	rc, info, err := f.S.GetStream(ctx, key)
	return rc, control.ObjectInfo{Key: info.Key, Size: info.Size, ETag: info.ETag}, err
}

func (f ForControl) Head(ctx context.Context, key string) (control.ObjectInfo, error) {
	info, err := f.S.Head(ctx, key)
	return control.ObjectInfo{Key: info.Key, Size: info.Size, ETag: info.ETag}, err
}

func (f ForControl) List(ctx context.Context, prefix, startAfter string, limit int) ([]control.ObjectInfo, string, error) {
	items, next, err := f.S.List(ctx, prefix, startAfter, limit)
	out := make([]control.ObjectInfo, 0, len(items))
	for _, it := range items {
		out = append(out, control.ObjectInfo{Key: it.Key, Size: it.Size, ETag: it.ETag, Modified: it.Modified})
	}
	return out, next, err
}

func (f ForControl) PresignPut(ctx context.Context, key string, ttl time.Duration, createIfAbsent bool) (control.Signed, error) {
	s, err := f.S.PresignPut(ctx, key, ttl, createIfAbsent)
	return control.Signed{Method: s.Method, URL: s.URL, Headers: s.Headers}, err
}

func (f ForControl) PresignGet(ctx context.Context, key string, ttl time.Duration) (control.Signed, error) {
	s, err := f.S.PresignGet(ctx, key, ttl)
	return control.Signed{Method: s.Method, URL: s.URL, Headers: s.Headers}, err
}

func (f ForControl) PresignHead(ctx context.Context, key string, ttl time.Duration) (control.Signed, error) {
	s, err := f.S.PresignHead(ctx, key, ttl)
	return control.Signed{Method: s.Method, URL: s.URL, Headers: s.Headers}, err
}
