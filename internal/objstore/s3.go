package objstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/cenkalti/backoff/v5"
)

// S3Config configures the S3 adapter. Secrets come from the environment or a 0600 file at
// the edge (CODING-APPROACH.md section 3); this struct is never logged.
type S3Config struct {
	// Endpoint is the URL flamed dials, e.g. http://127.0.0.1:28333.
	Endpoint string
	// AdvertisedEndpoint is the URL signed URLs are signed against: the address nodes and
	// CLIs reach the store by. Defaults to Endpoint.
	AdvertisedEndpoint string
	// Region defaults to us-east-1.
	Region string
	Bucket string
	// Prefix is the root prefix every key is stored under (normalised by CleanPrefix).
	Prefix    string
	AccessKey string
	SecretKey string
	// Timeout bounds one whole call, retries included, for every operation except
	// PutStream and GetStream. Default 30 s. The caller's deadline wins if it is sooner.
	Timeout time.Duration
	// StreamTimeout bounds PutStream, and GetStream until its reader is closed. Default
	// 30 min.
	StreamTimeout time.Duration
	// MaxTries bounds attempts per call, the first included. Default 4.
	MaxTries uint
}

// S3 is the Store over aws-sdk-go-v2, path-style, with the SDK's retryer off and the
// adapter's own bounded, jittered backoff retrying only infrastructure errors (5xx, 429,
// transport). Request and response checksums are computed only when an operation
// requires them.
type S3 struct {
	cfg     S3Config
	root    string
	client  *s3.Client
	presign *s3.PresignClient
}

func checkEndpoint(name, e string) error {
	u, err := url.Parse(e)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("objstore: %s %q is not an http(s) URL: %w", name, e, ErrInvalid)
	}
	return nil
}

// NewS3 validates cfg and builds the adapter. It makes no network call.
func NewS3(_ context.Context, cfg S3Config) (*S3, error) {
	if cfg.AdvertisedEndpoint == "" {
		cfg.AdvertisedEndpoint = cfg.Endpoint
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.StreamTimeout <= 0 {
		cfg.StreamTimeout = 30 * time.Minute
	}
	if cfg.MaxTries == 0 {
		cfg.MaxTries = 4
	}
	if err := checkEndpoint("endpoint", cfg.Endpoint); err != nil {
		return nil, err
	}
	if err := checkEndpoint("advertised endpoint", cfg.AdvertisedEndpoint); err != nil {
		return nil, err
	}
	if cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("objstore: bucket, access key and secret key are required: %w", ErrInvalid)
	}
	httpClient := &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		ExpectContinueTimeout: time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   32,
	}}
	opts := func(endpoint string) s3.Options {
		return s3.Options{
			Region:                     cfg.Region,
			BaseEndpoint:               aws.String(strings.TrimRight(endpoint, "/")),
			UsePathStyle:               true,
			Credentials:                credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, ""),
			Retryer:                    aws.NopRetryer{},
			HTTPClient:                 httpClient,
			RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
			ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		}
	}
	return &S3{
		cfg:     cfg,
		root:    CleanPrefix(cfg.Prefix),
		client:  s3.New(opts(cfg.Endpoint)),
		presign: s3.NewPresignClient(s3.New(opts(cfg.AdvertisedEndpoint))),
	}, nil
}

// EnsureBucket creates the configured bucket if it does not exist. For tests, demos and
// first start; flamed's normal path assumes the bucket exists.
func (s *S3) EnsureBucket(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()
	return s.retry(ctx, "create bucket", s.cfg.Bucket, func(ctx context.Context) error {
		_, err := s.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(s.cfg.Bucket)})
		var ae smithy.APIError
		if errors.As(err, &ae) && (ae.ErrorCode() == "BucketAlreadyOwnedByYou" || ae.ErrorCode() == "BucketAlreadyExists") {
			return nil
		}
		return classifyErr("create bucket", s.cfg.Bucket, err)
	})
}

// retriable marks a classified error the adapter may retry.
type retriable struct{ err error }

func (r retriable) Error() string { return r.err.Error() }
func (r retriable) Unwrap() error { return r.err }

// classifyErr maps an SDK error to the package's errors. Infrastructure errors worth
// retrying come back wrapped in retriable.
func classifyErr(op, key string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return infra(op, key, err)
	}
	status := 0
	var re *smithyhttp.ResponseError
	if errors.As(err, &re) && re.Response != nil {
		status = re.HTTPStatusCode()
	}
	code := ""
	var ae smithy.APIError
	if errors.As(err, &ae) {
		code = ae.ErrorCode()
	}
	switch {
	case code == "NoSuchBucket":
		return infra(op, key, err)
	case status == http.StatusNotFound || code == "NoSuchKey" || code == "NotFound":
		return fmt.Errorf("objstore: %s %q: %w (HTTP %d %s)", op, key, ErrNotFound, status, code)
	case status == http.StatusPreconditionFailed || status == http.StatusConflict ||
		code == "PreconditionFailed" || code == "ConditionalRequestConflict":
		if op == "create" {
			return fmt.Errorf("objstore: %s %q: %w (HTTP %d %s)", op, key, ErrExists, status, code)
		}
		return fmt.Errorf("objstore: %s %q: %w (HTTP %d %s)", op, key, ErrPrecondition, status, code)
	case status == 0, status == http.StatusTooManyRequests, status >= 500:
		return retriable{infra(op, key, err)}
	default:
		return infra(op, key, err)
	}
}

// retry runs try under the adapter's bounded backoff, retrying only errors try returns
// wrapped in retriable, and returns the last classified error with the marker removed.
func (s *S3) retry(ctx context.Context, op, key string, try func(context.Context) error) error {
	var last error
	b := &backoff.ExponentialBackOff{
		InitialInterval:     50 * time.Millisecond,
		RandomizationFactor: 0.5,
		Multiplier:          2,
		MaxInterval:         time.Second,
	}
	_, err := backoff.Retry(ctx, func() (struct{}, error) {
		err := try(ctx)
		if err == nil {
			return struct{}{}, nil
		}
		var r retriable
		if errors.As(err, &r) {
			last = r.err
			return struct{}{}, err
		}
		last = err
		return struct{}{}, backoff.Permanent(err)
	}, backoff.WithBackOff(b), backoff.WithMaxTries(s.cfg.MaxTries), backoff.WithMaxElapsedTime(0))
	if err == nil {
		return nil
	}
	if last == nil {
		return infra(op, key, err)
	}
	if cerr := ctx.Err(); cerr != nil && !errors.Is(last, cerr) {
		return infra(op, key, fmt.Errorf("%w; last error: %v", cerr, last))
	}
	return last
}

func (s *S3) call(ctx context.Context, op, key string, try func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()
	return s.retry(ctx, op, key, try)
}

func (s *S3) put(ctx context.Context, op, key string, body []byte, ifNoneMatch, ifMatch string) (string, error) {
	var etag string
	err := s.call(ctx, op, key, func(ctx context.Context) error {
		in := &s3.PutObjectInput{
			Bucket:        aws.String(s.cfg.Bucket),
			Key:           aws.String(s.root + key),
			Body:          bytes.NewReader(body),
			ContentLength: aws.Int64(int64(len(body))),
		}
		if ifNoneMatch != "" {
			in.IfNoneMatch = aws.String(ifNoneMatch)
		}
		if ifMatch != "" {
			in.IfMatch = aws.String(ifMatch)
		}
		out, err := s.client.PutObject(ctx, in)
		if err != nil {
			return classifyErr(op, key, err)
		}
		etag = aws.ToString(out.ETag)
		return nil
	})
	return etag, err
}

// Put implements Store.
func (s *S3) Put(ctx context.Context, key string, body []byte) error {
	if err := checkKey(s.root, key); err != nil {
		return err
	}
	_, err := s.put(ctx, "put", key, body, "", "")
	return err
}

// PutStream implements Store. The payload is sent unsigned (UNSIGNED-PAYLOAD) so it is
// read once; integrity is the caller's (blobs are content-addressed and checked on read).
// It retries only when r is an io.Seeker, rewinding to r's starting offset.
func (s *S3) PutStream(ctx context.Context, key string, r io.Reader, size int64) error {
	if err := checkKey(s.root, key); err != nil {
		return err
	}
	if err := checkSize(size); err != nil {
		return err
	}
	seeker, canRewind := r.(io.Seeker)
	var start int64
	if canRewind {
		var err error
		if start, err = seeker.Seek(0, io.SeekCurrent); err != nil {
			canRewind = false
		}
	}
	ctx, cancel := context.WithTimeout(ctx, s.cfg.StreamTimeout)
	defer cancel()
	first := true
	return s.retry(ctx, "put stream", key, func(ctx context.Context) error {
		if !first {
			if _, err := seeker.Seek(start, io.SeekStart); err != nil {
				return infra("put stream", key, err)
			}
		}
		first = false
		_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
			Bucket:        aws.String(s.cfg.Bucket),
			Key:           aws.String(s.root + key),
			Body:          io.LimitReader(r, size),
			ContentLength: aws.Int64(size),
		}, s3.WithAPIOptions(v4.SwapComputePayloadSHA256ForUnsignedPayloadMiddleware))
		cerr := classifyErr("put stream", key, err)
		var rt retriable
		if !canRewind && errors.As(cerr, &rt) {
			return rt.err // one try only: the reader cannot be replayed
		}
		return cerr
	})
}

// CreateIfAbsent implements Store.
func (s *S3) CreateIfAbsent(ctx context.Context, key string, body []byte) error {
	if err := checkKey(s.root, key); err != nil {
		return err
	}
	_, err := s.put(ctx, "create", key, body, "*", "")
	return err
}

// ReplaceIfMatch implements Store.
func (s *S3) ReplaceIfMatch(ctx context.Context, key string, body []byte, etag string) (string, error) {
	if err := checkKey(s.root, key); err != nil {
		return "", err
	}
	if etag == "" {
		return "", fmt.Errorf("objstore: replace %q: empty etag: %w", key, ErrInvalid)
	}
	return s.put(ctx, "replace", key, body, "", etag)
}

// Get implements Store.
func (s *S3) Get(ctx context.Context, key string, maxBytes int64) ([]byte, string, error) {
	if err := checkKey(s.root, key); err != nil {
		return nil, "", err
	}
	if err := checkMaxBytes(maxBytes); err != nil {
		return nil, "", err
	}
	var body []byte
	var etag string
	err := s.call(ctx, "get", key, func(ctx context.Context) error {
		out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.root + key)})
		if err != nil {
			return classifyErr("get", key, err)
		}
		defer out.Body.Close() //nolint:errcheck // read-side close; the read error is what matters
		if n := aws.ToInt64(out.ContentLength); n > maxBytes {
			return fmt.Errorf("objstore: get %q: %d bytes > %d: %w", key, n, maxBytes, ErrTooLarge)
		}
		b, err := io.ReadAll(io.LimitReader(out.Body, maxBytes+1))
		if err != nil {
			return retriable{infra("get", key, err)}
		}
		if int64(len(b)) > maxBytes {
			return fmt.Errorf("objstore: get %q: more than %d bytes: %w", key, maxBytes, ErrTooLarge)
		}
		body, etag = b, aws.ToString(out.ETag)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return body, etag, nil
}

// streamBody closes the call's context with the body and reports read failures as
// infrastructure errors.
type streamBody struct {
	io.ReadCloser
	key    string
	cancel context.CancelFunc
}

func (b *streamBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		return n, infra("get stream read", b.key, err)
	}
	return n, err
}

func (b *streamBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

// GetStream implements Store. The reader stays valid until Close or StreamTimeout.
func (s *S3) GetStream(ctx context.Context, key string) (io.ReadCloser, Info, error) {
	if err := checkKey(s.root, key); err != nil {
		return nil, Info{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.cfg.StreamTimeout)
	var out *s3.GetObjectOutput
	err := s.retry(ctx, "get stream", key, func(ctx context.Context) error {
		var err error
		out, err = s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.root + key)})
		return classifyErr("get stream", key, err)
	})
	if err != nil {
		cancel()
		return nil, Info{}, err
	}
	info := Info{Key: key, Size: aws.ToInt64(out.ContentLength), ETag: aws.ToString(out.ETag)}
	return &streamBody{ReadCloser: out.Body, key: key, cancel: cancel}, info, nil
}

// Head implements Store.
func (s *S3) Head(ctx context.Context, key string) (Info, error) {
	if err := checkKey(s.root, key); err != nil {
		return Info{}, err
	}
	var info Info
	err := s.call(ctx, "head", key, func(ctx context.Context) error {
		out, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.root + key)})
		if err != nil {
			return classifyErr("head", key, err)
		}
		info = Info{Key: key, Size: aws.ToInt64(out.ContentLength), ETag: aws.ToString(out.ETag)}
		return nil
	})
	return info, err
}

// List implements Store with ListObjectsV2 and StartAfter. Listing order is the store's:
// SeaweedFS walks keys as filer paths, which differs from byte order only where keys at
// the same position mix "/" with a byte below it (see docs/knowledge).
func (s *S3) List(ctx context.Context, prefix, startAfter string, limit int) ([]Info, string, error) {
	if err := checkPrefix(s.root, prefix); err != nil {
		return nil, "", err
	}
	if err := checkPrefix(s.root, startAfter); err != nil {
		return nil, "", err
	}
	if err := checkLimit(limit); err != nil {
		return nil, "", err
	}
	var items []Info
	var next string
	err := s.call(ctx, "list", prefix, func(ctx context.Context) error {
		in := &s3.ListObjectsV2Input{
			Bucket:  aws.String(s.cfg.Bucket),
			Prefix:  aws.String(s.root + prefix),
			MaxKeys: aws.Int32(int32(limit)),
		}
		if startAfter != "" {
			in.StartAfter = aws.String(s.root + startAfter)
		}
		out, err := s.client.ListObjectsV2(ctx, in)
		if err != nil {
			return classifyErr("list", prefix, err)
		}
		items = items[:0]
		for _, o := range out.Contents {
			k := aws.ToString(o.Key)
			if !strings.HasPrefix(k, s.root+prefix) {
				return infra("list", prefix, fmt.Errorf("store returned key %q outside the prefix", k))
			}
			items = append(items, Info{Key: strings.TrimPrefix(k, s.root), Size: aws.ToInt64(o.Size), ETag: aws.ToString(o.ETag), Modified: aws.ToTime(o.LastModified)})
		}
		if len(items) > limit {
			return infra("list", prefix, fmt.Errorf("store returned %d keys for a limit of %d", len(items), limit))
		}
		next = ""
		if aws.ToBool(out.IsTruncated) {
			if len(items) == 0 {
				return infra("list", prefix, errors.New("store reported a truncated, empty page"))
			}
			next = items[len(items)-1].Key
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return items, next, nil
}

// Delete implements Store.
func (s *S3) Delete(ctx context.Context, key string) error {
	if err := checkKey(s.root, key); err != nil {
		return err
	}
	return s.call(ctx, "delete", key, func(ctx context.Context) error {
		_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.root + key)})
		if err := classifyErr("delete", key, err); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		return nil
	})
}

func signed(p *v4.PresignedHTTPRequest) Signed {
	s := Signed{Method: p.Method, URL: p.URL, Headers: map[string]string{}}
	for k, vs := range p.SignedHeader {
		if strings.EqualFold(k, "Host") || len(vs) == 0 {
			continue // net/http sends Host from the URL
		}
		s.Headers[http.CanonicalHeaderKey(k)] = strings.Join(vs, ",")
	}
	return s
}

// PresignPut implements Store, signing against the advertised endpoint. With
// createIfAbsent, If-None-Match: * is a signed header: the client must send it.
func (s *S3) PresignPut(ctx context.Context, key string, ttl time.Duration, createIfAbsent bool) (Signed, error) {
	if err := checkKey(s.root, key); err != nil {
		return Signed{}, err
	}
	if err := checkTTL(ttl); err != nil {
		return Signed{}, err
	}
	in := &s3.PutObjectInput{Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.root + key)}
	if createIfAbsent {
		in.IfNoneMatch = aws.String("*")
	}
	p, err := s.presign.PresignPutObject(ctx, in, s3.WithPresignExpires(ttl))
	if err != nil {
		return Signed{}, infra("presign put", key, err)
	}
	return signed(p), nil
}

// PresignGet implements Store, signing against the advertised endpoint.
func (s *S3) PresignGet(ctx context.Context, key string, ttl time.Duration) (Signed, error) {
	if err := checkKey(s.root, key); err != nil {
		return Signed{}, err
	}
	if err := checkTTL(ttl); err != nil {
		return Signed{}, err
	}
	p, err := s.presign.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.root + key)},
		s3.WithPresignExpires(ttl))
	if err != nil {
		return Signed{}, infra("presign get", key, err)
	}
	return signed(p), nil
}

// PresignHead implements Store, signing against the advertised endpoint.
func (s *S3) PresignHead(ctx context.Context, key string, ttl time.Duration) (Signed, error) {
	if err := checkKey(s.root, key); err != nil {
		return Signed{}, err
	}
	if err := checkTTL(ttl); err != nil {
		return Signed{}, err
	}
	p, err := s.presign.PresignHeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(s.cfg.Bucket), Key: aws.String(s.root + key)},
		s3.WithPresignExpires(ttl))
	if err != nil {
		return Signed{}, infra("presign head", key, err)
	}
	return signed(p), nil
}

var _ Store = (*S3)(nil)
