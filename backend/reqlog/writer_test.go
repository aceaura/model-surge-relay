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

type fakeBatchRepo struct {
	mu      sync.Mutex
	batches [][]RequestLog
	errors  []error
	calls   chan []RequestLog
	block   bool
}

func newFakeBatchRepo() *fakeBatchRepo {
	return &fakeBatchRepo{calls: make(chan []RequestLog, 32)}
}

func (r *fakeBatchRepo) writeBatch(ctx context.Context, logs []RequestLog) error {
	copied := append([]RequestLog(nil), logs...)
	if r.block {
		<-ctx.Done()
		return ctx.Err()
	}
	r.mu.Lock()
	r.batches = append(r.batches, copied)
	var err error
	if len(r.errors) > 0 {
		err = r.errors[0]
		r.errors = r.errors[1:]
	}
	r.mu.Unlock()
	r.calls <- copied
	return err
}

func testRequest(id string) RequestLog {
	return RequestLog{RequestID: id, Source: "gateway", Protocol: "openai_chat", Status: 200,
		StatusClass: StatusSuccess, Trace: []byte(`{"schema":1}`)}
}

func startTestWriter(t *testing.T, repo *fakeBatchRepo, opts WriterOptions) *Writer {
	t.Helper()
	writer := newWriter(repo, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), opts)
	go writer.Run(context.Background())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = writer.Close(ctx)
	})
	return writer
}

func receiveBatch(t *testing.T, repo *fakeBatchRepo) []RequestLog {
	t.Helper()
	select {
	case batch := <-repo.calls:
		return batch
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for batch")
		return nil
	}
}

func TestWriterQueueFullDropsAndThrottlesWarnings(t *testing.T) {
	t.Parallel()
	repo := newFakeBatchRepo()
	var logs bytes.Buffer
	now := time.Unix(0, 0)
	writer := newWriter(repo, slog.New(slog.NewTextHandler(&logs, nil)), WriterOptions{
		QueueCapacity: 1, BatchSize: 10, FlushInterval: time.Hour, Now: func() time.Time { return now },
	})
	if !writer.Enqueue(testRequest("one")) || writer.Enqueue(testRequest("two")) {
		t.Fatal("second enqueue should have been dropped")
	}
	now = now.Add(30 * time.Second)
	writer.Enqueue(testRequest("three"))
	now = now.Add(31 * time.Second)
	writer.Enqueue(testRequest("four"))
	if got := writer.Stats(); got.Queued != 1 || got.Dropped != 3 {
		t.Fatalf("stats = %#v", got)
	}
	if count := strings.Count(logs.String(), "queue full"); count != 2 {
		t.Fatalf("drop warning count = %d, logs = %s", count, logs.String())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := writer.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if got := writer.Stats(); got.Written != 1 || got.Queued != 0 {
		t.Fatalf("stats after Close = %#v", got)
	}
}

func TestWriterBatchThreshold(t *testing.T) {
	t.Parallel()
	repo := newFakeBatchRepo()
	writer := startTestWriter(t, repo, WriterOptions{BatchSize: 2, FlushInterval: time.Hour})
	writer.Enqueue(testRequest("one"))
	select {
	case <-repo.calls:
		t.Fatal("flushed before batch threshold")
	default:
	}
	writer.Enqueue(testRequest("two"))
	batch := receiveBatch(t, repo)
	if len(batch) != 2 || batch[0].RequestID != "one" || batch[1].RequestID != "two" {
		t.Fatalf("batch = %#v", batch)
	}
}

func TestWriterTimerFlush(t *testing.T) {
	t.Parallel()
	repo := newFakeBatchRepo()
	writer := startTestWriter(t, repo, WriterOptions{BatchSize: 10, FlushInterval: 20 * time.Millisecond})
	writer.Enqueue(testRequest("one"))
	if batch := receiveBatch(t, repo); len(batch) != 1 {
		t.Fatalf("batch length = %d", len(batch))
	}
}

func TestWriterFailedBatchDoesNotStopWorker(t *testing.T) {
	t.Parallel()
	repo := newFakeBatchRepo()
	repo.errors = []error{errors.New("database unavailable"), nil}
	writer := startTestWriter(t, repo, WriterOptions{BatchSize: 1, FlushInterval: time.Hour})
	writer.Enqueue(testRequest("one"))
	receiveBatch(t, repo)
	writer.Enqueue(testRequest("two"))
	receiveBatch(t, repo)
	deadline := time.Now().Add(time.Second)
	for {
		stats := writer.Stats()
		if stats.FailedBatches == 1 && stats.Written == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stats = %#v", stats)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestWriterCloseFlushesAndRejectsNewEntries(t *testing.T) {
	t.Parallel()
	repo := newFakeBatchRepo()
	writer := newWriter(repo, nil, WriterOptions{QueueCapacity: 4, BatchSize: 2, FlushInterval: time.Hour})
	writer.Enqueue(testRequest("one"))
	writer.Enqueue(testRequest("two"))
	writer.Enqueue(testRequest("three"))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := writer.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if writer.Enqueue(testRequest("late")) {
		t.Fatal("Enqueue succeeded after Close")
	}
	stats := writer.Stats()
	if stats.Written != 3 || stats.Queued != 0 {
		t.Fatalf("stats = %#v", stats)
	}
}

func TestWriterCloseTimeout(t *testing.T) {
	t.Parallel()
	repo := newFakeBatchRepo()
	repo.block = true
	var logs bytes.Buffer
	writer := newWriter(repo, slog.New(slog.NewTextHandler(&logs, nil)), WriterOptions{BatchSize: 1, FlushInterval: time.Hour})
	go writer.Run(context.Background())
	writer.Enqueue(testRequest("one"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := writer.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close error = %v", err)
	}
	select {
	case <-writer.done:
	case <-time.After(time.Second):
		t.Fatal("worker did not exit after Close context cancellation")
	}
	if !strings.Contains(logs.String(), "close timed out") {
		t.Fatalf("logs = %s", logs.String())
	}
}
