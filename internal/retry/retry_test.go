package retry

import (
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestBaseDelayMonotonicGrowth(t *testing.T) {
	prev := time.Duration(0)
	for attempt := 1; attempt < MaxAttempts; attempt++ {
		base := BaseDelay(attempt)
		if base <= prev {
			t.Errorf("BaseDelay(%d) = %v, not greater than BaseDelay(%d) = %v",
				attempt, base, attempt-1, prev)
		}
		prev = base
	}
	// Out-of-range attempts clamp instead of panicking.
	if BaseDelay(0) != BaseDelay(1) {
		t.Error("BaseDelay(0) should clamp to first entry")
	}
	if BaseDelay(100) != BaseDelay(7) {
		t.Error("BaseDelay(100) should clamp to last entry")
	}
}

func TestNextDelayJitterBounds(t *testing.T) {
	for attempt := 1; attempt <= MaxAttempts; attempt++ {
		base := BaseDelay(attempt)
		for i := 0; i < 500; i++ {
			d := NextDelay(attempt)
			if d < 0 || d > base {
				t.Fatalf("NextDelay(%d) = %v outside [0, %v]", attempt, d, base)
			}
		}
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		name   string
		status int
		err    error
		want   Outcome
	}{
		{"200 ok", 200, nil, Success},
		{"204 no content", 204, nil, Success},
		{"transport error", 0, errors.New("connection refused"), Retry},
		{"timeout error", 0, errors.New("context deadline exceeded"), Retry},
		{"500", 500, nil, Retry},
		{"503", 503, nil, Retry},
		{"429 rate limited", 429, nil, Retry},
		{"408 request timeout", 408, nil, Retry},
		{"404 not found", 404, nil, Fail},
		{"401 unauthorized", 401, nil, Fail},
		{"410 gone", 410, nil, Fail},
		{"301 redirect (redirects off)", 301, nil, Fail},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.status, tc.err); got != tc.want {
				t.Errorf("Classify(%d, %v) = %v, want %v", tc.status, tc.err, got, tc.want)
			}
		})
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC)

	if d, ok := ParseRetryAfter("30", now); !ok || d != 30*time.Second {
		t.Errorf("delta-seconds: got %v ok=%v", d, ok)
	}
	if d, ok := ParseRetryAfter("7200", now); !ok || d != MaxRetryAfter {
		t.Errorf("cap at 1h: got %v ok=%v", d, ok)
	}
	httpDate := now.Add(90 * time.Second).Format(http.TimeFormat)
	if d, ok := ParseRetryAfter(httpDate, now); !ok || d != 90*time.Second {
		t.Errorf("http date: got %v ok=%v", d, ok)
	}
	if _, ok := ParseRetryAfter("", now); ok {
		t.Error("empty value should not be ok")
	}
	if _, ok := ParseRetryAfter("soon", now); ok {
		t.Error("garbage value should not be ok")
	}
	if _, ok := ParseRetryAfter("-5", now); ok {
		t.Error("negative seconds should not be ok")
	}
	past := now.Add(-time.Minute).Format(http.TimeFormat)
	if d, ok := ParseRetryAfter(past, now); !ok || d != 0 {
		t.Errorf("past http date clamps to 0: got %v ok=%v", d, ok)
	}
}
