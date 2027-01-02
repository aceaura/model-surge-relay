package runtime

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestFinishWindowTickerIfIdleAtomicWithConcurrentAdd(t *testing.T) {
	f := newFixture(t, 100)
	m := f.manager
	uid := f.upstream.ID

	// Reset state.
	m.winMu.Lock()
	m.pendingWindows = nil
	m.winTickerRunning = true
	m.winClosed = false
	m.winMu.Unlock()

	var stopProd atomic.Bool
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stopProd.Load() {
				m.addPendingWindows(uid, time.Now(), domain.Usage{InputTokens: 1}, 1)
			}
		}()
	}

	// Repeatedly exercise idle-exit vs non-idle-exit transitions under contention.
	for i := 0; i < 200; i++ {
		m.winMu.Lock()
		for k := range m.pendingWindows {
			delete(m.pendingWindows, k)
		}
		m.winTickerRunning = true
		m.winMu.Unlock()

		m.finishWindowTickerIfIdle()
	}
	stopProd.Store(true)
	wg.Wait()

	// Direct invariant checks without concurrent producers:
	m.winMu.Lock()
	m.pendingWindows = nil
	m.winTickerRunning = true
	m.winMu.Unlock()
	if !m.finishWindowTickerIfIdle() {
		t.Fatal("expected idle exit on empty pendingWindows")
	}
	m.winMu.Lock()
	runningAfterEmpty := m.winTickerRunning
	m.winMu.Unlock()
	if runningAfterEmpty {
		t.Fatal("winTickerRunning still true after idle exit -> new add would skip starting ticker")
	}

	// Non-empty map must NOT exit and must keep running=true.
	m.addPendingWindows(uid, time.Now(), domain.Usage{InputTokens: 5}, 1)
	m.winMu.Lock()
	m.winTickerRunning = true
	m.winMu.Unlock()
	if m.finishWindowTickerIfIdle() {
		t.Fatal("must not exit ticker while pendingWindows non-empty")
	}
	m.winMu.Lock()
	runningAfterNonEmpty := m.winTickerRunning
	m.winMu.Unlock()
	if !runningAfterNonEmpty {
		t.Fatal("winTickerRunning must stay true when ticker continues running")
	}
	m.winTickerStop = nil
	m.winTickerDone = nil
	m.winTickerRunning = false
}
