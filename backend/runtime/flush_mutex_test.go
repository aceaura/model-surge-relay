package runtime

import (
	"context"
	"testing"
	"time"
)

func TestResetHealthSerializesUnderFlushMutex(t *testing.T) {
	f := newFixture(t, 3)
	ctx := context.Background()
	id := f.upstream.ID

	f.manager.flushMu.Lock()
	done := make(chan error, 1)
	go func() { done <- f.manager.ResetHealth(ctx, id) }()

	select {
	case err := <-done:
		f.manager.flushMu.Unlock()
		t.Fatalf("ResetHealth completed without acquiring flushMu (err=%v) — can double-flush and drop queued ops concurrently", err)
	case <-time.After(150 * time.Millisecond):
		// Expected: ResetHealth is blocked waiting on flushMu.
	}
	f.manager.flushMu.Unlock()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ResetHealth failed after flushMu release: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ResetHealth hung after flushMu release")
	}
}
