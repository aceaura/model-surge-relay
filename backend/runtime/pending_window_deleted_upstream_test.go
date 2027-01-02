package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestDeletedUpstreamPendingWindowsNeverPoisonFlushOrGlobalCircuit(t *testing.T) {
	f := newFixture(t, 3)
	ctx := context.Background()
	gone := createUpstream(t, f.store, "win-poison-gone", true)

	// Queue pending windows for BOTH a surviving upstream and an upstream to be deleted.
	m := f.manager
	m.addPendingWindows(gone.ID, time.Now(), domain.Usage{InputTokens: 30, OutputTokens: 12, RequestCount: 1}, 1)
	m.addPendingWindows(f.upstream.ID, time.Now(), domain.Usage{InputTokens: 11, OutputTokens: 7, RequestCount: 1}, 1)

	// Delete upstream directly at store layer (even bypassing runtime notification, SQL must skip orphans).
	if err := f.store.DeleteUpstream(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}

	if ok := m.flushPendingWindows(ctx); !ok {
		t.Fatal("flushPendingWindows returned false after upstream deletion (orphan bucket poisoned the whole batch)")
	}
	if m.Store.PGCircuitOpen() {
		t.Fatal("orphan window row FK failure opened the global PG circuit breaker")
	}
	if left := len(m.pendingWindowsSnapshot()); left != 0 {
		t.Fatalf("pendingWindows must be fully drained, left=%d buckets", left)
	}

	// Surviving upstream's window usage must still be persisted to PG (batch was NOT dropped wholesale).
	var inputTokens int64
	err := f.store.Pool().QueryRow(ctx,
		`SELECT input_tokens FROM upstream_usage_windows WHERE upstream_id = $1 AND window_kind = 'minute'`, f.upstream.ID).Scan(&inputTokens)
	if err != nil || inputTokens < 11 {
		t.Fatalf("surviving upstream window usage was lost along with orphan bucket: input=%d err=%v", inputTokens, err)
	}
	// Deleted upstream must not have any window rows inserted.
	var orphanRows int
	if err := f.store.Pool().QueryRow(ctx,
		`SELECT count(*) FROM upstream_usage_windows WHERE upstream_id = $1`, gone.ID).Scan(&orphanRows); err != nil || orphanRows != 0 {
		t.Fatalf("deleted upstream must not have window rows, got %d (err=%v)", orphanRows, err)
	}
}

func TestNoteUpstreamDeletedPurgesBothInMemoryQueues(t *testing.T) {
	f := newFixture(t, 3)
	ctx := context.Background()
	up := createUpstream(t, f.store, "del-purge", true)
	other := createUpstream(t, f.store, "del-other", true)

	m := f.manager
	m.addPendingWindows(up.ID, time.Now(), domain.Usage{InputTokens: 5}, 1)
	m.addPendingWindows(other.ID, time.Now(), domain.Usage{InputTokens: 6}, 1)
	// Enqueue an unflushed op directly for both.
	m.localMu.Lock()
	m.initLocalLocked()
	m.unflushed[up.ID] = []localOp{{kind: opSuccess, at: time.Now()}}
	m.unflushedCount.Add(1)
	m.unflushed[other.ID] = []localOp{{kind: opSuccess, at: time.Now()}}
	m.unflushedCount.Add(1)
	m.localMu.Unlock()

	// NoteUpstreamDeleted on deleted upstream and other left untouched:
	m.NoteUpstreamDeleted(up.ID)

	m.winMu.Lock()
	leftWinUp, leftWinOther := 0, 0
	for k := range m.pendingWindows {
		if k.upstreamID == up.ID {
			leftWinUp++
		}
		if k.upstreamID == other.ID {
			leftWinOther++
		}
	}
	m.winMu.Unlock()
	m.localMu.Lock()
	_, hasUnflushedUp := m.unflushed[up.ID]
	unflushedOther := len(m.unflushed[other.ID])
	m.localMu.Unlock()

	if leftWinUp != 0 || hasUnflushedUp {
		t.Fatalf("NoteUpstreamDeleted did not purge deleted upstream queues: win=%d hasUnflushed=%v", leftWinUp, hasUnflushedUp)
	}
	if leftWinOther == 0 || unflushedOther != 1 {
		t.Fatalf("NoteUpstreamDeleted must not drop OTHER upstream's pending ops/windows: winOther=%d unflushedOther=%d", leftWinOther, unflushedOther)
	}
	_ = ctx
}
