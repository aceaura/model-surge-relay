package reqlog

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

type deleteResult struct {
	count int64
	err   error
}

type fakeDeleteRepo struct {
	mu      sync.Mutex
	results []deleteResult
	cutoffs []time.Time
	batches []int
	calls   chan struct{}
}

func (r *fakeDeleteRepo) DeleteBefore(_ context.Context, cutoff time.Time, batch int) (int64, error) {
	r.mu.Lock()
	r.cutoffs = append(r.cutoffs, cutoff)
	r.batches = append(r.batches, batch)
	result := deleteResult{}
	if len(r.results) > 0 {
		result = r.results[0]
		r.results = r.results[1:]
	}
	r.mu.Unlock()
	if r.calls != nil {
		r.calls <- struct{}{}
	}
	return result.count, result.err
}

func TestJanitorCleanupBatchesAndCurrentRetention(t *testing.T) {
	t.Parallel()
	repo := &fakeDeleteRepo{results: []deleteResult{{count: 5000}, {count: 5000}, {count: 19}}}
	now := time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
	days := 3
	janitor := newJanitor(repo, nil, func() int { return days }, JanitorOptions{Now: func() time.Time { return now }})
	if err := janitor.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.cutoffs) != 3 {
		t.Fatalf("DeleteBefore calls = %d", len(repo.cutoffs))
	}
	wantCutoff := now.AddDate(0, 0, -3)
	for index, cutoff := range repo.cutoffs {
		if !cutoff.Equal(wantCutoff) || repo.batches[index] != MaxDeleteBatch {
			t.Errorf("call %d cutoff=%s batch=%d", index, cutoff, repo.batches[index])
		}
	}
	days = 1
	repo.results = []deleteResult{{count: 0}}
	if err := janitor.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := repo.cutoffs[len(repo.cutoffs)-1]; !got.Equal(now.AddDate(0, 0, -1)) {
		t.Fatalf("updated retention cutoff = %s", got)
	}
}

func TestJanitorRunDelaysAndRetriesAfterError(t *testing.T) {
	t.Parallel()
	repo := &fakeDeleteRepo{results: []deleteResult{{err: errors.New("temporary")}, {count: 0}}, calls: make(chan struct{}, 2)}
	first := make(chan time.Time, 1)
	second := make(chan time.Time, 1)
	third := make(chan time.Time, 1)
	timers := []chan time.Time{first, second, third}
	durations := make(chan time.Duration, 3)
	var mu sync.Mutex
	after := func(duration time.Duration) <-chan time.Time {
		mu.Lock()
		timer := timers[0]
		timers = timers[1:]
		mu.Unlock()
		durations <- duration
		return timer
	}
	var logs bytes.Buffer
	now := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	janitor := newJanitor(repo, slog.New(slog.NewTextHandler(&logs, nil)), func() int { return 7 }, JanitorOptions{
		InitialDelay: 25 * time.Millisecond, Interval: 2 * time.Second, Now: func() time.Time { return now }, After: after,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { janitor.Run(ctx); close(done) }()
	if got := <-durations; got != 25*time.Millisecond {
		t.Fatalf("initial delay = %s", got)
	}
	first <- now
	select {
	case <-repo.calls:
	case <-time.After(time.Second):
		t.Fatal("first cleanup did not run")
	}
	if got := <-durations; got != 2*time.Second {
		t.Fatalf("interval = %s", got)
	}
	second <- now
	select {
	case <-repo.calls:
	case <-time.After(time.Second):
		t.Fatal("second cleanup did not run")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Janitor did not stop on cancellation")
	}
	if !strings.Contains(logs.String(), "retention cleanup failed") {
		t.Fatalf("missing cleanup warning: %s", logs.String())
	}
}
