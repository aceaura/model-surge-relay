package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestUnflushedReplaySkipsUpstreamDeletedWhileOfflineAndContinuesOthers(t *testing.T) {
	f := newFixture(t, 3)
	ctx := context.Background()
	gone := createUpstream(t, f.store, "wal-gone", true)
	alive := createUpstream(t, f.store, "wal-alive", true)

	m := New(f.store, 3, time.Minute)
	m.localMu.Lock()
	m.initLocalLocked()
	now := time.Now().UTC()
	m.unflushed[gone.ID] = []localOp{{kind: opFailure, at: now, responded: true, reason: CooldownReasonUpstream5xx}}
	m.unflushedCount.Add(1)
	m.unflushed[alive.ID] = []localOp{{
		kind: opFailure, at: now, responded: true, reason: CooldownReasonUpstream5xx,
		usage: domain.Usage{InputTokens: 9, OutputTokens: 4, RequestCount: 1},
	}}
	m.unflushedCount.Add(1)
	m.localMu.Unlock()

	// Upstream deleted while instance offline (direct store delete without runtime notification).
	if err := f.store.DeleteUpstream(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}

	if ok := m.flushUnflushed(ctx); !ok {
		t.Fatal("flushUnflushed returned false on deleted upstream WAL batch (poisoned queue)")
	}
	if m.Store.PGCircuitOpen() {
		t.Fatal("deleted upstream WAL FK failure opened global PG circuit breaker")
	}
	m.localMu.Lock()
	_, goneLeft := m.unflushed[gone.ID]
	aliveLeft := len(m.unflushed[alive.ID])
	m.localMu.Unlock()
	if goneLeft || aliveLeft != 0 {
		t.Fatalf("queues must be fully drained after replay: goneLeft=%v aliveLeft=%d", goneLeft, aliveLeft)
	}

	// Alive upstream's replayed failure usage and failure count must be committed in PG.
	pgStates, err := m.readRuntimePG(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st := pgStates[alive.ID]
	if st.ConsecutiveFailures != 1 || st.Usage.InputTokens != 9 {
		t.Fatalf("alive upstream WAL op not committed after skipping deleted upstream: %+v", st)
	}
}
