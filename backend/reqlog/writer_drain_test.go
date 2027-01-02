package reqlog

import (
	"bytes"
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// gateBatchRepo 让第一次写库停在闸门上，以便确定性地把后续条目留在队列里（循环
// 正卡在 flush 中，来不及把它们收进本地 batch）。
type gateBatchRepo struct {
	mu      sync.Mutex
	batches [][]RequestLog
	gated   bool
	first   chan struct{}
	release chan struct{}
}

func (r *gateBatchRepo) writeBatch(ctx context.Context, logs []RequestLog) error {
	r.mu.Lock()
	r.batches = append(r.batches, append([]RequestLog(nil), logs...))
	first := !r.gated
	r.gated = true
	r.mu.Unlock()
	if first {
		close(r.first)
		select {
		case <-r.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func fakeTotal(repo *fakeBatchRepo) int {
	repo.mu.Lock()
	defer repo.mu.Unlock()
	n := 0
	for _, b := range repo.batches {
		n += len(b)
	}
	return n
}

func (r *gateBatchRepo) total() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, b := range r.batches {
		n += len(b)
	}
	return n
}

func drainTestWriter(t *testing.T, repo batchRepository, opts WriterOptions) *Writer {
	t.Helper()
	writer := newWriter(repo, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), opts)
	go writer.Run(context.Background())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = writer.Close(ctx)
	})
	return writer
}

func waitQueuePulled(t *testing.T, w *Writer) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for len(w.ch) != 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if len(w.ch) != 0 {
		t.Fatal("writer loop did not pull queued items into its local batch")
	}
}

// 循环会把队列条目立刻收进私有 batch，按 flush 周期才落库。Drain 必须与循环同步
// 排空：只在调用方 goroutine 里读 w.ch 会漏掉 batch 里那部分，清空日志后它们仍会
// 被周期 flush 写回。FlushInterval 设为一小时，确保落库只可能由 Drain 触发。
func TestDrainFlushesLocalBatchSynchronously(t *testing.T) {
	repo := newFakeBatchRepo()
	writer := drainTestWriter(t, repo, WriterOptions{BatchSize: 10, FlushInterval: time.Hour})
	for i := 0; i < 3; i++ {
		if !writer.Enqueue(testRequest(string(rune('a' + i)))) {
			t.Fatalf("enqueue %d failed", i)
		}
	}
	waitQueuePulled(t, writer)
	if got := writer.Stats().Written; got != 0 {
		t.Fatalf("nothing may be flushed before Drain: written=%d", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := writer.Drain(ctx); err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if got := fakeTotal(repo); got != 3 {
		t.Fatalf("Drain must flush the loop's local batch: written=%d, want 3", got)
	}
	if stats := writer.Stats(); stats.Written != 3 || stats.Dropped != 0 {
		t.Fatalf("drain must write, not drop: written=%d dropped=%d", stats.Written, stats.Dropped)
	}
}

// 队列里还没被循环收走的条目同样必须排空，否则它们在 Drain 返回之后才落库。
func TestDrainFlushesEntriesStillQueued(t *testing.T) {
	repo := &gateBatchRepo{first: make(chan struct{}), release: make(chan struct{})}
	writer := drainTestWriter(t, repo, WriterOptions{BatchSize: 1, FlushInterval: time.Hour})
	if !writer.Enqueue(testRequest("a")) {
		t.Fatal("enqueue a failed")
	}
	select {
	case <-repo.first:
	case <-time.After(2 * time.Second):
		t.Fatal("writer loop never reached the gated flush")
	}
	for _, id := range []string{"b", "c"} {
		if !writer.Enqueue(testRequest(id)) {
			t.Fatalf("enqueue %s failed", id)
		}
	}
	if len(writer.ch) != 2 {
		t.Fatalf("fixture must leave entries in the channel: queued=%d", len(writer.ch))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	drained := make(chan error, 1)
	go func() { drained <- writer.Drain(ctx) }()
	close(repo.release)
	select {
	case err := <-drained:
		if err != nil {
			t.Fatalf("Drain: %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("Drain did not return after the loop was released")
	}
	if got := repo.total(); got != 3 {
		t.Fatalf("Drain must flush queued entries too: written=%d, want 3", got)
	}
	if len(writer.ch) != 0 {
		t.Fatalf("Drain returned with entries still queued: %d", len(writer.ch))
	}
}

// 循环没在跑时 Drain 退化为直接排空队列，同样不能丢条目。
func TestDrainWithoutRunLoopFlushesQueue(t *testing.T) {
	repo := newFakeBatchRepo()
	writer := newWriter(repo, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), WriterOptions{
		BatchSize: 10, FlushInterval: time.Hour,
	})
	for i := 0; i < 3; i++ {
		if !writer.Enqueue(testRequest(string(rune('a' + i)))) {
			t.Fatalf("enqueue %d failed", i)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := writer.Drain(ctx); err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if got := fakeTotal(repo); got != 3 {
		t.Fatalf("Drain without a run loop must flush the queue: written=%d, want 3", got)
	}
	if len(writer.ch) != 0 {
		t.Fatalf("queue not emptied: %d", len(writer.ch))
	}
}

// ctx 已取消时立刻返回，不触碰队列：调用方据此放弃清空，日志得以保留。
func TestDrainHonorsCancelledContext(t *testing.T) {
	repo := newFakeBatchRepo()
	writer := drainTestWriter(t, repo, WriterOptions{BatchSize: 10, FlushInterval: time.Hour})
	if !writer.Enqueue(testRequest("a")) {
		t.Fatal("enqueue failed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := writer.Drain(ctx); err == nil {
		t.Fatal("Drain with a cancelled context must report the context error")
	}
	if got := fakeTotal(repo); got != 0 {
		t.Fatalf("cancelled Drain must not write: %d", got)
	}
}
