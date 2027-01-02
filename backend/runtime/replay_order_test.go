package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestOnlineWriteAfterOutageReplaysOlderBacklogBeforeNewOp(t *testing.T) {
	f := newFixture(t, 1)
	ctx := context.Background()
	up := createUpstream(t, f.store, "replay-order", true)
	id := up.ID

	m := New(f.store, 1, time.Minute)
	// Outage: an older success at t1 is queued locally and NOT written to PG.
	m.Store = nil
	t1 := time.Now().UTC().Add(-10 * time.Second)
	if _, err := m.runWriteOp(ctx, id, localOp{
		kind: opSuccess, at: t1, usage: domain.Usage{InputTokens: 5, OutputTokens: 3, RequestCount: 1},
	}); err != nil {
		t.Fatal(err)
	}

	// PG recovers (circuit closed on f.store): a newer failure at t2 must end up
	// applied AFTER the older t1 success, so t2's cooldown survives replay.
	m.Store = f.store
	t2 := t1.Add(5 * time.Second)
	cooling, err := m.runWriteOp(ctx, id, localOp{
		kind: opFailure, at: t2, responded: true, reason: CooldownReasonUpstream5xx,
		usage: domain.Usage{InputTokens: 2, OutputTokens: 1, RequestCount: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if cooling == nil {
		t.Fatal("threshold=1 failure at t2 must return non-nil cooling deadline")
	}

	pg, err := m.readRuntimePG(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st := pg[id]
	if st.CoolingUntil == nil || !st.CoolingUntil.After(time.Now()) {
		t.Fatalf("older queued t1 success overwrote newer t2 failure cooldown in PG after replay: %+v", st)
	}
	if st.ConsecutiveFailures != 1 {
		t.Fatalf("ConsecutiveFailures after replay must be 1 (t1 success then t2 failure), got %d", st.ConsecutiveFailures)
	}
	if st.Usage.RequestCount != 2 {
		t.Fatalf("both ops must be committed once in PG, RequestCount=%d", st.Usage.RequestCount)
	}
	m.localMu.Lock()
	leftover := len(m.unflushed[id])
	m.localMu.Unlock()
	if leftover != 0 {
		t.Fatalf("backlog must be fully drained, leftover=%d", leftover)
	}
}
