package objstore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxMemorySignedPut bounds a body PUT through the Memory fake's signed-URL handler.
const maxMemorySignedPut = 64 << 20

// Memory is an in-memory Store with the same semantics as S3 against SeaweedFS: atomic
// create-if-absent and replace-if-match, MD5 ETags (quoted, as S3 sends them), listing in
// byte order, and signed URLs served by Handler. It is safe for concurrent use.
//
// Signed URLs point at the base URL set with SetBaseURL (an httptest server running
// Handler). Each URL is an HMAC over method, full key, expiry and condition, so it cannot
// be used for another key or method, or after it expires.
type Memory struct {
	root   string
	secret []byte

	mu      sync.Mutex
	objects map[string]memObject
	baseURL string
	now     func() time.Time
}

type memObject struct {
	body     []byte
	etag     string
	modified time.Time
}

// NewMemory returns an empty in-memory store under root prefix prefix.
func NewMemory(prefix string) *Memory {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		panic(fmt.Sprintf("objstore: crypto/rand: %v", err)) // crypto/rand never fails on Linux
	}
	return &Memory{
		root:    CleanPrefix(prefix),
		secret:  secret,
		objects: make(map[string]memObject),
		now:     time.Now,
	}
}

// SetBaseURL sets the URL (scheme and host, e.g. an httptest server's URL) that signed
// URLs point at.
func (m *Memory) SetBaseURL(u string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.baseURL = strings.TrimRight(u, "/")
}

// SetClock replaces the clock used to sign and check signed-URL expiry.
func (m *Memory) SetClock(now func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = now
}

func memETag(body []byte) string {
	sum := md5.Sum(body)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

func clone(b []byte) []byte { return append([]byte(nil), b...) }

// Put implements Store.
func (m *Memory) Put(ctx context.Context, key string, body []byte) error {
	if err := checkKey(m.root, key); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return infra("put", key, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[m.root+key] = memObject{body: clone(body), etag: memETag(body), modified: m.now()}
	return nil
}

// PutStream implements Store. The reader must yield exactly size bytes.
func (m *Memory) PutStream(ctx context.Context, key string, r io.Reader, size int64) error {
	if err := checkKey(m.root, key); err != nil {
		return err
	}
	if err := checkSize(size); err != nil {
		return err
	}
	body, err := io.ReadAll(io.LimitReader(r, size+1))
	if err != nil {
		return infra("put stream", key, err)
	}
	if int64(len(body)) != size {
		return fmt.Errorf("objstore: put stream %q: read %d bytes, want %d: %w", key, len(body), size, ErrInvalid)
	}
	return m.Put(ctx, key, body)
}

// CreateIfAbsent implements Store.
func (m *Memory) CreateIfAbsent(ctx context.Context, key string, body []byte) error {
	if err := checkKey(m.root, key); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return infra("create", key, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.objects[m.root+key]; ok {
		return fmt.Errorf("objstore: create %q: %w", key, ErrExists)
	}
	m.objects[m.root+key] = memObject{body: clone(body), etag: memETag(body), modified: m.now()}
	return nil
}

// ReplaceIfMatch implements Store. An absent key answers ErrPrecondition, as SeaweedFS
// does.
func (m *Memory) ReplaceIfMatch(ctx context.Context, key string, body []byte, etag string) (string, error) {
	if err := checkKey(m.root, key); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", infra("replace", key, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.objects[m.root+key]
	if !ok || cur.etag != etag {
		return "", fmt.Errorf("objstore: replace %q: %w", key, ErrPrecondition)
	}
	o := memObject{body: clone(body), etag: memETag(body), modified: m.now()}
	m.objects[m.root+key] = o
	return o.etag, nil
}

func (m *Memory) lookup(key string) (memObject, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objects[m.root+key]
	return o, ok
}

// Get implements Store.
func (m *Memory) Get(ctx context.Context, key string, maxBytes int64) ([]byte, string, error) {
	if err := checkKey(m.root, key); err != nil {
		return nil, "", err
	}
	if err := checkMaxBytes(maxBytes); err != nil {
		return nil, "", err
	}
	if err := ctx.Err(); err != nil {
		return nil, "", infra("get", key, err)
	}
	o, ok := m.lookup(key)
	if !ok {
		return nil, "", fmt.Errorf("objstore: get %q: %w", key, ErrNotFound)
	}
	if int64(len(o.body)) > maxBytes {
		return nil, "", fmt.Errorf("objstore: get %q: %d bytes > %d: %w", key, len(o.body), maxBytes, ErrTooLarge)
	}
	return clone(o.body), o.etag, nil
}

// GetStream implements Store.
func (m *Memory) GetStream(ctx context.Context, key string) (io.ReadCloser, Info, error) {
	if err := checkKey(m.root, key); err != nil {
		return nil, Info{}, err
	}
	if err := ctx.Err(); err != nil {
		return nil, Info{}, infra("get stream", key, err)
	}
	o, ok := m.lookup(key)
	if !ok {
		return nil, Info{}, fmt.Errorf("objstore: get stream %q: %w", key, ErrNotFound)
	}
	return io.NopCloser(bytes.NewReader(clone(o.body))), Info{Key: key, Size: int64(len(o.body)), ETag: o.etag}, nil
}

// Head implements Store.
func (m *Memory) Head(ctx context.Context, key string) (Info, error) {
	if err := checkKey(m.root, key); err != nil {
		return Info{}, err
	}
	if err := ctx.Err(); err != nil {
		return Info{}, infra("head", key, err)
	}
	o, ok := m.lookup(key)
	if !ok {
		return Info{}, fmt.Errorf("objstore: head %q: %w", key, ErrNotFound)
	}
	return Info{Key: key, Size: int64(len(o.body)), ETag: o.etag}, nil
}

// List implements Store, in byte order of the full key.
func (m *Memory) List(ctx context.Context, prefix, startAfter string, limit int) ([]Info, string, error) {
	if err := checkPrefix(m.root, prefix); err != nil {
		return nil, "", err
	}
	if err := checkPrefix(m.root, startAfter); err != nil {
		return nil, "", err
	}
	if err := checkLimit(limit); err != nil {
		return nil, "", err
	}
	if err := ctx.Err(); err != nil {
		return nil, "", infra("list", prefix, err)
	}
	full := m.root + prefix
	m.mu.Lock()
	var keys []string
	for k := range m.objects {
		if strings.HasPrefix(k, full) && (startAfter == "" || k > m.root+startAfter) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	more := len(keys) > limit
	if more {
		keys = keys[:limit]
	}
	items := make([]Info, 0, len(keys))
	for _, k := range keys {
		o := m.objects[k]
		items = append(items, Info{Key: strings.TrimPrefix(k, m.root), Size: int64(len(o.body)), ETag: o.etag, Modified: o.modified})
	}
	m.mu.Unlock()
	next := ""
	if more {
		next = items[len(items)-1].Key
	}
	return items, next, nil
}

// Delete implements Store.
func (m *Memory) Delete(ctx context.Context, key string) error {
	if err := checkKey(m.root, key); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return infra("delete", key, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, m.root+key)
	return nil
}

// Query parameters of the fake's signed URLs.
const (
	memQExpires = "X-Flame-Expires"
	memQCond    = "X-Flame-Cond"
	memQSig     = "X-Flame-Signature"
)

func (m *Memory) sign(method, fullKey string, exp int64, cond bool) string {
	mac := hmac.New(sha256.New, m.secret)
	fmt.Fprintf(mac, "%s\n%s\n%d\n%t", method, fullKey, exp, cond)
	return hex.EncodeToString(mac.Sum(nil))
}

func escapePath(fullKey string) string {
	segs := strings.Split(fullKey, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

func (m *Memory) presign(method, key string, ttl time.Duration, cond bool) (Signed, error) {
	if err := checkKey(m.root, key); err != nil {
		return Signed{}, err
	}
	if err := checkTTL(ttl); err != nil {
		return Signed{}, err
	}
	m.mu.Lock()
	base, now := m.baseURL, m.now
	m.mu.Unlock()
	if base == "" {
		return Signed{}, infra("presign", key, errors.New("memory store has no base URL (call SetBaseURL)"))
	}
	full := m.root + key
	exp := now().Add(ttl).Unix()
	q := url.Values{}
	q.Set(memQExpires, strconv.FormatInt(exp, 10))
	q.Set(memQCond, strconv.FormatBool(cond))
	q.Set(memQSig, m.sign(method, full, exp, cond))
	s := Signed{Method: method, URL: base + "/" + escapePath(full) + "?" + q.Encode(), Headers: map[string]string{}}
	if cond {
		s.Headers["If-None-Match"] = "*"
	}
	return s, nil
}

// PresignPut implements Store.
func (m *Memory) PresignPut(_ context.Context, key string, ttl time.Duration, createIfAbsent bool) (Signed, error) {
	return m.presign(http.MethodPut, key, ttl, createIfAbsent)
}

// PresignGet implements Store.
func (m *Memory) PresignGet(_ context.Context, key string, ttl time.Duration) (Signed, error) {
	return m.presign(http.MethodGet, key, ttl, false)
}

// PresignHead implements Store.
func (m *Memory) PresignHead(_ context.Context, key string, ttl time.Duration) (Signed, error) {
	return m.presign(http.MethodHead, key, ttl, false)
}

// Handler serves the fake's signed URLs: GET, HEAD and PUT only, each checked against its
// signature, its expiry and (for a conditional PUT) the signed If-None-Match header. It
// answers like S3: 403 for a bad, expired or incomplete signature, 404 for a missing
// object, 412 when a conditional PUT finds the key taken.
func (m *Memory) Handler() http.Handler {
	return http.HandlerFunc(m.serveSigned)
}

func (m *Memory) serveSigned(w http.ResponseWriter, r *http.Request) {
	full := strings.TrimPrefix(r.URL.Path, "/")
	q := r.URL.Query()
	exp, err := strconv.ParseInt(q.Get(memQExpires), 10, 64)
	if err != nil {
		http.Error(w, "AccessDenied: missing expiry", http.StatusForbidden)
		return
	}
	cond := q.Get(memQCond) == "true"
	want := m.sign(r.Method, full, exp, cond)
	if !hmac.Equal([]byte(want), []byte(q.Get(memQSig))) {
		http.Error(w, "SignatureDoesNotMatch", http.StatusForbidden)
		return
	}
	m.mu.Lock()
	now := m.now
	m.mu.Unlock()
	if now().Unix() > exp {
		http.Error(w, "AccessDenied: request has expired", http.StatusForbidden)
		return
	}
	if cond && r.Header.Get("If-None-Match") != "*" {
		http.Error(w, "SignatureDoesNotMatch: signed header If-None-Match missing", http.StatusForbidden)
		return
	}
	if !strings.HasPrefix(full, m.root) {
		http.Error(w, "AccessDenied", http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		m.mu.Lock()
		o, ok := m.objects[full]
		m.mu.Unlock()
		if !ok {
			http.Error(w, "NoSuchKey", http.StatusNotFound)
			return
		}
		w.Header().Set("ETag", o.etag)
		w.Header().Set("Content-Length", strconv.Itoa(len(o.body)))
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write(o.body) // the client hung up; nothing to do
	case http.MethodPut:
		body, err := io.ReadAll(io.LimitReader(r.Body, maxMemorySignedPut+1))
		if err != nil {
			http.Error(w, "IncompleteBody", http.StatusBadRequest)
			return
		}
		if len(body) > maxMemorySignedPut {
			http.Error(w, "EntityTooLarge", http.StatusRequestEntityTooLarge)
			return
		}
		o := memObject{body: body, etag: memETag(body)}
		m.mu.Lock()
		o.modified = m.now()
		if _, exists := m.objects[full]; cond && exists {
			m.mu.Unlock()
			http.Error(w, "PreconditionFailed", http.StatusPreconditionFailed)
			return
		}
		m.objects[full] = o
		m.mu.Unlock()
		w.Header().Set("ETag", o.etag)
		w.WriteHeader(http.StatusOK)
	default:
		http.Error(w, "MethodNotAllowed", http.StatusMethodNotAllowed)
	}
}

var _ Store = (*Memory)(nil)
