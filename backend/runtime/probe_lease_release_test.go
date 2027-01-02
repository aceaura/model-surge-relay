package runtime

import (
	"context"
	"testing"
	"time"
)

func TestReleaseHalfOpenProbeClearsLeaseWithoutTouchingHealth(t *testing.T) {
	f := newFixture(t, 3)
	m := f.manager
	ctx := context.Background()
	uid := f.upstream.ID

	// Put upstream into cooldown-expired, failure-count-preserved state (half-open ready).
	_, err := f.store.Pool().Exec(ctx, `INSERT INTO upstream_runtime (upstream_id, consecutive_failures, cooling_until, probe_until, updated_at)
		VALUES ($1, 5, $2, NULL, $3)
		ON CONFLICT (upstream_id) DO UPDATE SET consecutive_failures = 5, cooling_until = $2, probe_until = NULL, updated_at = $3`,
		uid, m.now().Add(-time.Minute), m.now())
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := m.ClaimHalfOpenProbe(ctx, uid)
	if err != nil || !claimed {
		t.Fatalf("first ClaimHalfOpenProbe = %v err=%v, want true", claimed, err)
	}
	// While lease held, another claim must be denied.
	if again, err := m.ClaimHalfOpenProbe(ctx, uid); err != nil || again {
		t.Fatalf("second ClaimHalfOpenProbe before release should be false, got %v err=%v", again, err)
	}

	if err := m.ReleaseHalfOpenProbe(ctx, uid); err != nil {
		t.Fatalf("ReleaseHalfOpenProbe err = %v", err)
	}

	var probeUntil *time.Time
	if err := f.store.Pool().QueryRow(ctx, `SELECT probe_until FROM upstream_runtime WHERE upstream_id = $1`, uid).Scan(&probeUntil); err != nil {
		t.Fatal(err)
	}
	if probeUntil != nil {
		t.Fatalf("PG probe_until not cleared after ReleaseHalfOpenProbe: %v", *probeUntil)
	}
	states, err := m.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st := states[uid]
	if st.ConsecutiveFailures != 5 {
		t.Fatalf("ReleaseHalfOpenProbe must not reset consecutive_failures: got %d want 5", st.ConsecutiveFailures)
	}
	if st.CoolingUntil != nil && st.CoolingUntil.After(m.now()) {
		t.Fatalf("upstream still excluded by CoolingUntil after neutral release: %v", st.CoolingUntil)
	}
	if again, err := m.ClaimHalfOpenProbe(ctx, uid); err != nil || !again {
		t.Fatalf("probe must be immediately re-claimable after neutral release, got %v err=%v", again, err)
	}
}
