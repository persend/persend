package breaker

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC)

func TestClosedTripsAtThreshold(t *testing.T) {
	cfg := DefaultConfig()
	s := State{Status: Closed}

	for i := 1; i <= 4; i++ {
		s = cfg.Record(s, false, t0)
		if s.Status != Closed {
			t.Fatalf("after %d fails status = %s, want closed", i, s.Status)
		}
		if s.ConsecutiveFails != i {
			t.Fatalf("fails = %d, want %d", s.ConsecutiveFails, i)
		}
	}

	s = cfg.Record(s, false, t0) // 5th consecutive fail
	if s.Status != Open {
		t.Fatalf("after 5 fails status = %s, want open", s.Status)
	}
	if s.OpenedAt == nil || !s.OpenedAt.Equal(t0) {
		t.Fatalf("OpenedAt = %v, want %v", s.OpenedAt, t0)
	}
}

func TestOpenSkipsUntilCooldownThenProbes(t *testing.T) {
	cfg := DefaultConfig()
	opened := t0
	s := State{Status: Open, OpenedAt: &opened, ConsecutiveFails: 5}

	d := cfg.Decide(s, t0.Add(10*time.Second))
	if d.Action != Skip {
		t.Fatalf("inside cooldown: action = %v, want Skip", d.Action)
	}
	if want := t0.Add(30 * time.Second); !d.Until.Equal(want) {
		t.Fatalf("Skip.Until = %v, want %v", d.Until, want)
	}

	d = cfg.Decide(s, t0.Add(31*time.Second))
	if d.Action != Probe {
		t.Fatalf("after cooldown: action = %v, want Probe", d.Action)
	}
}

func TestHalfOpenProbeSuccessCloses(t *testing.T) {
	cfg := DefaultConfig()
	opened := t0
	s := Probing(State{Status: Open, OpenedAt: &opened, ConsecutiveFails: 5})
	if s.Status != HalfOpen {
		t.Fatalf("Probing status = %s, want half_open", s.Status)
	}

	s = cfg.Record(s, true, t0.Add(time.Minute))
	if s.Status != Closed || s.ConsecutiveFails != 0 || s.OpenedAt != nil {
		t.Fatalf("probe success: state = %+v, want closed/0/nil", s)
	}
}

func TestHalfOpenProbeFailReopensWithDoubledCooldown(t *testing.T) {
	cfg := DefaultConfig()
	opened := t0
	s := Probing(State{Status: Open, OpenedAt: &opened, ConsecutiveFails: 5})

	now := t0.Add(31 * time.Second)
	s = cfg.Record(s, false, now)
	if s.Status != Open {
		t.Fatalf("probe fail: status = %s, want open", s.Status)
	}
	if s.ConsecutiveFails != 6 {
		t.Fatalf("probe fail: fails = %d, want 6", s.ConsecutiveFails)
	}
	if !s.OpenedAt.Equal(now) {
		t.Fatalf("probe fail: OpenedAt = %v, want fresh %v", s.OpenedAt, now)
	}
	if got := cfg.Cooldown(s.ConsecutiveFails); got != 60*time.Second {
		t.Fatalf("re-trip cooldown = %v, want 60s (doubled)", got)
	}
}

func TestCooldownDoublingAndCap(t *testing.T) {
	cfg := DefaultConfig()
	cases := []struct {
		fails int
		want  time.Duration
	}{
		{5, 30 * time.Second},
		{6, 60 * time.Second},
		{7, 2 * time.Minute},
		{8, 4 * time.Minute},
		{9, 8 * time.Minute},
		{10, 10 * time.Minute},  // capped
		{100, 10 * time.Minute}, // shift overflow guard
	}
	for _, tc := range cases {
		if got := cfg.Cooldown(tc.fails); got != tc.want {
			t.Errorf("Cooldown(%d) = %v, want %v", tc.fails, got, tc.want)
		}
	}
}

func TestDecideClosedAndHalfOpen(t *testing.T) {
	cfg := DefaultConfig()
	if d := cfg.Decide(State{Status: Closed}, t0); d.Action != Attempt {
		t.Errorf("closed: action = %v, want Attempt", d.Action)
	}
	if d := cfg.Decide(State{Status: HalfOpen, ConsecutiveFails: 5}, t0); d.Action != Probe {
		t.Errorf("half_open (crashed probe): action = %v, want Probe", d.Action)
	}
	if d := cfg.Decide(State{Status: Open, ConsecutiveFails: 5}, t0); d.Action != Probe {
		t.Errorf("open with nil OpenedAt: action = %v, want Probe (fail open)", d.Action)
	}
}

func TestSuccessResetsFailStreak(t *testing.T) {
	cfg := DefaultConfig()
	s := State{Status: Closed}
	for i := 0; i < 4; i++ {
		s = cfg.Record(s, false, t0)
	}
	s = cfg.Record(s, true, t0)
	if s.ConsecutiveFails != 0 || s.Status != Closed {
		t.Fatalf("success reset: state = %+v", s)
	}
	// Streak restarts from zero — 4 more fails must not trip.
	for i := 0; i < 4; i++ {
		s = cfg.Record(s, false, t0)
	}
	if s.Status != Closed {
		t.Fatalf("4 fails after reset tripped the breaker: %+v", s)
	}
}
