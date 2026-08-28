// Package retry holds the delivery retry policy (ADR-0004): the backoff
// schedule with full jitter, and outcome classification. Pure functions,
// no dependencies — the whole policy is testable without a database or HTTP.
package retry

import (
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"
)

// MaxAttempts is the total number of delivery attempts before a delivery is
// declared exhausted (ADR-0004: ~7h45m of cumulative backoff).
const MaxAttempts = 8

// MaxRetryAfter caps how long a server-provided Retry-After header can push
// the next attempt.
const MaxRetryAfter = time.Hour

// baseDelays[i] is the base delay after attempt i+1 fails (so attempt 2 comes
// up to 5s after attempt 1, and so on).
var baseDelays = []time.Duration{
	5 * time.Second,
	30 * time.Second,
	2 * time.Minute,
	10 * time.Minute,
	30 * time.Minute,
	2 * time.Hour,
	5 * time.Hour,
}

// BaseDelay returns the base (maximum) delay scheduled after the given attempt
// number (1-based) fails. Attempts past the schedule reuse the last entry.
func BaseDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > len(baseDelays) {
		attempt = len(baseDelays)
	}
	return baseDelays[attempt-1]
}

// NextDelay returns the actual delay before the next attempt: full jitter,
// uniform in [0, BaseDelay(attempt)). Full jitter prevents a thundering herd —
// when an endpoint recovers, its queued retries spread out instead of landing
// at once (ADR-0004).
func NextDelay(attempt int) time.Duration {
	return time.Duration(rand.Int64N(int64(BaseDelay(attempt))))
}

// Outcome classifies a delivery attempt.
type Outcome int

const (
	// Success — any 2xx response.
	Success Outcome = iota
	// Retry — transient: transport error/timeout, 408, 429, or 5xx.
	Retry
	// Fail — permanent: any other status (misconfigured endpoint, not a bad
	// message). Retrying would burn attempts on a config problem.
	Fail
)

func (o Outcome) String() string {
	switch o {
	case Success:
		return "success"
	case Retry:
		return "retry"
	default:
		return "fail"
	}
}

// Classify maps an HTTP response (or transport error) to an Outcome.
// err != nil means the request never completed (timeout, connection refused,
// DNS failure) — always retryable. Redirects are disabled on the delivery
// client, so a 3xx lands here as a permanent failure: a webhook receiver that
// redirects is misconfigured.
func Classify(status int, err error) Outcome {
	if err != nil {
		return Retry
	}
	switch {
	case status >= 200 && status < 300:
		return Success
	case status == http.StatusRequestTimeout, status == http.StatusTooManyRequests:
		return Retry
	case status >= 500:
		return Retry
	default:
		return Fail
	}
}

// ParseRetryAfter interprets a Retry-After header value (delta-seconds or HTTP
// date), capped at MaxRetryAfter. ok is false when the value is absent or
// unparseable.
func ParseRetryAfter(value string, now time.Time) (delay time.Duration, ok bool) {
	if value == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(value); err == nil {
		if secs < 0 {
			return 0, false
		}
		delay = time.Duration(secs) * time.Second
	} else if t, err := http.ParseTime(value); err == nil {
		delay = t.Sub(now)
	} else {
		return 0, false
	}
	if delay < 0 {
		delay = 0
	}
	return min(delay, MaxRetryAfter), true
}
