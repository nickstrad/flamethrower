package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
)

// signedRoundTrip proves this host can write to and read from the object store through
// URLs flamed signs for the advertised S3 endpoint (PLAN.md section 4.2 item 2, S12).
// The probe body is fresh random bytes every time, so flamed never already holds it: a
// PUT is always made, and the row fails if flamed offers none. The bytes are then read
// back through a signed GET and compared. The probe blob is unreachable and offline GC
// collects it. It returns the evidence line for a passing row.
func signedRoundTrip(ctx context.Context, cl *httpapi.Client, hc *http.Client) (string, error) {
	body := make([]byte, 64)
	if _, err := rand.Read(body); err != nil {
		return "", err
	}
	body = append([]byte("flamethrower preflight probe "), body...)
	d := domain.DigestOf(body).String()
	ups, err := cl.BlobUploads(ctx, []string{d})
	if err != nil {
		return "", fmt.Errorf("ask flamed for a signed PUT: %w", err)
	}
	if len(ups) != 1 || ups[0].Put == nil {
		return "", fmt.Errorf("flamed signed no PUT for a fresh random probe %s: nothing was written", d)
	}
	put := ups[0].Put
	if err := signedDo(ctx, hc, *put, bytes.NewReader(body), int64(len(body)), nil); err != nil {
		return "", fmt.Errorf("signed PUT: %w", err)
	}
	ups, err = cl.BlobUploads(ctx, []string{d})
	if err != nil {
		return "", fmt.Errorf("ask flamed for a signed GET: %w", err)
	}
	if len(ups) != 1 || !ups[0].Present || ups[0].Get == nil {
		return "", fmt.Errorf("after the PUT flamed does not see the probe %s", d)
	}
	var got bytes.Buffer
	if err := signedDo(ctx, hc, *ups[0].Get, nil, 0, &got); err != nil {
		return "", fmt.Errorf("signed GET: %w", err)
	}
	if !bytes.Equal(got.Bytes(), body) {
		return "", fmt.Errorf("signed GET returned %d bytes that differ from the %d written", got.Len(), len(body))
	}
	host := ""
	if u, err := url.Parse(put.URL); err == nil {
		host = u.Host
	}
	return fmt.Sprintf("signed PUT then GET of %d fresh random bytes through %s (%s)", len(body), host, d[:19]), nil
}

// signedDo sends one signed request. For a GET, the body is copied into w (at most 1 MiB).
func signedDo(ctx context.Context, hc *http.Client, s httpapi.SignedDTO, body io.Reader, size int64, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, s.Method, s.URL, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.ContentLength = size
	}
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("transport error to %s", req.URL.Host)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, req.URL.Host)
	}
	if w != nil {
		_, err = io.Copy(w, io.LimitReader(resp.Body, 1<<20))
	}
	return err
}
