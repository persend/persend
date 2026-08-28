// Package breaker is the per-endpoint circuit breaker (ADR-0005) as a pure
// state machine: no database, no clocks of its own, fully table-testable.
// The worker layer persists State on the endpoint row (cb_state, cb_opened_at,
// consecutive_fails) and enforces single-probe semantics with the per-endpoint
// advisory lock.
package breaker

import "time"

// Endpoint circuit states, stored in endpoints.cb_state.
const (
	Closed   = "closed"
	Open     = "open"
	HalfOpen = "half_open"
)

// Config holds the breaker thresholds. The defaults implement ADR-0005;
// integration tests shrink the cooldowns.
type Config struct {
	Threshold    int           // consecutive fails that trip the breaker
	BaseCooldown time.Duration // first open cooldown
	MaxCooldown  time.Duration // cap for doubled cooldowns
}

// DefaultConfig: trip at 5 consecutive fails, 30s cooldown doubling per
// re-trip, capped at 10m.
func DefaultConfig() Config {
	return Config{Threshold: 5, BaseCooldown: 30 * time.Second, MaxCooldown: 10 * time.Minute}
}

// State mirrors the breaker columns on an endpoint row.
type State struct {
	Status           string
	OpenedAt         *time.Time
	ConsecutiveFails int
}

// Action is what the worker should do with a due delivery job.
type Action int

const (
	// Attempt: circuit closed, deliver normally.
	Attempt Action = iota
	// Probe: cooldown expired — deliver exactly one trial request
	// (single-probe is enforced by the endpoint advisory lock).
	Probe
	// Skip: circuit open, do not attempt; snooze the job until Until.
	// A skip is NOT a delivery attempt — it must not burn retry attempts.
	Skip
)

// Decision is the result of Decide; Until is set only for Skip.
type Decision struct {
	Action Action
	Until  time.Time
}

// Cooldown returns how long the circuit stays open given the current fail
// count: BaseCooldown doubled for every consecutive fail past the trip
// threshold (i.e. per re-trip), capped at MaxCooldown.
func (c Config) Cooldown(consecutiveFails int) time.Duration {
	exp := consecutiveFails - c.Threshold
	if exp < 0 {
		exp = 0
	}
	if exp > 30 { // avoid shift overflow; far beyond MaxCooldown anyway
		exp = 30
	}
	d := c.BaseCooldown << exp
	if d > c.MaxCooldown || d <= 0 {
		d = c.MaxCooldown
	}
	return d
}

// Decide inspects the state at time now and says what to do.
func (c Config) Decide(s State, now time.Time) Decision {
	switch s.Status {
	case Open:
		if s.OpenedAt == nil {
			// Inconsistent row; fail open by probing rather than wedging.
			return Decision{Action: Probe}
		}
		until := s.OpenedAt.Add(c.Cooldown(s.ConsecutiveFails))
		if now.Before(until) {
			return Decision{Action: Skip, Until: until}
		}
		return Decision{Action: Probe}
	case HalfOpen:
		// A previous probe crashed mid-flight (its tx rolled back); the lock
		// holder retries the probe.
		return Decision{Action: Probe}
	default:
		return Decision{Action: Attempt}
	}
}

// Probing marks the state as half-open for the duration of a probe. In-memory
// only on the happy path: the worker's transaction commits the post-probe
// state from Record.
func Probing(s State) State {
	s.Status = HalfOpen
	return s
}

// Record folds a delivery outcome into the state at time now.
// Success closes the circuit and resets fails; a failure increments fails and
// (re-)opens the circuit once the threshold is reached — each re-trip gets a
// fresh OpenedAt, and Cooldown doubles because the fail count kept growing.
func (c Config) Record(s State, success bool, now time.Time) State {
	if success {
		return State{Status: Closed, OpenedAt: nil, ConsecutiveFails: 0}
	}
	s.ConsecutiveFails++
	if s.ConsecutiveFails >= c.Threshold {
		opened := now
		return State{Status: Open, OpenedAt: &opened, ConsecutiveFails: s.ConsecutiveFails}
	}
	return State{Status: Closed, OpenedAt: nil, ConsecutiveFails: s.ConsecutiveFails}
}
