package preflight

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/pgstore"
)

// ServiceOptions name the services to probe.
type ServiceOptions struct {
	PGURL                 string
	S3Endpoint, S3Bucket  string
	S3AccessKey, S3Secret string
}

// Services returns the Postgres and object-store rows.
func Services(o ServiceOptions) func(r *Report) {
	return func(r *Report) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if o.PGURL == "" {
			r.pending("postgres", "postgres", "no database URL (FLAME_PG_URL)")
		} else if st, err := pgstore.Open(ctx, pgstore.Config{URL: o.PGURL}); err != nil {
			r.add("postgres", Fail, err.Error())
		} else {
			if err := st.Ping(ctx); err != nil {
				r.add("postgres", Fail, err.Error())
			} else {
				r.add("postgres", Pass, "connected and pinged")
			}
			st.Close()
		}
		if o.S3Endpoint == "" {
			r.pending("object store", "object store", "no endpoint (FLAME_S3_ENDPOINT)")
			return
		}
		prefix := "preflight/" + domain.NewSessionID().String()
		s3, err := objstore.NewS3(ctx, objstore.S3Config{Endpoint: o.S3Endpoint, Region: "us-east-1", Bucket: o.S3Bucket,
			Prefix: prefix, AccessKey: o.S3AccessKey, SecretKey: o.S3Secret})
		if err != nil {
			r.add("object store", Fail, err.Error())
			return
		}
		if err := s3.EnsureBucket(ctx); err != nil {
			r.add("object store", Fail, err.Error())
			return
		}
		key := "probe.json"
		defer func() { _ = s3.Delete(context.Background(), key) }()
		e1 := s3.CreateIfAbsent(ctx, key, []byte(`{"a":1}`))
		e2 := s3.CreateIfAbsent(ctx, key, []byte(`{"a":2}`))
		body, _, e3 := s3.Get(ctx, key, 1024)
		switch {
		case e1 != nil || e3 != nil:
			r.add("object store: create-if-absent", Fail, fmt.Sprintf("create: %v, read: %v", e1, e3))
		case !errors.Is(e2, objstore.ErrExists) || string(body) != `{"a":1}`:
			r.add("object store: create-if-absent", Fail, fmt.Sprintf("second create: %v; stored %q", e2, body))
		default:
			r.add("object store: create-if-absent", Pass, "first write 200, second 412, stored bytes are the first")
		}
		k2 := "probe-signed.json"
		defer func() { _ = s3.Delete(context.Background(), k2) }()
		sg, err := s3.PresignPut(ctx, k2, time.Minute, true)
		if err != nil {
			r.add("object store: signed conditional PUT", Fail, err.Error())
			return
		}
		put := func() int {
			req, _ := http.NewRequestWithContext(ctx, http.MethodPut, sg.URL, bytes.NewReader([]byte("x")))
			for k, v := range sg.Headers {
				req.Header.Set(k, v)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return -1
			}
			resp.Body.Close()
			return resp.StatusCode
		}
		c1, c2 := put(), put()
		if c1 == 200 && c2 == 412 {
			r.add("object store: signed conditional PUT", Pass, "first signed PUT 200, second 412")
		} else {
			r.add("object store: signed conditional PUT", Fail, fmt.Sprintf("signed PUTs answered %d then %d, want 200 then 412", c1, c2))
		}
	}
}
