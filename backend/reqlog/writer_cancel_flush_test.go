package reqlog

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"
)

func TestWriterRunContextCancelFlushesLocalBatch(t *testing.T) {
	repo := newFakeBatchRepo()
	writer := newWriter(repo, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), WriterOptions{
		BatchSize: 10, FlushInterval: time.Hour,
	})
	runCtx, cancelRun := context.WithCancel(context.Background())
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		writer.Run(runCtx)
	}()

	for i := 0; i < 3; i++ {
		writer.Enqueue(testRequest(string(rune('a' + i))))
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(writer.ch) != 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if len(writer.ch) != 0 {
		t.Fatal("writer loop did not pull queued items into local batch")
	}
	// All 3 items are now inside local batch (below BatchSize=10), none flushed yet.
	cancelRun()
	select {
	case <-runDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not exit after context cancellation")
	}

	closeCtx, cancelClose := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelClose()
	_ = writer.Close(closeCtx)

	repo.mu.Lock()
	total := 0
	for _, b := range repo.batches {
		total += len(b)
	}
	repo.mu.Unlock()
	if total != 3 {
		t.Fatalf("logs flushed after Run ctx cancel = %d, want 3 (local batch dropped on runCtx.Done)", total)
	}
}
