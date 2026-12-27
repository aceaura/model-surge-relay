package runtime

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
)

func TestSuccessEWMASamplesClampAndPerfAnchor(t *testing.T) {
	f := newFixture(t, 100)
	ctx := context.Background()

	// Fresh upstream failure without previous sample starts at 0.2; untouched upstream absent.
	fresh := createUpstream(t, f.store, "fresh-fail", true)
	if _, err := f.manager.RecordCommittedFailure(ctx, fresh.ID, domain.Usage{}, domain.AttemptMetrics{}, nil, false); err != nil {
		t.Fatal(err)
	}
	otherState, err := f.manager.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := otherState[f.upstream.ID]; ok {
		t.Fatal("untouched upstream should not have runtime row before first write")
	}
	freshState := otherState[fresh.ID]
	if freshState.SuccessEWMA == nil || math.Abs(*freshState.SuccessEWMA-0.2) > 1e-12 {
		t.Fatalf("first failure EWMA = %+v, want 0.2", freshState.SuccessEWMA)
	}

	// First full success: sample 1.0 (prev nil -> 1.0), anchor updated, TTFT applied.
	beforeSuccess := f.now
	if err := f.manager.RecordSuccessWithMetrics(ctx, f.upstream.ID, domain.Usage{InputTokens: 10, OutputTokens: 5},
		domain.AttemptMetrics{TTFT: 100 * time.Millisecond, ThroughputTPS: 40, FirstByte: true}); err != nil {
		t.Fatal(err)
	}
	state := f.state(t)
	if state.SuccessEWMA == nil || *state.SuccessEWMA != 1.0 {
		t.Fatalf("first success EWMA = %+v", state.SuccessEWMA)
	}
	if state.PerformanceUpdatedAt == nil || !state.PerformanceUpdatedAt.Equal(beforeSuccess) {
		t.Fatalf("performance anchor = %+v, want %v", state.PerformanceUpdatedAt, beforeSuccess)
	}
	if state.TTFTEWMA == nil || *state.TTFTEWMA != 100*time.Millisecond || state.ThroughputEWMA == nil || *state.ThroughputEWMA != 40 {
		t.Fatalf("success perf samples = %+v", state)
	}

	// Overload failure never updates TTFT/TPS EWMA and moves SuccessEWMA by 0.2 alpha.
	if _, err := f.manager.RecordCommittedFailure(ctx, f.upstream.ID, domain.Usage{InputTokens: 2, OutputTokens: 1},
		domain.AttemptMetrics{RawBytes: 400, ResponseBytes: 200, TTFT: 999 * time.Millisecond, ThroughputTPS: 1, FirstByte: true}, nil, false); err != nil {
		t.Fatal(err)
	}
	state = f.state(t)
	if state.SuccessEWMA == nil || math.Abs(*state.SuccessEWMA-0.8) > 1e-12 {
		t.Fatalf("after failure EWMA = %+v, want 0.8", state.SuccessEWMA)
	}
	if state.ConsecutiveFailures != 1 || state.TTFTEWMA == nil || *state.TTFTEWMA != 100*time.Millisecond ||
		state.ThroughputEWMA == nil || *state.ThroughputEWMA != 40 || state.LatencySamples != 1 || state.ThroughputSamples != 1 {
		t.Fatalf("failure touched perf EWMA or counters: %+v", state)
	}

	// Drive many failures: value clamps at >= 0.01 and never goes below.
	for i := 0; i < 60; i++ {
		if err := f.manager.RecordFailure(ctx, f.upstream.ID, nil, false); err != nil {
			t.Fatal(err)
		}
	}
	state = f.state(t)
	if state.SuccessEWMA == nil || *state.SuccessEWMA != 0.01 {
		t.Fatalf("clamped failure EWMA = %+v, want 0.01", state.SuccessEWMA)
	}

	// Subsequent success recovers via 0.2*1 + 0.8*0.01 = 0.208 and resets cooling/failures.
	if err := f.manager.RecordSuccess(ctx, f.upstream.ID, domain.Usage{InputTokens: 1}); err != nil {
		t.Fatal(err)
	}
	state = f.state(t)
	if state.SuccessEWMA == nil || math.Abs(*state.SuccessEWMA-0.208) > 1e-12 {
		t.Fatalf("recovery success EWMA = %+v, want 0.208", state.SuccessEWMA)
	}
	if state.ConsecutiveFailures != 0 || state.CoolingUntil != nil || state.ProbeUntil != nil {
		t.Fatalf("success did not close circuit: %+v", state)
	}
}

func TestHalfOpenLifecycleAndProbeLease(t *testing.T) {
	f := newFixture(t, 2)
	m := New(f.store, 2, time.Minute)
	m.Now = func() time.Time { return f.now }
	ctx := context.Background()

	states, err := m.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st, ok := states[f.upstream.ID]; ok && st.HalfOpen {
		t.Fatalf("never-cooled upstream marked half-open: %+v", st)
	}

	for i := 0; i < 2; i++ {
		if _, err := m.RecordFailureWithCooldown(ctx, f.upstream.ID, nil, true); err != nil {
			t.Fatal(err)
		}
	}
	states, _ = m.States(ctx)
	st := states[f.upstream.ID]
	if st.HalfOpen || st.CoolingUntil == nil || !st.CoolingUntil.After(f.now) {
		t.Fatalf("actively cooling upstream must have HalfOpen=false: %+v", st)
	}
	if ok, err := m.ClaimHalfOpenProbe(ctx, f.upstream.ID); ok || err != nil {
		t.Fatalf("claim during active cooldown = %v, %v", ok, err)
	}

	// Expire cooldown without recording new writes: half-open.
	f.now = f.now.Add(2 * time.Minute)
	states, _ = m.States(ctx)
	st = states[f.upstream.ID]
	if !st.HalfOpen || st.CoolingUntil == nil || st.CoolingUntil.After(f.now) {
		t.Fatalf("expired cooldown without lease must be HalfOpen=true with past CoolingUntil: %+v", st)
	}

	otherStore := testenv.Open(t)
	other := New(otherStore, 2, time.Minute)
	other.Now = func() time.Time { return f.now }

	ok, err := m.ClaimHalfOpenProbe(ctx, f.upstream.ID)
	if !ok || err != nil {
		t.Fatalf("first probe claim = %v, %v", ok, err)
	}
	if ok2, err := m.ClaimHalfOpenProbe(ctx, f.upstream.ID); ok2 || err != nil {
		t.Fatalf("same-instance duplicate claim = %v, %v", ok2, err)
	}
	if ok3, err := other.ClaimHalfOpenProbe(ctx, f.upstream.ID); ok3 || err != nil {
		t.Fatalf("cross-instance duplicate claim = %v, %v", ok3, err)
	}

	states, _ = m.States(ctx)
	st = states[f.upstream.ID]
	if st.HalfOpen || st.ProbeUntil == nil || st.CoolingUntil == nil || !st.CoolingUntil.Equal(*st.ProbeUntil) || !st.CoolingUntil.After(f.now) {
		t.Fatalf("leased probe must exclude via CoolingUntil=probeUntil and HalfOpen=false: %+v", st)
	}
	views, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		if v.UpstreamID == f.upstream.ID {
			if v.HalfOpen || v.ProbeUntil == nil || v.SuccessRate == nil {
				t.Fatalf("List RuntimeView fields = %+v", v)
			}
		}
	}

	// Lease expires without probe result: becomes HalfOpen again.
	f.now = f.now.Add(HalfOpenProbeLease + time.Second)
	states, _ = m.States(ctx)
	st = states[f.upstream.ID]
	if !st.HalfOpen {
		t.Fatalf("expired probe lease should reopen half-open eligibility: %+v", st)
	}

	// Re-claim then probe failure: immediate full cooldown ignoring threshold (2 -> still checks probe branch).
	ok, err = m.ClaimHalfOpenProbe(ctx, f.upstream.ID)
	if !ok || err != nil {
		t.Fatalf("re-claim after lease expiry failed: %v %v", ok, err)
	}
	coolingUntil, err := m.RecordFailureWithCooldown(ctx, f.upstream.ID, nil, true)
	if err != nil || coolingUntil == nil || !coolingUntil.Equal(f.now.Add(time.Minute)) {
		t.Fatalf("probe failure cooldown = %v, err=%v, want %v", coolingUntil, err, f.now.Add(time.Minute))
	}
	states, _ = m.States(ctx)
	st = states[f.upstream.ID]
	if st.HalfOpen || st.CoolingUntil == nil || !st.CoolingUntil.Equal(f.now.Add(time.Minute)) {
		t.Fatalf("probe failure did not re-cool: %+v", st)
	}
	var probeUntil *time.Time
	if err := f.store.Pool().QueryRow(ctx, `SELECT probe_until FROM upstream_runtime WHERE upstream_id = $1`, f.upstream.ID).Scan(&probeUntil); err != nil {
		t.Fatal(err)
	}
	if probeUntil != nil {
		t.Fatalf("probe failure left probe_until non-null: %v", probeUntil)
	}

	// Close via probe success: full recovery and HalfOpen=false.
	f.now = f.now.Add(2 * time.Minute)
	if ok, err := m.ClaimHalfOpenProbe(ctx, f.upstream.ID); !ok || err != nil {
		t.Fatalf("claim for success probe failed: %v %v", ok, err)
	}
	if err := m.RecordSuccess(ctx, f.upstream.ID, domain.Usage{InputTokens: 3}); err != nil {
		t.Fatal(err)
	}
	states, _ = m.States(ctx)
	st = states[f.upstream.ID]
	if st.HalfOpen || st.CoolingUntil != nil || st.ProbeUntil != nil || st.ConsecutiveFailures != 0 {
		t.Fatalf("probe success did not fully close circuit: %+v", st)
	}
}

func TestProbeFailureIgnoresHighThreshold(t *testing.T) {
	f := newFixture(t, 100)
	m := New(f.store, 100, 45*time.Second)
	m.Now = func() time.Time { return f.now }
	ctx := context.Background()

	// Seed runtime row and force past cooldown to enter half-open.
	if err := m.RecordSuccess(ctx, f.upstream.ID, domain.Usage{InputTokens: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Pool().Exec(ctx, `UPDATE upstream_runtime SET cooling_until = $2, consecutive_failures = 50 WHERE upstream_id = $1`,
		f.upstream.ID, f.now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if ok, err := m.ClaimHalfOpenProbe(ctx, f.upstream.ID); !ok || err != nil {
		t.Fatalf("claim probe = %v, %v", ok, err)
	}
	coolingUntil, err := m.RecordCommittedFailure(ctx, f.upstream.ID, domain.Usage{}, domain.AttemptMetrics{}, nil, false)
	if err != nil || coolingUntil == nil || !coolingUntil.Equal(f.now.Add(45*time.Second)) {
		t.Fatalf("probe committed failure must cool full cooldownDuration: got %v err=%v", coolingUntil, err)
	}
}

func TestPermissionCooldownAndUsageOnly(t *testing.T) {
	f := newFixture(t, 3)
	m := New(f.store, 3, 2*time.Minute)
	m.Now = func() time.Time { return f.now }
	ctx := context.Background()

	// Permission class: threshold max(3,2)=3, duration min(2m,30s)=30s.
	for i, wantCool := range []bool{false, false, true} {
		cu, err := m.RecordCommittedFailure(ctx, f.upstream.ID, domain.Usage{}, domain.AttemptMetrics{}, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		if (cu != nil) != wantCool {
			t.Fatalf("permission failure %d cooldown = %v, want non-nil=%v", i+1, cu, wantCool)
		}
		if wantCool && !cu.Equal(f.now.Add(30*time.Second)) {
			t.Fatalf("permission cooldown duration = %v, want %v", cu, f.now.Add(30*time.Second))
		}
	}

	// Floor 5s and threshold floor 2 on separate manager/upstream.
	low := createUpstream(t, f.store, "perm-low", true)
	mLow := New(f.store, 1, 2*time.Second)
	mLow.Now = func() time.Time { return f.now }
	if cu, err := mLow.RecordFailureClass(ctx, low.ID, domain.Usage{}, domain.AttemptMetrics{}, nil, true, true); err != nil || cu != nil {
		t.Fatalf("first permission failure below threshold 2 should not cool: %v %v", cu, err)
	}
	cu, err := mLow.RecordFailureClass(ctx, low.ID, domain.Usage{}, domain.AttemptMetrics{}, nil, true, true)
	if err != nil || cu == nil || !cu.Equal(f.now.Add(5*time.Second)) {
		t.Fatalf("second permission failure cooldown = %v, want %v", cu, f.now.Add(5*time.Second))
	}

	// Overload class still uses full cooldown duration (90s not capped to 30s).
	overloadUp := createUpstream(t, f.store, "overload", true)
	mOver := New(f.store, 2, 90*time.Second)
	mOver.Now = func() time.Time { return f.now }
	for i := 0; i < 2; i++ {
		if _, err := mOver.RecordFailureClass(ctx, overloadUp.ID, domain.Usage{}, domain.AttemptMetrics{}, nil, false, false); err != nil {
			t.Fatal(err)
		}
	}
	states, err := mOver.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	overState := states[overloadUp.ID]
	if overState.CoolingUntil == nil || !overState.CoolingUntil.Equal(f.now.Add(90*time.Second)) {
		t.Fatalf("overload cooldown = %v, want %v", overState.CoolingUntil, f.now.Add(90*time.Second))
	}

	// RecordUsageOnly: adds tokens/request count without touching health/EWMA/cooldown.
	before := f.state(t)
	beforeWin, err := m.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	beforeWinReq := int64(0)
	if beforeWin[f.upstream.ID].Minute != nil {
		beforeWinReq = beforeWin[f.upstream.ID].Minute.RequestCount
	}
	if err := m.RecordUsageOnly(ctx, f.upstream.ID, domain.Usage{}, domain.AttemptMetrics{RawBytes: 400, ResponseBytes: 200}); err != nil {
		t.Fatal(err)
	}
	after := f.state(t)
	if after.Usage.InputTokens != before.Usage.InputTokens+100 || after.Usage.OutputTokens != before.Usage.OutputTokens+50 ||
		after.Usage.RequestCount != before.Usage.RequestCount+1 {
		t.Fatalf("RecordUsageOnly cumulative usage = %+v, before %+v", after.Usage, before.Usage)
	}
	if after.ConsecutiveFailures != before.ConsecutiveFailures ||
		(after.CoolingUntil == nil) != (before.CoolingUntil == nil) ||
		after.CoolingUntil != nil && !after.CoolingUntil.Equal(*before.CoolingUntil) ||
		math.Abs(*after.SuccessEWMA-*before.SuccessEWMA) > 1e-12 {
		t.Fatalf("RecordUsageOnly changed health: before=%+v after=%+v", before, after)
	}
	afterWin, _ := m.CurrentUsageWindows(ctx)
	if afterWin[f.upstream.ID].Minute == nil || afterWin[f.upstream.ID].Minute.RequestCount != beforeWinReq+1 ||
		afterWin[f.upstream.ID].Minute.InputTokens < 100 {
		t.Fatalf("RecordUsageOnly window = %+v", afterWin[f.upstream.ID])
	}
}

func TestQuotaReservationSnapshotAndCurrentQuotaUsage(t *testing.T) {
	f := newFixture(t, 3)
	ctx := context.Background()
	if err := f.manager.RecordSuccess(ctx, f.upstream.ID, domain.Usage{InputTokens: 10, OutputTokens: 5}); err != nil {
		t.Fatal(err)
	}

	r1 := f.manager.BeginAttemptWithReservation(f.upstream.ID, 200)
	r2 := f.manager.BeginAttemptWithReservation(f.upstream.ID, 300)
	other := createUpstream(t, f.store, "other-res", true)
	r3 := f.manager.BeginAttemptWithReservation(other.ID, 100)
	defer r3()

	reserved := f.manager.ReservedTokensSnapshot()
	if reserved[f.upstream.ID] != 500 || reserved[other.ID] != 100 {
		t.Fatalf("reserved tokens snapshot = %v", reserved)
	}
	inflight := f.manager.InflightSnapshot()
	if inflight[f.upstream.ID] != 2 {
		t.Fatalf("inflight snapshot = %v", inflight)
	}

	plain, err := f.manager.CurrentUsageWindows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if plain[f.upstream.ID].Minute.InputTokens != 10 || plain[f.upstream.ID].Day.InputTokens != 10 {
		t.Fatalf("CurrentUsageWindows must exclude reservations: %+v", plain[f.upstream.ID])
	}

	quota, err := f.manager.CurrentQuotaUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if quota[f.upstream.ID].Minute == nil || quota[f.upstream.ID].Minute.InputTokens != 510 ||
		quota[f.upstream.ID].Day == nil || quota[f.upstream.ID].Day.InputTokens != 510 {
		t.Fatalf("CurrentQuotaUsage with reservations = %+v", quota[f.upstream.ID])
	}

	r1()
	r1() // idempotent
	if got := f.manager.ReservedTokensSnapshot()[f.upstream.ID]; got != 300 {
		t.Fatalf("after one release reserved = %d, want 300", got)
	}
	r2()
	if got := f.manager.ReservedTokensSnapshot()[f.upstream.ID]; got != 0 {
		t.Fatalf("after both releases reserved = %d, want 0", got)
	}
	quotaAfter, _ := f.manager.CurrentQuotaUsage(ctx)
	if quotaAfter[f.upstream.ID].Minute.InputTokens != 10 {
		t.Fatalf("released reservation still counted: %+v", quotaAfter[f.upstream.ID])
	}
}

func TestResetHealthClearsProbeAndSuccessEWMA(t *testing.T) {
	f := newFixture(t, 2)
	ctx := context.Background()
	if err := f.manager.RecordSuccessWithMetrics(ctx, f.upstream.ID, domain.Usage{InputTokens: 9, OutputTokens: 4},
		domain.AttemptMetrics{TTFT: 80 * time.Millisecond, FirstByte: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.RecordFailureWithCooldown(ctx, f.upstream.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	future := f.now.Add(20 * time.Second)
	if _, err := f.store.Pool().Exec(ctx, `UPDATE upstream_runtime SET probe_until = $2 WHERE upstream_id = $1`, f.upstream.ID, future); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.ResetHealth(ctx, f.upstream.ID); err != nil {
		t.Fatal(err)
	}
	var ewma *float64
	var probe, cooling *time.Time
	if err := f.store.Pool().QueryRow(ctx, `SELECT success_ewma, probe_until, cooling_until FROM upstream_runtime WHERE upstream_id = $1`, f.upstream.ID).
		Scan(&ewma, &probe, &cooling); err != nil {
		t.Fatal(err)
	}
	if ewma != nil || probe != nil || cooling != nil {
		t.Fatalf("reset left success_ewma/probe/cooling non-null: %v %v %v", ewma, probe, cooling)
	}
	st := f.state(t)
	if st.TTFTEWMA == nil || *st.TTFTEWMA != 80*time.Millisecond || st.Usage.InputTokens != 9 || st.Usage.RequestCount != 2 || st.ConsecutiveFailures != 0 {
		t.Fatalf("reset did not preserve perf/usage: %+v", st)
	}
	views, err := f.manager.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		if v.UpstreamID == f.upstream.ID && v.SuccessRate != nil {
			t.Fatalf("List SuccessRate should be nil after reset: %+v", v)
		}
	}
}
