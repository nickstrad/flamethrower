// Story: a caller presents no token, a wrong one, or the other kind's, on any route.
//
// What these tests prove (D31, PLAN.md section 2.5): every route the server registers
// with a token answers a request without the right one with 401 and the one error shape,
// kind "auth", code "unauthorized", not retryable, before its handler runs; the API token
// does not open an agent route nor the join token a CLI route; the client turns that
// answer into an error that is domain.ErrAuth (and, on purpose, still a validation error
// for callers written before D31); and a 401 a handler could return through the error
// path maps to the same status. The reply-shaping helper for GET /v1/gc keeps counts
// whole while naming at most the bound.
// How they probe: the real Server with a nil Service (a refused request never reaches
// it), one request per registered route with the path parameters filled in.
// What they do not prove: that a right token is accepted on each route (the integration
// tests under internal/control and internal/agentprop run every route with tokens off, and
// TestBadTokenIsKindAuth_D31 with them on).
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
)

var pathParam = regexp.MustCompile(`\{[a-z_]+\}`)

func TestEveryRouteRefusesABadToken_D31(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := NewServer(nil, ServerConfig{APIToken: "api-secret", JoinToken: "join-secret"}, log)
	srv := httptest.NewServer(s)
	defer srv.Close()
	routes := s.Routes()
	if len(routes) < 20 {
		t.Fatalf("the server lists %d token routes; it registers more than 20", len(routes))
	}
	kinds := map[string]int{}
	for _, rt := range routes {
		kinds[rt.Token]++
		method, path, ok := strings.Cut(rt.Pattern, " ")
		if !ok {
			t.Fatalf("pattern %q has no method", rt.Pattern)
		}
		other := map[string]string{"api": "join-secret", "agent": "api-secret"}[rt.Token]
		for _, tok := range []string{"", "wrong", other} {
			req, err := http.NewRequest(method, srv.URL+pathParam.ReplaceAllString(path, "x"), strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			if tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("%s: %v", rt.Pattern, err)
			}
			var body ErrorBody
			derr := json.NewDecoder(resp.Body).Decode(&body)
			resp.Body.Close()
			if derr != nil || resp.StatusCode != http.StatusUnauthorized || body.Error.Kind != "auth" ||
				body.Error.Code != "unauthorized" || body.Error.Retryable || body.Error.Message == "" {
				t.Errorf("%s with token %q: status %d, body %+v (%v); want 401 auth/unauthorized, not retryable (D31)",
					rt.Pattern, tok, resp.StatusCode, body.Error, derr)
			}
		}
	}
	if kinds["api"] == 0 || kinds["agent"] == 0 || kinds["api"]+kinds["agent"] != len(routes) {
		t.Fatalf("routes by token: %v; want both kinds and nothing else", kinds)
	}

	// The client: an error a script or the CLI can tell from a bad request.
	_, err := NewClient(srv.URL, "wrong").Status(context.Background())
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != http.StatusUnauthorized || !errors.Is(err, domain.ErrAuth) {
		t.Fatalf("client with a wrong token: %v; want an APIError that is domain.ErrAuth", err)
	}
	if !errors.Is(err, domain.ErrValidation) || domain.Kind(err) != "auth" {
		t.Fatalf("ErrAuth: is validation %v, kind %q; want it to stay a validation error for older callers and name itself auth",
			errors.Is(err, domain.ErrValidation), domain.Kind(err))
	}
	if domain.Kind(domain.ErrValidation) != "validation" {
		t.Fatalf("a plain validation error is kind %q", domain.Kind(domain.ErrValidation))
	}
}

func TestGCReportNamesAtMostTheBound(t *testing.T) {
	keys := func(prefix string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = prefix + strings.Repeat("0", 3) + string(rune('a'+i%26))
		}
		return out
	}
	p := control.GCPlan{LosingAttempts: keys("l", 300), OldAttempts: keys("o", 300), Blobs: keys("b", 300), Bytes: 42, KeptSpecs: 7}
	r := gcReport(p, 500)
	if len(r.LosingAttempts) != 300 || len(r.OldAttempts) != 200 || len(r.Blobs) != 0 || !r.Truncated {
		t.Fatalf("listed %d/%d/%d truncated %v; want 300/200/0 and truncated", len(r.LosingAttempts), len(r.OldAttempts), len(r.Blobs), r.Truncated)
	}
	if r.LosingCount != 300 || r.OldCount != 300 || r.BlobCount != 300 || r.Bytes != 42 || r.KeptSpecs != 7 {
		t.Fatalf("counts %d/%d/%d bytes %d kept %d; want the whole plan's", r.LosingCount, r.OldCount, r.BlobCount, r.Bytes, r.KeptSpecs)
	}
	if r.Blobs == nil {
		t.Fatal("an empty listing must encode as [], not null")
	}
	p = control.GCPlan{LosingAttempts: keys("l", 200), OldAttempts: keys("o", 200), Blobs: keys("b", 100)}
	if r = gcReport(p, 500); r.Truncated || len(r.LosingAttempts)+len(r.OldAttempts)+len(r.Blobs) != 500 {
		t.Fatalf("a plan of exactly the bound: truncated %v, %d listed; want all 500, not truncated", r.Truncated,
			len(r.LosingAttempts)+len(r.OldAttempts)+len(r.Blobs))
	}
	if r = gcReport(control.GCPlan{}, 500); r.Truncated || r.LosingAttempts == nil || r.OldAttempts == nil || r.Blobs == nil {
		t.Fatalf("an empty plan: %+v; want three empty lists, not truncated", r)
	}
}
