package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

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

// signedStoreAddress asks flamed to sign a PUT for a digest it cannot hold and checks the
// address that URL names with storeAddress. Nothing is written: the URL is only read.
func signedStoreAddress(ctx context.Context, cl *httpapi.Client, flamed *url.URL) (string, error) {
	body := make([]byte, 32)
	if _, err := rand.Read(body); err != nil {
		return "", err
	}
	ups, err := cl.BlobUploads(ctx, []string{domain.DigestOf(body).String()})
	if err != nil {
		return "", fmt.Errorf("ask flamed for a signed URL: %w", err)
	}
	if len(ups) != 1 || ups[0].Put == nil {
		return "", fmt.Errorf("flamed signed no URL for a fresh digest")
	}
	return storeAddress(ctx, flamed, ups[0].Put.URL, net.DefaultResolver.LookupHost)
}

// storeAddress judges the host a signed URL names, as a node sees it (PLAN.md section 4.2
// item 2: "a Compose service name or a loopback address is not an advertised endpoint").
// Both hosts are judged by the addresses they resolve to on this host, not by how they
// are spelled: a name (an /etc/hosts alias, "localhost.") that resolves to a loopback or
// unspecified address is this host itself. The two hosts are held to different rules. The
// signed URL's host counts as this host when any of its addresses is local, because a
// dialer may pick that one. flamed counts as on this host only when every one of its
// addresses is local: a name that also has an address elsewhere does not show that the
// control plane was reached here. The row fails when the signed URL's host is this host
// while flamed is not shown to be, and when it is a name that does not resolve here. Both
// on this host is one host talking to itself, which is a supported layout. The evidence
// of a pass names the host and, for a name, what it resolves to, so the report shows both
// addresses a node dials.
func storeAddress(ctx context.Context, flamed *url.URL, signed string, lookup func(context.Context, string) ([]string, error)) (string, error) {
	u, err := url.Parse(signed)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("flamed's signed URL is not a URL with a host")
	}
	host := u.Hostname()
	local, _, addrs, err := resolvesLocal(ctx, host, lookup)
	if err != nil {
		return "", fmt.Errorf("signed URLs name %s, which does not resolve on this host (a Compose service name is not an advertised endpoint): "+
			"set FLAME_S3_ADVERTISED_ENDPOINT on the control host (install-control.sh --s3-advertise): %v", u.Host, err)
	}
	via := ""
	if net.ParseIP(host) == nil && len(addrs) > 0 {
		via = fmt.Sprintf(" (resolves to %s)", strings.Join(addrs, ", "))
	}
	if !local {
		return fmt.Sprintf("signed URLs name %s%s", u.Host, via), nil
	}
	// A flamed host that does not resolve counts as not local: the DNS row has already
	// failed for it, and a pass here would hide the loopback store address. So does one
	// with a local address among others.
	_, flamedOnlyLocal, flamedAddrs, err := resolvesLocal(ctx, flamed.Hostname(), lookup)
	if err != nil || !flamedOnlyLocal {
		flamedVia := ""
		if len(flamedAddrs) > 0 {
			flamedVia = fmt.Sprintf(" (resolves to %s, not only to this host)", strings.Join(flamedAddrs, ", "))
		}
		return "", fmt.Errorf("flamed at %s%s signs URLs for %s%s, a loopback address no other host can dial: "+
			"set FLAME_S3_ADVERTISED_ENDPOINT on the control host to the address nodes reach (install-control.sh --s3-bind, --s3-advertise)",
			flamed.Host, flamedVia, u.Host, via)
	}
	return fmt.Sprintf("signed URLs name %s%s (loopback, as flamed's own URL: one host)", u.Host, via), nil
}

// resolvesLocal reports how far host is this host itself. A local address is a loopback
// or unspecified one. anyLocal: host is such an address, is spelled "localhost", or is a
// name of which at least one resolved address is local (a dialer may pick any of them).
// onlyLocal: host is such an address, or a name whose every resolved address is local.
// It returns the addresses a name resolved to. An address literal is never looked up.
func resolvesLocal(ctx context.Context, host string, lookup func(context.Context, string) ([]string, error)) (anyLocal, onlyLocal bool, addrs []string, err error) {
	if ip := net.ParseIP(host); ip != nil {
		l := ip.IsLoopback() || ip.IsUnspecified()
		return l, l, nil, nil
	}
	addrs, err = lookup(ctx, host)
	if err != nil {
		return false, false, nil, err
	}
	if len(addrs) == 0 {
		return false, false, nil, fmt.Errorf("%s resolves to no address", host)
	}
	anyLocal, onlyLocal = isLoopbackHost(host), true
	for _, a := range addrs {
		if ip := net.ParseIP(a); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
			anyLocal = true
		} else {
			onlyLocal = false
		}
	}
	return anyLocal, onlyLocal, addrs, nil
}

func isLoopbackHost(h string) bool {
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}
