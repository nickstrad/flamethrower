package httpapi

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// AdmitConfig bounds how much client work the API takes on (slice 8). A request over a
// bound is answered at once with 429 and kind "overload", before its handler runs, so a
// rejected submit leaves no jobs row and no spec.json. Agent routes are never limited:
// running work must not slow down because clients are flooding the API.
type AdmitConfig struct {
	// MaxSubmits is how many submits may be in their handler at once. 0 means no bound.
	MaxSubmits int
	// MaxClient is how many client (API-token) requests of any kind may be in their
	// handler at once. 0 means no bound.
	MaxClient int
	// SubmitRate is submits per second admitted on average; SubmitBurst is how many may
	// arrive at once. SubmitRate 0 means no rate limit.
	SubmitRate  float64
	SubmitBurst int
}

// Admission is a concurrency bound plus a token bucket. Its decisions depend only on the
// calls made and the clock it is given, which is what the property test relies on.
type Admission struct {
	mu       sync.Mutex
	now      func() time.Time
	max      int // 0: unbounded
	inFlight int
	rate     float64 // tokens per second; 0: no bucket
	burst    int64   // in nano-tokens, like tokens
	tokens   int64   // nano-tokens: integers, so long runs of refills do not drift
	last     time.Time
}

// NewAdmission builds a limiter. now is the clock (time.Now in production).
func NewAdmission(max int, rate float64, burst int, now func() time.Time) *Admission {
	if burst < 1 {
		burst = 1
	}
	a := &Admission{now: now, max: max, rate: rate, burst: int64(burst) * nano, tokens: int64(burst) * nano}
	a.last = now()
	return a
}

const nano = int64(time.Second) // one token, in nano-tokens

// Acquire admits one request or refuses it without waiting. On success the caller must
// call the returned release exactly once. retryAfter is a hint for the Retry-After header.
func (a *Admission) Acquire() (release func(), retryAfter time.Duration, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.max > 0 && a.inFlight >= a.max {
		return nil, time.Second, false
	}
	if a.rate > 0 {
		t := a.now()
		if el := t.Sub(a.last); el > 0 {
			add := math.Round(float64(el.Nanoseconds()) * a.rate)
			if add >= float64(a.burst) {
				a.tokens = a.burst
			} else if a.tokens += int64(add); a.tokens > a.burst {
				a.tokens = a.burst
			}
			a.last = t
		}
		if a.tokens < nano {
			wait := time.Duration(math.Ceil(float64(nano-a.tokens) / a.rate))
			return nil, max(wait, time.Millisecond), false
		}
		a.tokens -= nano
	}
	a.inFlight++
	var once sync.Once
	return func() {
		once.Do(func() {
			a.mu.Lock()
			a.inFlight--
			a.mu.Unlock()
		})
	}, 0, true
}

// InFlight reports how many admitted requests have not released yet.
func (a *Admission) InFlight() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.inFlight
}

// limit wraps h so that every request must pass each admission in order. A refusal
// releases what was already taken and answers 429.
func limit(h http.HandlerFunc, adms ...*Admission) http.HandlerFunc {
	var live []*Admission
	for _, a := range adms {
		if a != nil {
			live = append(live, a)
		}
	}
	if len(live) == 0 {
		return h
	}
	return func(w http.ResponseWriter, r *http.Request) {
		for _, a := range live {
			rel, wait, ok := a.Acquire()
			if !ok {
				secs := int(wait / time.Second)
				if wait%time.Second != 0 {
					secs++
				}
				if secs < 1 {
					secs = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(secs))
				writeJSON(w, http.StatusTooManyRequests, ErrorBody{ErrorDTO{Kind: "overload",
					Code: "overloaded", Message: "the API is at its admission bound; retry later", Retryable: true}})
				return
			}
			defer rel()
		}
		h(w, r)
	}
}

// Timeouts bound how long a slow, hung or half-sent client can hold a connection.
type Timeouts struct {
	ReadHeader time.Duration // headers must arrive within this
	Read       time.Duration // the whole request, body included
	Idle       time.Duration // keep-alive between requests
}

// DefaultTimeouts is what flamed serves with. There is no write timeout: claims
// long-poll and log follows answer slowly on purpose.
var DefaultTimeouts = Timeouts{ReadHeader: 10 * time.Second, Read: 30 * time.Second, Idle: 120 * time.Second}

// NewHTTPServer wraps h with the connection timeouts.
func NewHTTPServer(h http.Handler, t Timeouts) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: t.ReadHeader, ReadTimeout: t.Read, IdleTimeout: t.Idle}
}
