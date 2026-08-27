package worker

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"github.com/persend/persend/internal/breaker"
	"github.com/persend/persend/internal/retry"
	"github.com/persend/persend/internal/store"
)

// RetryPolicy schedules River retries with the ADR-0004 backoff-plus-full-
// jitter schedule. Scale shrinks delays for integration tests (1.0 = real
// schedule).
type RetryPolicy struct {
	Scale float64
}

// NextRetry implements river.ClientRetryPolicy.
func (p *RetryPolicy) NextRetry(job *rivertype.JobRow) time.Time {
	d := retry.NextDelay(job.Attempt)
	if p.Scale > 0 && p.Scale != 1 {
		d = time.Duration(float64(d) * p.Scale)
	}
	return time.Now().Add(d)
}

// Config tunes the delivery pipeline. Zero values fall back to production
// defaults; integration tests override the timings.
type Config struct {
	MaxAttempts       int            // total delivery attempts before exhaustion
	MaxWorkers        int            // concurrent delivery workers
	RetryScale        float64        // multiplier on retry delays (tests)
	Breaker           breaker.Config // circuit-breaker thresholds
	LockSnoozeMin     time.Duration  // backoff when the endpoint lock is busy
	LockSnoozeJitter  time.Duration  // extra random backoff on lock contention
	FetchPollInterval time.Duration  // River poll interval (tests shrink it)
	JobTimeout        time.Duration  // per-job context timeout (0 = River default)
	RescueStuckAfter  time.Duration  // rescue 'running' jobs orphaned by a crash (0 = 1h default)
	InsertOnly        bool           // build a client that can enqueue but not work jobs
}

func (c Config) withDefaults() Config {
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = retry.MaxAttempts
	}
	if c.MaxWorkers <= 0 {
		c.MaxWorkers = 10
	}
	if c.RetryScale <= 0 {
		c.RetryScale = 1
	}
	if c.Breaker.Threshold <= 0 {
		c.Breaker = breaker.DefaultConfig()
	}
	if c.LockSnoozeMin <= 0 {
		c.LockSnoozeMin = 5 * time.Second
	}
	if c.LockSnoozeJitter <= 0 {
		c.LockSnoozeJitter = 10 * time.Second
	}
	return c
}

// NewRiverClient builds the River client used both to enqueue (InsertTx from
// the ingest path) and, unless cfg.InsertOnly, to work delivery jobs.
func NewRiverClient(pool *pgxpool.Pool, st *store.Store, logger *slog.Logger, cfg Config) (*river.Client[pgx.Tx], error) {
	cfg = cfg.withDefaults()

	rc := &river.Config{
		Logger:               logger,
		MaxAttempts:          cfg.MaxAttempts,
		RetryPolicy:          &RetryPolicy{Scale: cfg.RetryScale},
		FetchPollInterval:    cfg.FetchPollInterval,
		JobTimeout:           cfg.JobTimeout,
		RescueStuckJobsAfter: cfg.RescueStuckAfter,
	}
	if !cfg.InsertOnly {
		workers := river.NewWorkers()
		river.AddWorker(workers, &DeliveryWorker{
			Store:            st,
			Client:           NewHTTPClient(),
			Breaker:          cfg.Breaker,
			Logger:           logger,
			LockSnoozeMin:    cfg.LockSnoozeMin,
			LockSnoozeJitter: cfg.LockSnoozeJitter,
		})
		rc.Queues = map[string]river.QueueConfig{
			QueueDelivery: {MaxWorkers: cfg.MaxWorkers},
		}
		rc.Workers = workers
	}

	client, err := river.NewClient(riverpgxv5.New(pool), rc)
	if err != nil {
		return nil, fmt.Errorf("river client: %w", err)
	}
	return client, nil
}
