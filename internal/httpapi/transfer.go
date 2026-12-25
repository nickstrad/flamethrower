package httpapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/domain"
)

// Transfer moves bytes through signed URLs (agent.Transfer). It never sees credentials.
type Transfer struct{ HTTP *http.Client }

// NewTransfer builds a transfer client. Per-call deadlines come from ctx.
func NewTransfer() *Transfer {
	return &Transfer{HTTP: &http.Client{Transport: &http.Transport{
		ResponseHeaderTimeout: 60 * time.Second, IdleConnTimeout: 90 * time.Second, MaxIdleConnsPerHost: 8,
	}}}
}

var _ agent.Transfer = (*Transfer)(nil)

func (t *Transfer) Get(ctx context.Context, u agent.SignedURL, w io.Writer, maxBytes int64) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.URL, nil)
	if err != nil {
		return 0, err
	}
	for k, v := range u.Headers {
		req.Header.Set(k, v)
	}
	resp, err := t.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: get: %v", domain.ErrInfrastructure, redact(err))
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return 0, fmt.Errorf("%w: signed get: 404", domain.ErrNotFound)
	case resp.StatusCode != http.StatusOK:
		return 0, fmt.Errorf("%w: signed get: HTTP %d", domain.ErrInfrastructure, resp.StatusCode)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return n, fmt.Errorf("%w: get body: %v", domain.ErrInfrastructure, err)
	}
	if n > maxBytes {
		return n, fmt.Errorf("%w: object larger than %d bytes", domain.ErrValidation, maxBytes)
	}
	return n, nil
}

func (t *Transfer) Put(ctx context.Context, u agent.SignedURL, r io.Reader, size int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.URL, r)
	if err != nil {
		return err
	}
	req.ContentLength = size
	for k, v := range u.Headers {
		req.Header.Set(k, v)
	}
	resp, err := t.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("%w: put: %v", domain.ErrInfrastructure, redact(err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return nil
	case http.StatusPreconditionFailed, http.StatusConflict:
		return fmt.Errorf("%w: signed put: object exists", domain.ErrConflict)
	}
	return fmt.Errorf("%w: signed put: HTTP %d", domain.ErrInfrastructure, resp.StatusCode)
}

// Head returns the size of the object behind a signed HEAD (the agent's check after a
// 412 on its own PUT, PLAN.md section 2.3).
func (t *Transfer) Head(ctx context.Context, u agent.SignedURL) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.URL, nil)
	if err != nil {
		return 0, err
	}
	for k, v := range u.Headers {
		req.Header.Set(k, v)
	}
	resp, err := t.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: head: %v", domain.ErrInfrastructure, redact(err))
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return 0, fmt.Errorf("%w: signed head: 404", domain.ErrNotFound)
	case resp.StatusCode != http.StatusOK:
		return 0, fmt.Errorf("%w: signed head: HTTP %d", domain.ErrInfrastructure, resp.StatusCode)
	case resp.ContentLength < 0:
		return 0, fmt.Errorf("%w: signed head: no Content-Length", domain.ErrInfrastructure)
	}
	return resp.ContentLength, nil
}

// redact drops the URL (a bearer token) from transport errors.
func redact(err error) string {
	if ue, ok := err.(interface{ Unwrap() error }); ok && ue.Unwrap() != nil {
		return ue.Unwrap().Error()
	}
	return "transport error"
}
