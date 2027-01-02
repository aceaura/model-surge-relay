package runtime

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/store"
)

func TestWindowFlushTickerStopsOnCloseAndDoesNotRestart(t *testing.T) {
	dsn := os.Getenv("TEST_PG_DSN")
	if dsn == "" {
		t.Skip("TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st2, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	m := New(st2, 3, time.Minute)

	// Non-empty pending bucket that can never flush once pool closed keeps ticker spinning.
	m.addPendingWindows("up-ticker-close-test", time.Now(), domain.Usage{InputTokens: 10}, 1)
	_ = st2.Close()
	time.Sleep(600 * time.Millisecond) // allow multiple failing ticks so ticker is definitely looping

	m.winMu.Lock()
	spinningBefore := m.winTickerRunning
	m.winMu.Unlock()
	if !spinningBefore {
		t.Fatal("expected window ticker to still be running while pending windows cannot drain")
	}

	done := make(chan struct{})
	go func() { m.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Manager.Close() hung instead of stopping window flush ticker promptly")
	}

	m.winMu.Lock()
	runningAfter := m.winTickerRunning
	m.winMu.Unlock()
	if runningAfter {
		t.Fatal("window flush ticker still running after Manager.Close() returned")
	}

	// Late increments after Close must never restart a background ticker.
	m.addPendingWindows("up-ticker-close-test", time.Now(), domain.Usage{InputTokens: 5}, 1)
	time.Sleep(400 * time.Millisecond)
	m.winMu.Lock()
	runningAfterLateAdd := m.winTickerRunning
	m.winMu.Unlock()
	if runningAfterLateAdd {
		t.Fatal("window ticker restarted by addPendingWindows after Manager.Close()")
	}
}
