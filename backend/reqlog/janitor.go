package reqlog

import (
	"context"
	"log/slog"
	"time"
)

const (
	DefaultJanitorInitialDelay = time.Minute
	DefaultJanitorInterval     = time.Hour
	DefaultRetentionDays       = 7
)

type JanitorOptions struct {
	InitialDelay time.Duration
	Interval     time.Duration
	BatchSize    int
	Now          func() time.Time
	After        func(time.Duration) <-chan time.Time
}

type retentionRepo interface {
	DeleteBefore(context.Context, time.Time, int) (int64, error)
}

type Janitor struct {
	repo      retentionRepo
	logger    *slog.Logger
	retention func() int
	opts      JanitorOptions
}

func NewJanitor(repo *Repo, logger *slog.Logger, retention func() int, opts JanitorOptions) *Janitor {
	return newJanitor(repo, logger, retention, opts)
}

func newJanitor(repo retentionRepo, logger *slog.Logger, retention func() int, opts JanitorOptions) *Janitor {
	if opts.InitialDelay <= 0 {
		opts.InitialDelay = DefaultJanitorInitialDelay
	}
	if opts.Interval <= 0 {
		opts.Interval = DefaultJanitorInterval
	}
	if opts.BatchSize <= 0 || opts.BatchSize > MaxDeleteBatch {
		opts.BatchSize = MaxDeleteBatch
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.After == nil {
		opts.After = time.After
	}
	if retention == nil {
		retention = func() int { return DefaultRetentionDays }
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Janitor{repo: repo, logger: logger, retention: retention, opts: opts}
}

// Run performs its first cleanup after one minute, then once per hour by
// default. Cancellation is observed while waiting and while deleting batches.
func (j *Janitor) Run(ctx context.Context) {
	timer := j.opts.After(j.opts.InitialDelay)
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer:
			if err := j.Cleanup(ctx); err != nil && ctx.Err() == nil {
				j.logger.Warn("request log retention cleanup failed", "component", "misc", "error", err)
			}
			if ctx.Err() != nil {
				return
			}
			timer = j.opts.After(j.opts.Interval)
		}
	}
}

// Cleanup reads the current retention for every invocation and drains all
// eligible rows in bounded batches.
func (j *Janitor) Cleanup(ctx context.Context) error {
	days := j.retention()
	if days <= 0 {
		days = DefaultRetentionDays
	}
	if days > 90 {
		days = 90
	}
	cutoff := j.opts.Now().AddDate(0, 0, -days)
	for {
		deleted, err := j.repo.DeleteBefore(ctx, cutoff, j.opts.BatchSize)
		if err != nil {
			return err
		}
		if deleted < int64(j.opts.BatchSize) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}
