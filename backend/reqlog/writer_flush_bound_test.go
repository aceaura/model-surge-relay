package reqlog

import (
	"bytes"
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// stallOnceRepo 的第一次写库只在 ctx 结束时返回，模拟 PG 黑洞（连接已建立、查询
// 发出去但永不回应，DSN 未设 statement_timeout）。之后的写库正常成功，用来验证
// 循环在放弃卡住的那一批之后还能继续工作。
type stallOnceRepo struct {
	mu      sync.Mutex
	batches [][]RequestLog
	stalled bool
}

func (r *stallOnceRepo) writeBatch(ctx context.Context, logs []RequestLog) error {
	r.mu.Lock()
	first := !r.stalled
	r.stalled = true
	if !first {
		r.batches = append(r.batches, append([]RequestLog(nil), logs...))
	}
	r.mu.Unlock()
	if first {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (r *stallOnceRepo) written() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, b := range r.batches {
		n += len(b)
	}
	return n
}

// 周期 flush 用的是无期限的 runCtx：PG 黑洞时 CopyFrom 永不返回，单线程写入循环
// 被永久占住，队列填满后所有后续日志都被丢弃，Drain/清空日志也一起挂死。数据面
// 其余路径都有 1.2s/1.5s 有界上下文，日志写入不能是唯一例外。
func TestWriterStalledFlushDoesNotWedgeLoop(t *testing.T) {
	repo := &stallOnceRepo{}
	var logs bytes.Buffer
	writer := newWriter(repo, slog.New(slog.NewTextHandler(&logs, nil)), WriterOptions{
		BatchSize: 1, FlushInterval: 10 * time.Millisecond,
	})
	runCtx, cancelRun := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancelRun()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = writer.Close(ctx)
	})
	go writer.Run(runCtx)

	if !writer.Enqueue(testRequest("stalled")) {
		t.Fatal("enqueue stalled failed")
	}
	// 卡住的那一批必须在有界时间内放弃并计入失败批次（默认 5s 上限，留足余量）。
	deadline := time.Now().Add(8 * time.Second)
	for writer.Stats().FailedBatches == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if writer.Stats().FailedBatches == 0 {
		t.Fatal("stalled flush never gave up: the writer loop is wedged and every later log is dropped")
	}

	// 循环必须还活着：后续条目照常落库，而不是永远堆在队列里。
	for _, id := range []string{"after-1", "after-2"} {
		if !writer.Enqueue(testRequest(id)) {
			t.Fatalf("enqueue %s failed", id)
		}
	}
	deadline = time.Now().Add(3 * time.Second)
	for repo.written() != 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := repo.written(); got != 2 {
		t.Fatalf("writer loop did not recover after the stalled flush: written=%d, want 2", got)
	}
	if stats := writer.Stats(); stats.Dropped != 0 {
		t.Fatalf("no log may be dropped while the queue has room: dropped=%d", stats.Dropped)
	}
}

// Drain 触发的写库同样必须有界：否则清空日志会跟着 PG 黑洞一起挂死，而且循环
// 被永久占住之后，后续所有日志都进不了库。
func TestDrainStalledFlushDoesNotWedgeLoop(t *testing.T) {
	repo := &stallOnceRepo{}
	var logs bytes.Buffer
	writer := newWriter(repo, slog.New(slog.NewTextHandler(&logs, nil)), WriterOptions{
		BatchSize: 10, FlushInterval: time.Hour,
	})
	runCtx, cancelRun := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancelRun()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = writer.Close(ctx)
	})
	go writer.Run(runCtx)

	for _, id := range []string{"d-1", "d-2", "d-3"} {
		if !writer.Enqueue(testRequest(id)) {
			t.Fatalf("enqueue %s failed", id)
		}
	}
	waitQueuePulled(t, writer)

	drained := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
		defer cancel()
		drained <- writer.Drain(ctx)
	}()
	select {
	case err := <-drained:
		if err != nil {
			t.Fatalf("Drain: %v", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("Drain never returned: the flush it triggered has no deadline")
	}
	if writer.Stats().FailedBatches == 0 {
		t.Fatal("the stalled drain flush must be abandoned and counted as a failed batch")
	}

	for _, id := range []string{"d-4", "d-5"} {
		if !writer.Enqueue(testRequest(id)) {
			t.Fatalf("enqueue %s failed", id)
		}
	}
	waitQueuePulled(t, writer)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := writer.Drain(ctx); err != nil {
		t.Fatalf("second Drain: %v", err)
	}
	if got := repo.written(); got != 2 {
		t.Fatalf("writer loop did not recover after the stalled drain flush: written=%d, want 2", got)
	}
}
