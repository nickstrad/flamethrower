// Story: under a flood, the API takes on at most the work it was configured for and
// answers the rest at once with 429, before any handler runs (PLAN.md slice 8: "admission
// never accepts past the configured bound"). Whatever the order of arrivals, releases and
// clock steps, the number of admitted requests in their handler never exceeds the
// concurrency bound, the admissions in any window [t1, t2] never exceed
// burst + rate·(t2−t1), and a request is refused only when one of those bounds is
// actually reached. Over real concurrent HTTP calls held at a barrier, the handler is
// entered at most `bound` times at once, every refusal is a fast 429 with Retry-After,
// and a refused request never reaches the handler.
package httpapi

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pgregory.net/rapid"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestAdmissionNeverPastBound(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		max := rapid.IntRange(0, 6).Draw(t, "max")
		rate := rapid.IntRange(0, 20).Draw(t, "rate") // per second; 0 = no bucket
		burst := rapid.IntRange(1, 8).Draw(t, "burst")
		clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
		a := NewAdmission(max, float64(rate), burst, clk.Now)

		var held []func()
		var accepts []time.Duration // admission times, relative to start
		var now time.Duration
		// Model bucket in milli-tokens, exact integers.
		modelTokens := int64(burst) * 1000
		for i := 0; i < 200; i++ {
			switch rapid.IntRange(0, 2).Draw(t, "op") {
			case 0: // arrive
				rel, wait, ok := a.Acquire()
				atMax := max > 0 && len(held) >= max
				if ok {
					if atMax {
						t.Fatalf("admitted with %d in flight, bound %d", len(held), max)
					}
					if rate > 0 && modelTokens < 1000-1 {
						t.Fatalf("admitted with model tokens %d/1000", modelTokens)
					}
					if rate > 0 {
						modelTokens -= 1000
					}
					held = append(held, rel)
					accepts = append(accepts, now)
				} else {
					if wait <= 0 {
						t.Fatalf("refusal without a retry hint: %v", wait)
					}
					if !atMax && !(rate > 0 && modelTokens < 1000+1) {
						t.Fatalf("refused below both bounds: in flight %d/%d, tokens %d/1000", len(held), max, modelTokens)
					}
				}
			case 1: // finish one
				if len(held) == 0 {
					continue
				}
				j := rapid.IntRange(0, len(held)-1).Draw(t, "which")
				held[j]()
				held[j]() // a second release must be harmless
				held = append(held[:j], held[j+1:]...)
			case 2: // time passes
				d := time.Duration(rapid.IntRange(0, 400).Draw(t, "ms")) * time.Millisecond
				clk.Add(d)
				now += d
				if rate > 0 {
					modelTokens += d.Milliseconds() * int64(rate)
					if modelTokens > int64(burst)*1000 {
						modelTokens = int64(burst) * 1000
					}
				}
			}
			if got := a.InFlight(); got != len(held) {
				t.Fatalf("in flight %d, model %d", got, len(held))
			}
			if max > 0 && len(held) > max {
				t.Fatalf("in flight %d past bound %d", len(held), max)
			}
		}
		if rate == 0 {
			return
		}
		// Window bound: admissions in [accepts[i], accepts[j]] <= burst + rate*(span).
		for i := range accepts {
			for j := i; j < len(accepts); j++ {
				n := j - i + 1
				span := (accepts[j] - accepts[i]).Seconds()
				if float64(n) > float64(burst)+float64(rate)*span+1e-6 {
					t.Fatalf("%d admissions in %.3fs: past burst %d + rate %d/s", n, span, burst, rate)
				}
			}
		}
	})
}

func TestAdmissionConcurrentHTTP(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		bound := rapid.IntRange(1, 8).Draw(rt, "bound")
		callers := rapid.IntRange(bound, 40).Draw(rt, "callers")
		a := NewAdmission(bound, 0, 0, time.Now)

		var cur, peak, entered atomic.Int64
		gate := make(chan struct{})
		h := limit(func(w http.ResponseWriter, r *http.Request) {
			entered.Add(1)
			n := cur.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			<-gate // hold every admitted request until the flood is over
			cur.Add(-1)
			w.WriteHeader(http.StatusOK)
		}, a, nil)
		srv := httptest.NewServer(h)
		defer srv.Close()
		var gateOnce sync.Once
		openGate := func() { gateOnce.Do(func() { close(gate) }) }
		defer openGate() // runs before srv.Close, even when the check fails

		type res struct {
			code  int
			retry string
			took  time.Duration
		}
		out := make(chan res, callers)
		var wg sync.WaitGroup
		for i := 0; i < callers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				t0 := time.Now()
				resp, err := http.Get(srv.URL)
				if err != nil {
					out <- res{code: -1}
					return
				}
				resp.Body.Close()
				out <- res{resp.StatusCode, resp.Header.Get("Retry-After"), time.Since(t0)}
			}()
		}
		// Refusals come back while the admitted ones are still held at the gate.
		refused := 0
		deadline := time.After(10 * time.Second)
		for refused < callers-bound {
			select {
			case r := <-out:
				if r.code != http.StatusTooManyRequests {
					openGate()
					rt.Fatalf("got %d while %d requests were held; want 429", r.code, bound)
				}
				if r.retry == "" {
					rt.Fatalf("429 without Retry-After")
				}
				if r.took > 2*time.Second {
					rt.Fatalf("refusal took %v", r.took)
				}
				refused++
			case <-deadline:
				rt.Fatalf("only %d of %d refusals arrived", refused, callers-bound)
			}
		}
		openGate()
		wg.Wait()
		close(out)
		for r := range out {
			if r.code != http.StatusOK {
				rt.Fatalf("admitted request ended %d", r.code)
			}
		}
		if p := peak.Load(); p > int64(bound) {
			rt.Fatalf("peak %d inside the handler, bound %d", p, bound)
		}
		if e := entered.Load(); e != int64(bound) {
			rt.Fatalf("handler entered %d times, want %d (refused requests must not reach it)", e, bound)
		}
	})
}
