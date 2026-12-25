package runtime

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestLadderCooldownDurationExactLevelZeroAndDeterministicLadder(t *testing.T) {
	baseAt := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	if got := ladderCooldownDuration(0, 0, "u1", baseAt); got != 30*time.Second {
		t.Fatalf("non-positive base level 0 = %v, want 30s default", got)
	}
	for _, base := range []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute} {
		for _, offset := range []time.Duration{0, time.Second, 7 * time.Second, 90 * time.Second} {
			for _, id := range []string{"u-a", "u-b"} {
				if got := ladderCooldownDuration(base, 0, id, baseAt.Add(offset)); got != base {
					t.Fatalf("level 0 base=%v got %v, want exact base with zero jitter", base, got)
				}
			}
		}
	}

	cases := []struct {
		level     int
		base      time.Duration
		wantMin   time.Duration
		wantMaxEx time.Duration
	}{
		{level: 1, base: 30 * time.Second, wantMin: 60 * time.Second, wantMaxEx: 72 * time.Second},
		{level: 2, base: 30 * time.Second, wantMin: 120 * time.Second, wantMaxEx: 144 * time.Second},
		{level: 3, base: 30 * time.Second, wantMin: 240 * time.Second, wantMaxEx: 288 * time.Second},
		{level: 4, base: 30 * time.Second, wantMin: 480 * time.Second, wantMaxEx: 576 * time.Second},
	}
	for _, tc := range cases {
		seen := map[time.Duration]bool{}
		for i := 0; i < 64; i++ {
			at := baseAt.Add(time.Duration(i*3) * time.Second)
			got := ladderCooldownDuration(tc.base, tc.level, "u-det", at)
			if got < tc.wantMin || got >= tc.wantMaxEx {
				t.Fatalf("level %d duration = %v, want in [%v, %v)", tc.level, got, tc.wantMin, tc.wantMaxEx)
			}
			if again := ladderCooldownDuration(tc.base, tc.level, "u-det", at); again != got {
				t.Fatalf("level %d duration not deterministic: %v vs %v", tc.level, got, again)
			}
			seen[got] = true
		}
		if len(seen) < 2 {
			t.Fatalf("level %d produced no jitter variation across timestamps: %+v", tc.level, seen)
		}
	}

	capped := ladderCooldownDuration(time.Minute, maxCooldownLevel, "u-cap", baseAt)
	if capped <= 0 || capped > maxLadderCooldown {
		t.Fatalf("capped level duration = %v, want within (0, %v]", capped, maxLadderCooldown)
	}
	if over := ladderCooldownDuration(time.Minute, maxCooldownLevel+50, "u-cap", baseAt); over != capped {
		t.Fatalf("level above maxCooldownLevel = %v, want clamped %v", over, capped)
	}
	if huge := ladderCooldownDuration(2*time.Hour, 3, "u-cap", baseAt); huge > maxLadderCooldown {
		t.Fatalf("huge base exceeded ceiling: %v", huge)
	}
}

func TestNormalizeCooldownReasonAndStatusMatrix(t *testing.T) {
	allowed := []string{
		CooldownReasonRateLimit, CooldownReasonPermission, CooldownReasonUpstream5xx,
		CooldownReasonTransport, CooldownReasonStreamIdle, CooldownReasonManual,
	}
	for _, reason := range allowed {
		if got := NormalizeCooldownReason(reason); got != reason {
			t.Fatalf("whitelist reason %q normalized to %q", reason, got)
		}
	}
	for _, raw := range []string{
		"", "RATE_LIMIT", "rate_limit ", " rate_limit", "insufficient_quota",
		"401 Unauthorized: invalid key sk-live-secret-999", "upstream 503 body: api_key=sk-leak",
	} {
		if got := NormalizeCooldownReason(raw); got != "" {
			t.Fatalf("raw reason %q leaked into normalized %q", raw, got)
		}
	}

	statusCases := []struct {
		status    int
		transport bool
		want      string
	}{
		{status: 401, want: CooldownReasonPermission},
		{status: 403, transport: true, want: CooldownReasonPermission},
		{status: 429, want: CooldownReasonRateLimit},
		{status: 0, want: CooldownReasonTransport},
		{status: 0, transport: true, want: CooldownReasonTransport},
		{status: 503, transport: true, want: CooldownReasonTransport},
		{status: 408, want: CooldownReasonUpstream5xx},
		{status: 500, want: CooldownReasonUpstream5xx},
		{status: 599, want: CooldownReasonUpstream5xx},
		{status: 400, want: ""},
		{status: 404, want: ""},
		{status: 200, want: ""},
	}
	for _, tc := range statusCases {
		if got := CooldownReasonForStatus(tc.status, tc.transport); got != tc.want {
			t.Fatalf("CooldownReasonForStatus(%d, %v) = %q, want %q", tc.status, tc.transport, got, tc.want)
		}
	}
}

func assertCoolingExact(t *testing.T, state domain.Runtime, want *time.Time) {
	t.Helper()
	if want == nil {
		if state.CoolingUntil != nil {
			t.Fatalf("CoolingUntil = %v, want nil", *state.CoolingUntil)
		}
		return
	}
	if state.CoolingUntil == nil || !state.CoolingUntil.Equal(*want) {
		t.Fatalf("CoolingUntil = %v, want %v", state.CoolingUntil, *want)
	}
}

func TestApplyOpToStateLadderRulesMatrix(t *testing.T) {
	m := &Manager{}
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	const threshold = 2
	const cooldown = 30 * time.Second
	usage := domain.Usage{InputTokens: 10, OutputTokens: 4, CacheReadTokens: 2}

	t.Run("level zero exact and consecutive failure threshold", func(t *testing.T) {
		st := domain.Runtime{UpstreamID: "u-l0"}
		m.applyOpToState(&st, localOp{kind: opFailure, at: base, reason: CooldownReasonRateLimit, responded: true, usage: usage}, threshold, cooldown)
		assertCoolingExact(t, st, nil)
		if st.ConsecutiveFailures != 1 || st.CooldownLevel != 0 {
			t.Fatalf("first failure state = %+v", st)
		}
		secondAt := base.Add(time.Second)
		m.applyOpToState(&st, localOp{kind: opFailure, at: secondAt, reason: CooldownReasonRateLimit, responded: true, usage: usage}, threshold, cooldown)
		want := secondAt.Add(cooldown)
		assertCoolingExact(t, st, &want)
		if st.CooldownLevel != 0 || st.CooldownReason != CooldownReasonRateLimit || st.CooldownBaseSeconds != 30 {
			t.Fatalf("level 0 metadata = %+v", st)
		}
	})

	t.Run("late inflight and concurrent failures never escalate or extend", func(t *testing.T) {
		st := domain.Runtime{UpstreamID: "u-late"}
		m.applyOpToState(&st, localOp{kind: opFailure, at: base, reason: CooldownReasonRateLimit, responded: true}, threshold, cooldown)
		m.applyOpToState(&st, localOp{kind: opFailure, at: base.Add(time.Second), reason: CooldownReasonRateLimit, responded: true}, threshold, cooldown)
		origUntil := *st.CoolingUntil

		// Concurrent failure started while previous cooldown was still in effect.
		m.applyOpToState(&st, localOp{
			kind: opFailure, at: base.Add(5 * time.Second), startedAt: base.Add(3 * time.Second),
			reason: CooldownReasonRateLimit, responded: true,
		}, threshold, cooldown)
		assertCoolingExact(t, st, &origUntil)
		if st.CooldownLevel != 0 {
			t.Fatalf("cooldown-period concurrent failure escalated level to %d", st.CooldownLevel)
		}

		// Late failure of a pre-cooldown attempt arriving after cooldown expired:
		// must not resurrect a fresh cooldown or escalate the ladder.
		m.applyOpToState(&st, localOp{
			kind: opFailure, at: origUntil.Add(2 * time.Second), startedAt: base.Add(4 * time.Second),
			reason: CooldownReasonRateLimit, responded: true,
		}, threshold, cooldown)
		assertCoolingExact(t, st, nil)
		if st.CooldownLevel != 0 {
			t.Fatalf("late inflight after expiry escalated level to %d", st.CooldownLevel)
		}
	})

	t.Run("same reason escalates after expiry different reason resets level", func(t *testing.T) {
		st := domain.Runtime{UpstreamID: "u-esc"}
		m.applyOpToState(&st, localOp{kind: opFailure, at: base, reason: CooldownReasonRateLimit, responded: true}, threshold, cooldown)
		m.applyOpToState(&st, localOp{kind: opFailure, at: base.Add(time.Second), reason: CooldownReasonRateLimit, responded: true}, threshold, cooldown)

		// Expire level 0 (cooling ended at base+31s), fail again with same reason.
		t1 := base.Add(40 * time.Second)
		m.applyOpToState(&st, localOp{kind: opFailure, at: t1, startedAt: t1.Add(-time.Second), reason: CooldownReasonRateLimit, responded: true}, threshold, cooldown)
		if st.CooldownLevel != 1 {
			t.Fatalf("after first expiry same reason level = %d, want 1", st.CooldownLevel)
		}
		wantMin := t1.Add(ladderCooldownDuration(cooldown, 1, st.UpstreamID, t1)).UTC().Truncate(time.Microsecond)
		if st.CoolingUntil == nil || !st.CoolingUntil.Equal(wantMin) {
			t.Fatalf("level 1 cooling = %v, want %v", st.CoolingUntil, wantMin)
		}

		// Different reason after expiry resets to level 0 with exact base cooldown.
		t2 := st.CoolingUntil.Add(time.Second)
		m.applyOpToState(&st, localOp{kind: opFailure, at: t2, startedAt: t2.Add(-time.Second), reason: CooldownReasonUpstream5xx, responded: true}, threshold, cooldown)
		if st.CooldownLevel != 0 || st.CooldownReason != CooldownReasonUpstream5xx {
			t.Fatalf("different reason did not reset level: level=%d reason=%q", st.CooldownLevel, st.CooldownReason)
		}
		wantExact := t2.Add(cooldown)
		assertCoolingExact(t, st, &wantExact)

		// Escalate repeatedly and confirm ceiling holds.
		for i := 0; i < 20; i++ {
			next := st.CoolingUntil.Add(time.Second)
			m.applyOpToState(&st, localOp{kind: opFailure, at: next, startedAt: next.Add(-time.Second), reason: CooldownReasonUpstream5xx, responded: true}, threshold, cooldown)
			if st.CooldownLevel < 1 || st.CooldownLevel > maxCooldownLevel {
				t.Fatalf("escalation level out of bounds: %d", st.CooldownLevel)
			}
			if d := st.CoolingUntil.Sub(next); d <= 0 || d > maxLadderCooldown {
				t.Fatalf("escalated duration out of bounds: %v", d)
			}
		}
	})

	t.Run("permission independent clamp never escalates", func(t *testing.T) {
		st := domain.Runtime{UpstreamID: "u-perm", CooldownLevel: 3, CooldownReason: CooldownReasonRateLimit}
		cooldownLong := 2 * time.Minute
		now := base
		// threshold=3, permission th = max(threshold, 2) = 3; level 3 prior from rate_limit stays until permission triggers.
		for i := 1; i <= 3; i++ {
			at := now.Add(time.Duration(i) * time.Second)
			m.applyOpToState(&st, localOp{kind: opFailure, at: at, reason: CooldownReasonPermission, responded: true}, 3, cooldownLong)
			if i < 3 {
				assertCoolingExact(t, st, nil)
			}
		}
		want := now.Add(3 * time.Second).Add(30 * time.Second)
		assertCoolingExact(t, st, &want)
		if st.CooldownLevel != 0 || st.CooldownReason != CooldownReasonPermission || st.CooldownBaseSeconds != 30 {
			t.Fatalf("permission cooldown metadata = %+v", st)
		}

		// Repeat permission cooldown after expiry still level 0 and clamped to 30s.
		next := st.CoolingUntil.Add(time.Second)
		for i := 1; i <= 3; i++ {
			at := next.Add(time.Duration(i) * time.Second)
			m.applyOpToState(&st, localOp{kind: opFailure, at: at, permissionClass: true, responded: true}, 3, cooldownLong)
		}
		want2 := next.Add(3 * time.Second).Add(30 * time.Second)
		assertCoolingExact(t, st, &want2)
		if st.CooldownLevel != 0 || st.CooldownBaseSeconds != 30 {
			t.Fatalf("repeat permission escalated: %+v", st)
		}

		// Short cooldown clamps up to 5s.
		stShort := domain.Runtime{UpstreamID: "u-perm-short"}
		for i := 1; i <= 2; i++ {
			m.applyOpToState(&stShort, localOp{kind: opFailure, at: base.Add(time.Duration(i) * time.Second), reason: CooldownReasonPermission, responded: true}, 2, time.Second)
		}
		wantShort := base.Add(2 * time.Second).Add(5 * time.Second)
		assertCoolingExact(t, stShort, &wantShort)
		if stShort.CooldownBaseSeconds != 5 {
			t.Fatalf("permission base seconds = %d, want 5", stShort.CooldownBaseSeconds)
		}
	})

	t.Run("retry after exact not amplified and no level bump", func(t *testing.T) {
		st := domain.Runtime{UpstreamID: "u-ra"}
		ra := base.Add(90 * time.Second)
		m.applyOpToState(&st, localOp{
			kind: opFailure, at: base, reason: CooldownReasonRateLimit, retryAfter: &ra, responded: true,
		}, threshold, cooldown)
		assertCoolingExact(t, st, &ra)
		if st.CooldownLevel != 0 || st.ConsecutiveFailures != 1 {
			t.Fatalf("retry-after failure bumped level or threshold: %+v", st)
		}

		// Untrusted retry-after beyond 24h falls back to threshold ladder logic.
		stFar := domain.Runtime{UpstreamID: "u-ra-far"}
		far := base.Add(25 * time.Hour)
		m.applyOpToState(&stFar, localOp{kind: opFailure, at: base, reason: CooldownReasonRateLimit, retryAfter: &far, responded: true}, threshold, cooldown)
		assertCoolingExact(t, stFar, nil)
	})

	t.Run("probe failure holds level", func(t *testing.T) {
		st := domain.Runtime{UpstreamID: "u-prb", CooldownLevel: 3, CooldownReason: CooldownReasonRateLimit, CooldownBaseSeconds: 30}
		m.applyOpToState(&st, localOp{
			kind: opFailure, at: base, reason: CooldownReasonUpstream5xx, isProbe: true, responded: true,
		}, threshold, cooldown)
		if st.CooldownLevel != 3 {
			t.Fatalf("probe failure changed level to %d, want hold 3", st.CooldownLevel)
		}
		if st.CooldownReason != CooldownReasonUpstream5xx {
			t.Fatalf("probe failure reason = %q, want updated controlled reason", st.CooldownReason)
		}
		if st.CoolingUntil == nil {
			t.Fatal("probe failure did not cool")
		}
	})

	t.Run("success and reset clear ladder keep fingerprint", func(t *testing.T) {
		coolUntil := base.Add(time.Minute)
		st := domain.Runtime{
			UpstreamID: "u-succ", CoolingUntil: &coolUntil, ConsecutiveFailures: 5,
			CooldownLevel: 3, CooldownReason: CooldownReasonRateLimit, CooldownBaseSeconds: 30,
			CredentialFingerprint: "fp-keep", UpdatedAt: base.Add(-time.Minute),
			Usage: domain.Usage{InputTokens: 100, RequestCount: 4},
		}
		m.applyOpToState(&st, localOp{kind: opSuccess, at: base, usage: usage, credentialFP: "fp-keep"}, threshold, cooldown)
		assertCoolingExact(t, st, nil)
		if st.ConsecutiveFailures != 0 || st.CooldownLevel != 0 || st.CooldownReason != "" || st.CooldownBaseSeconds != 0 {
			t.Fatalf("success did not clear ladder: %+v", st)
		}
		if st.CredentialFingerprint != "fp-keep" || st.Usage.InputTokens != 110 || st.Usage.RequestCount != 5 {
			t.Fatalf("success touched fingerprint or lost usage: %+v", st)
		}

		st.CooldownLevel = 2
		st.CooldownReason = CooldownReasonUpstream5xx
		st.CooldownBaseSeconds = 30
		st.ConsecutiveFailures = 4
		cu := base.Add(2 * time.Minute)
		st.CoolingUntil = &cu
		m.applyOpToState(&st, localOp{kind: opResetHealth, at: base.Add(time.Second)}, threshold, cooldown)
		assertCoolingExact(t, st, nil)
		if st.ConsecutiveFailures != 0 || st.CooldownLevel != 0 || st.CooldownReason != "" || st.CooldownBaseSeconds != 0 {
			t.Fatalf("reset did not clear ladder: %+v", st)
		}
		if st.CredentialFingerprint != "fp-keep" || st.Usage.InputTokens != 110 {
			t.Fatalf("reset touched fingerprint or usage: %+v", st)
		}

		empty := domain.Runtime{UpstreamID: "u-empty"}
		m.applyOpToState(&empty, localOp{kind: opResetHealth, at: base}, threshold, cooldown)
		if !empty.UpdatedAt.IsZero() {
			t.Fatalf("reset invented UpdatedAt on untouched state: %v", empty.UpdatedAt)
		}
	})

	t.Run("stale credential ops only account responded usage", func(t *testing.T) {
		coolUntil := base.Add(5 * time.Minute)
		prevUpdated := base.Add(-time.Minute)
		newSt := func() domain.Runtime {
			return domain.Runtime{
				UpstreamID: "u-stale", CoolingUntil: &coolUntil, ConsecutiveFailures: 4,
				CooldownLevel: 2, CooldownReason: CooldownReasonRateLimit, CooldownBaseSeconds: 30,
				CredentialFingerprint: "fp-new", UpdatedAt: prevUpdated, ProbeUntil: nil,
				Usage: domain.Usage{InputTokens: 100, OutputTokens: 50, RequestCount: 6},
			}
		}

		// Stale failure with response: usage only, health untouched.
		st := newSt()
		wu, wr, touch := m.applyOpToState(&st, localOp{
			kind: opFailure, at: base, reason: CooldownReasonPermission, responded: true,
			credentialFP: "fp-old", usage: usage,
		}, threshold, cooldown)
		assertCoolingExact(t, st, &coolUntil)
		if st.ConsecutiveFailures != 4 || st.CooldownLevel != 2 || st.CooldownReason != CooldownReasonRateLimit ||
			st.CredentialFingerprint != "fp-new" || st.UpdatedAt != prevUpdated {
			t.Fatalf("stale failure mutated health: %+v", st)
		}
		if st.Usage.InputTokens != 110 || st.Usage.OutputTokens != 54 || st.Usage.RequestCount != 7 {
			t.Fatalf("stale responded failure lost usage: %+v", st.Usage)
		}
		if wu.InputTokens != 10 || wr != 1 || !touch {
			t.Fatalf("stale responded failure window delta = (%+v, %d, %v)", wu, wr, touch)
		}

		// Stale transport failure without response: no usage, no health, no window row.
		st = newSt()
		_, _, touch = m.applyOpToState(&st, localOp{
			kind: opFailure, at: base, reason: CooldownReasonTransport, responded: false,
			credentialFP: "fp-old", usage: domain.Usage{InputTokens: 99},
		}, threshold, cooldown)
		if touch || st.Usage != newSt().Usage || st.UpdatedAt != prevUpdated || st.ConsecutiveFailures != 4 {
			t.Fatalf("stale unresponded failure mutated usage/health: %+v", st)
		}

		// Stale in-flight success must NOT clear the new credential's cooldown.
		st = newSt()
		m.applyOpToState(&st, localOp{
			kind: opSuccess, at: base, credentialFP: "fp-old", usage: usage,
		}, threshold, cooldown)
		assertCoolingExact(t, st, &coolUntil)
		if st.ConsecutiveFailures != 4 || st.CooldownLevel != 2 || st.CredentialFingerprint != "fp-new" {
			t.Fatalf("stale success cleared new credential cooldown or fingerprint: %+v", st)
		}
		if st.Usage.InputTokens != 110 || st.Usage.RequestCount != 7 {
			t.Fatalf("stale success lost usage accounting: %+v", st.Usage)
		}

		// suppressHealth overrides even an empty fingerprint (queued pre-change ops).
		st = newSt()
		m.applyOpToState(&st, localOp{
			kind: opFailure, at: base, reason: CooldownReasonRateLimit, responded: true,
			suppressHealth: true, usage: usage,
		}, threshold, cooldown)
		assertCoolingExact(t, st, &coolUntil)
		if st.ConsecutiveFailures != 4 || st.CooldownLevel != 2 || st.Usage.InputTokens != 110 {
			t.Fatalf("suppressHealth failure was not health-neutral: %+v", st)
		}
	})
}

func assertRuntimeCoreEqual(t *testing.T, label string, got, want domain.Runtime) {
	t.Helper()
	if got.UpstreamID != want.UpstreamID ||
		(got.CoolingUntil == nil) != (want.CoolingUntil == nil) ||
		(got.CoolingUntil != nil && want.CoolingUntil != nil && !got.CoolingUntil.Equal(*want.CoolingUntil)) ||
		got.ConsecutiveFailures != want.ConsecutiveFailures ||
		got.Usage != want.Usage ||
		got.CooldownLevel != want.CooldownLevel ||
		got.CooldownReason != want.CooldownReason ||
		got.CooldownBaseSeconds != want.CooldownBaseSeconds ||
		got.CredentialFingerprint != want.CredentialFingerprint ||
		!got.UpdatedAt.Equal(want.UpdatedAt) {
		t.Fatalf("%s runtime mismatch:\n got: cooling=%v cf=%d level=%d reason=%q base=%d fp=%q updated=%v usage=%+v\nwant: cooling=%v cf=%d level=%d reason=%q base=%d fp=%q updated=%v usage=%+v",
			label, got.CoolingUntil, got.ConsecutiveFailures, got.CooldownLevel, got.CooldownReason, got.CooldownBaseSeconds, got.CredentialFingerprint, got.UpdatedAt, got.Usage,
			want.CoolingUntil, want.ConsecutiveFailures, want.CooldownLevel, want.CooldownReason, want.CooldownBaseSeconds, want.CredentialFingerprint, want.UpdatedAt, want.Usage)
	}
	if (got.SuccessEWMA == nil) != (want.SuccessEWMA == nil) ||
		(got.SuccessEWMA != nil && math.Abs(*got.SuccessEWMA-*want.SuccessEWMA) > 1e-12) {
		t.Fatalf("%s SuccessEWMA mismatch: %v vs %v", label, got.SuccessEWMA, want.SuccessEWMA)
	}
}

func TestCooldownLadderPGOnlineVsOutageReplayMatchesPureFunction(t *testing.T) {
	f := newFixture(t, 2)
	ctx := context.Background()
	uid := f.upstream.ID
	const threshold = 2
	const cooldown = 30 * time.Second
	t0 := time.Date(2026, 12, 25, 12, 0, 5, 0, time.UTC)
	fpOld := domain.CredentialFingerprint("key-A")
	fpNewOther := domain.CredentialFingerprint("key-other")
	ra := t0.Add(300 * time.Second)

	seq := []localOp{
		{kind: opFailure, at: t0, startedAt: t0.Add(-2 * time.Second), reason: CooldownReasonRateLimit, credentialFP: fpOld, responded: true, usage: domain.Usage{InputTokens: 10, OutputTokens: 2, CacheReadTokens: 1}},
		{kind: opFailure, at: t0.Add(1 * time.Second), startedAt: t0, reason: CooldownReasonRateLimit, credentialFP: fpOld, responded: true, usage: domain.Usage{InputTokens: 5, OutputTokens: 1}},
		{kind: opFailure, at: t0.Add(2 * time.Second), startedAt: t0.Add(1 * time.Second), reason: CooldownReasonRateLimit, credentialFP: fpOld, responded: false},
		{kind: opFailure, at: t0.Add(40 * time.Second), startedAt: t0.Add(35 * time.Second), reason: CooldownReasonRateLimit, credentialFP: fpOld, responded: true, usage: domain.Usage{InputTokens: 8}},
		{kind: opFailure, at: t0.Add(41 * time.Second), startedAt: t0.Add(40 * time.Second), reason: CooldownReasonRateLimit, credentialFP: fpOld, responded: true, usage: domain.Usage{InputTokens: 3, OutputTokens: 1}},
		{kind: opFailure, at: t0.Add(200 * time.Second), startedAt: t0.Add(199 * time.Second), reason: CooldownReasonUpstream5xx, credentialFP: fpOld, responded: true},
		{kind: opFailure, at: t0.Add(231 * time.Second), reason: CooldownReasonPermission, credentialFP: fpOld, responded: false},
		{kind: opFailure, at: t0.Add(232 * time.Second), reason: CooldownReasonRateLimit, credentialFP: fpOld, retryAfter: &ra, responded: true, usage: domain.Usage{InputTokens: 4}},
		{kind: opFailure, at: t0.Add(240 * time.Second), startedAt: t0.Add(235 * time.Second), reason: CooldownReasonRateLimit, credentialFP: fpOld, isProbe: true, responded: true},
		{kind: opFailure, at: t0.Add(400 * time.Second), startedAt: t0.Add(395 * time.Second), reason: CooldownReasonRateLimit, credentialFP: fpOld, responded: true, usage: domain.Usage{InputTokens: 7, OutputTokens: 3}},
		{kind: opFailure, at: t0.Add(500 * time.Second), startedAt: t0.Add(495 * time.Second), reason: CooldownReasonRateLimit, credentialFP: fpOld, responded: true},
		{kind: opFailure, at: t0.Add(505 * time.Second), startedAt: t0.Add(504 * time.Second), reason: CooldownReasonRateLimit, credentialFP: fpOld, isProbe: true, responded: true},
		{kind: opResetHealth, at: t0.Add(506 * time.Second)},
		{kind: opFailure, at: t0.Add(507 * time.Second), reason: CooldownReasonUpstream5xx, credentialFP: fpOld, responded: false},
		{kind: opSuccess, at: t0.Add(508 * time.Second), credentialFP: fpOld, usage: domain.Usage{InputTokens: 20, OutputTokens: 4}},
		{kind: opFailure, at: t0.Add(509 * time.Second), reason: CooldownReasonPermission, credentialFP: fpOld, responded: true},
		{kind: opFailure, at: t0.Add(510 * time.Second), reason: CooldownReasonPermission, credentialFP: fpOld, responded: true, usage: domain.Usage{InputTokens: 2}},
		{kind: opSuccess, at: t0.Add(511 * time.Second), credentialFP: fpNewOther, usage: domain.Usage{InputTokens: 30, OutputTokens: 5}},
		{kind: opFailure, at: t0.Add(512 * time.Second), reason: CooldownReasonRateLimit, credentialFP: fpNewOther, responded: true, usage: domain.Usage{InputTokens: 8, OutputTokens: 2}},
		{kind: opFailure, at: t0.Add(513 * time.Second), reason: CooldownReasonTransport, credentialFP: fpNewOther, responded: false},
		{kind: opCommittedFailure, at: t0.Add(514 * time.Second), reason: CooldownReasonTransport, credentialFP: fpNewOther, usage: domain.Usage{InputTokens: 3}},
		{kind: opSuccess, at: t0.Add(515 * time.Second), usage: domain.Usage{InputTokens: 12, OutputTokens: 3}},
		{kind: opAddUsage, at: t0.Add(516 * time.Second), usage: domain.Usage{InputTokens: 40, OutputTokens: 6, RequestCount: 2}},
		{kind: opFinal, at: t0.Add(517 * time.Second), usage: domain.Usage{InputTokens: 6, OutputTokens: 1}},
		{kind: opResetHealth, at: t0.Add(518 * time.Second)},
	}

	// Sanity: sequence exercises stale failure/success paths against non-empty fpOld.
	staleChecked := false
	{
		probe := domain.Runtime{UpstreamID: uid}
		m := &Manager{}
		for _, op := range seq {
			if op.credentialFP == fpNewOther && op.kind == opFailure && op.responded && probe.CredentialFingerprint == fpOld {
				staleChecked = true
			}
			m.applyOpToState(&probe, op, threshold, cooldown)
		}
		if !staleChecked {
			t.Fatal("test sequence failed to exercise stale credential failure")
		}
	}

	truncateRuntime := func() {
		t.Helper()
		if _, err := f.store.Pool().Exec(ctx, `TRUNCATE upstream_runtime, upstream_usage_windows`); err != nil {
			t.Fatalf("truncate runtime tables: %v", err)
		}
	}

	// Phase A: pure state machine derivation + exact window bucket derivation.
	type winKey struct {
		kind  string
		start time.Time
	}
	wantWins := map[winKey]domain.Usage{}
	pureMgr := &Manager{}
	pure := domain.Runtime{UpstreamID: uid}
	for _, op := range seq {
		u, req, ok := pureMgr.applyOpToState(&pure, op, threshold, cooldown)
		if ok {
			minute := op.at.UTC().Truncate(time.Minute)
			day := op.at.UTC().Truncate(24 * time.Hour)
			mu := wantWins[winKey{"minute", minute}]
			mu.InputTokens += u.InputTokens
			mu.OutputTokens += u.OutputTokens
			mu.CacheReadTokens += u.CacheReadTokens
			mu.RequestCount += req
			wantWins[winKey{"minute", minute}] = mu

			du := wantWins[winKey{"day", day}]
			du.InputTokens += u.InputTokens
			du.OutputTokens += u.OutputTokens
			du.CacheReadTokens += u.CacheReadTokens
			du.RequestCount += req
			wantWins[winKey{"day", day}] = du
		}
	}

	readWindows := func() map[winKey]domain.Usage {
		rows, err := f.store.Pool().Query(ctx, `SELECT window_kind, window_start, input_tokens, output_tokens, cache_read_tokens, request_count FROM upstream_usage_windows`)
		if err != nil {
			t.Fatalf("query windows: %v", err)
		}
		defer rows.Close()
		out := map[winKey]domain.Usage{}
		for rows.Next() {
			var k winKey
			var u domain.Usage
			if err := rows.Scan(&k.kind, &k.start, &u.InputTokens, &u.OutputTokens, &u.CacheReadTokens, &u.RequestCount); err != nil {
				t.Fatalf("scan window: %v", err)
			}
			out[winKey{k.kind, k.start.UTC()}] = u
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	assertWindows := func(label string, got map[winKey]domain.Usage) {
		t.Helper()
		if len(got) != len(wantWins) {
			t.Fatalf("%s window bucket count = %d, want %d (%+v vs %+v)", label, len(got), len(wantWins), got, wantWins)
		}
		for k, want := range wantWins {
			if got[k] != want {
				t.Fatalf("%s window %v = %+v, want %+v", label, k, got[k], want)
			}
		}
	}

	// Phase B: PG online execution from clean tables.
	truncateRuntime()
	mOnline := New(f.store, threshold, cooldown)
	for _, op := range seq {
		if _, err := mOnline.runWriteOp(ctx, uid, op); err != nil {
			t.Fatalf("online runWriteOp: %v", err)
		}
	}
	onlinePG, err := mOnline.readRuntimePG(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertRuntimeCoreEqual(t, "PG online", onlinePG[uid], pure)
	// Online window observations are batched; explicit flush via CurrentUsageWindows
	// persists them before the raw-SQL bucket comparison below.
	if _, err := mOnline.CurrentUsageWindows(ctx); err != nil {
		t.Fatalf("flush online windows via CurrentUsageWindows: %v", err)
	}
	assertWindows("PG online", readWindows())

	// Phase C: PG outage local accumulation then recovery replay from clean tables.
	truncateRuntime()
	mOutage := New(f.store, threshold, cooldown)
	mOutage.Store = nil
	for i, op := range seq {
		if _, err := mOutage.runWriteOp(ctx, uid, op); err != nil {
			t.Fatalf("outage runWriteOp step %d: %v", i, err)
		}
	}
	mOutage.localMu.Lock()
	queuedCount := len(mOutage.unflushed[uid])
	localDuringOutage := mOutage.localStates[uid]
	mOutage.localMu.Unlock()
	if queuedCount != len(seq) {
		t.Fatalf("outage queued %d ops, want %d", queuedCount, len(seq))
	}
	// Local overlay during outage may decorate HalfOpen; compare core fields via clone without touching pure.
	assertRuntimeCoreEqual(t, "local outage overlay", localDuringOutage, pure)

	mOutage.Store = f.store
	if !mOutage.flushUnflushed(ctx) {
		t.Fatal("flushUnflushed returned false after PG recovery")
	}
	outagePG, err := mOutage.readRuntimePG(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertRuntimeCoreEqual(t, "outage replay PG", outagePG[uid], pure)
	assertWindows("outage replay PG", readWindows())
	assertRuntimeCoreEqual(t, "online vs replayed PG", outagePG[uid], onlinePG[uid])

	// Re-flush and States() must be idempotent and never double count usage.
	if !mOutage.flushUnflushed(ctx) {
		t.Fatal("second flushUnflushed returned false")
	}
	if _, err := mOutage.States(ctx); err != nil {
		t.Fatal(err)
	}
	afterRepeat, err := mOutage.readRuntimePG(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertRuntimeCoreEqual(t, "idempotent repeat flush", afterRepeat[uid], pure)
	assertWindows("idempotent repeat flush", readWindows())
}

func TestUpdateUpstreamCredentialChangeClearsLadderAndKeepsUsage(t *testing.T) {
	f := newFixture(t, 2)
	ctx := context.Background()
	m := f.manager

	countRuntimeRows := func(id string) int {
		var n int
		if err := f.store.Pool().QueryRow(ctx, `SELECT count(*) FROM upstream_runtime WHERE upstream_id = $1`, id).Scan(&n); err != nil {
			t.Fatalf("count runtime rows: %v", err)
		}
		return n
	}
	findView := func(id string) domain.RuntimeView {
		views, err := m.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range views {
			if v.UpstreamID == id {
				return v
			}
		}
		t.Fatalf("upstream %s missing from runtime views", id)
		return domain.RuntimeView{}
	}
	fullInput := func(u domain.Upstream) domain.UpstreamInput {
		key := u.APIKey
		return domain.UpstreamInput{
			Name: u.Name, Protocol: u.Protocol, BaseURL: u.BaseURL, APIKey: &key, NativeModel: u.NativeModel,
			Logo: u.Logo, Routing: u.Routing, Headers: u.Headers, Defaults: u.Defaults, Overrides: u.Overrides,
			Efforts: u.Efforts, EffortFormat: u.EffortFormat, EffortIn: u.EffortIn, EffortOff: u.EffortOff,
			EffortBudgets: u.EffortBudgets, EffortEnabled: u.EffortEnabled, Capabilities: u.Capabilities,
			Strip: u.Strip, Enabled: u.Enabled,
		}
	}

	// Untouched upstream with no runtime row: key change must not create a row or HasRecord.
	uEmpty := createUpstream(t, f.store, "empty-cred", true)
	emptyIn := fullInput(uEmpty)
	newEmptyKey := "sk-empty-rotated-001"
	emptyIn.APIKey = &newEmptyKey
	if _, err := f.store.UpdateUpstream(ctx, uEmpty.ID, emptyIn); err != nil {
		t.Fatal(err)
	}
	if n := countRuntimeRows(uEmpty.ID); n != 0 {
		t.Fatalf("key change on untouched upstream inserted %d runtime rows", n)
	}
	if v := findView(uEmpty.ID); v.HasRecord {
		t.Fatalf("untouched upstream gained HasRecord after key change: %+v", v)
	}

	// Build real level-1 cooldown on f.upstream (default key "runtime-secret").
	oldFP := domain.CredentialFingerprint("runtime-secret")
	for i := 0; i < 2; i++ {
		if _, err := m.RecordFailureWithContext(ctx, f.upstream.ID, domain.Usage{InputTokens: 10, OutputTokens: 2}, domain.AttemptMetrics{}, nil, true,
			FailureContext{Reason: CooldownReasonRateLimit, CredentialFP: oldFP}); err != nil {
			t.Fatal(err)
		}
	}
	// Advance past level-0 cooldown (cooldown = 1m from newFixture) and fail same reason to reach level 1.
	f.now = f.now.Add(61 * time.Second)
	if _, err := m.RecordFailureWithContext(ctx, f.upstream.ID, domain.Usage{InputTokens: 10}, domain.AttemptMetrics{}, nil, true,
		FailureContext{Reason: CooldownReasonRateLimit, CredentialFP: oldFP}); err != nil {
		t.Fatal(err)
	}
	before := findView(f.upstream.ID)
	if !before.Cooling || before.CooldownLevel != 1 || before.CooldownReason != CooldownReasonRateLimit || before.Usage.InputTokens != 30 {
		t.Fatalf("precondition runtime view = %+v", before)
	}

	// Same API key update (rename only) must NOT clear cooldown or ladder.
	sameKeyIn := fullInput(f.upstream)
	sameKeyIn.Name = "renamed-same-key"
	if _, err := f.store.UpdateUpstream(ctx, f.upstream.ID, sameKeyIn); err != nil {
		t.Fatal(err)
	}
	afterSame := findView(f.upstream.ID)
	if !afterSame.Cooling || afterSame.CooldownLevel != 1 || afterSame.ConsecutiveFailures != before.ConsecutiveFailures {
		t.Fatalf("same-key rename cleared cooldown: before=%+v after=%+v", before, afterSame)
	}

	// Enable toggle must NOT clear cooldown.
	if _, err := f.store.SetUpstreamEnabled(ctx, f.upstream.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SetUpstreamEnabled(ctx, f.upstream.ID, true); err != nil {
		t.Fatal(err)
	}
	if v := findView(f.upstream.ID); !v.Cooling || v.CooldownLevel != 1 {
		t.Fatalf("SetUpstreamEnabled cleared cooldown: %+v", v)
	}

	// Rotate API key: clears cooldown/ladder/failures, stores new SHA-256 fingerprint, keeps usage and updated_at.
	var prevUpdatedAt time.Time
	if err := f.store.Pool().QueryRow(ctx, `SELECT updated_at FROM upstream_runtime WHERE upstream_id = $1`, f.upstream.ID).Scan(&prevUpdatedAt); err != nil {
		t.Fatal(err)
	}
	rotIn := fullInput(f.upstream)
	rotKey := "sk-rotated-new-secret-42"
	rotIn.APIKey = &rotKey
	rotIn.Name = "rotated"
	updated, err := f.store.UpdateUpstream(ctx, f.upstream.ID, rotIn)
	if err != nil {
		t.Fatal(err)
	}
	if updated.APIKey != rotKey {
		t.Fatalf("UpdateUpstream returned key %q", updated.APIKey)
	}
	newFP := domain.CredentialFingerprint(rotKey)
	v := findView(f.upstream.ID)
	if v.Cooling || v.CooldownLevel != 0 || v.CooldownReason != "" || v.ConsecutiveFailures != 0 ||
		v.CooldownBaseSeconds != 0 || v.CredentialFingerprint != newFP || !v.HasRecord {
		t.Fatalf("rotated key runtime view not reset properly: %+v (want fp %q)", v, newFP)
	}
	if v.Usage.InputTokens != before.Usage.InputTokens || v.Usage.OutputTokens != before.Usage.OutputTokens {
		t.Fatalf("rotated key lost cumulative usage: before=%+v after=%+v", before.Usage, v.Usage)
	}
	if v.UpdatedAt == nil || !v.UpdatedAt.Equal(prevUpdatedAt) {
		t.Fatalf("rotated key changed updated_at: got %v want %v", v.UpdatedAt, prevUpdatedAt)
	}
	var rawFP string
	var storedCooling *time.Time
	var ewma *float64
	if err := f.store.Pool().QueryRow(ctx, `SELECT cooling_until, success_ewma, credential_fingerprint FROM upstream_runtime WHERE upstream_id = $1`, f.upstream.ID).
		Scan(&storedCooling, &ewma, &rawFP); err != nil {
		t.Fatal(err)
	}
	if storedCooling != nil || ewma != nil || rawFP != newFP {
		t.Fatalf("raw PG row after rotation: cooling=%v ewma=%v fp=%q", storedCooling, ewma, rawFP)
	}

	// Late failure from the OLD credential must not re-cool the rotated key.
	for i := 0; i < 3; i++ {
		f.now = f.now.Add(time.Second)
		if _, err := m.RecordFailureWithContext(ctx, f.upstream.ID, domain.Usage{InputTokens: 7}, domain.AttemptMetrics{}, nil, true,
			FailureContext{Reason: CooldownReasonPermission, StartedAt: f.now.Add(-2 * time.Second), CredentialFP: oldFP}); err != nil {
			t.Fatal(err)
		}
	}
	afterStale := findView(f.upstream.ID)
	if afterStale.Cooling || afterStale.ConsecutiveFailures != 0 || afterStale.CooldownLevel != 0 || afterStale.CredentialFingerprint != newFP {
		t.Fatalf("old credential late failures polluted rotated key: %+v", afterStale)
	}
	if afterStale.Usage.InputTokens != before.Usage.InputTokens+21 {
		t.Fatalf("stale failures did not account usage: %+v", afterStale.Usage)
	}

	// Failures from the NEW credential cool normally again.
	for i := 0; i < 2; i++ {
		f.now = f.now.Add(time.Second)
		if _, err := m.RecordFailureWithContext(ctx, f.upstream.ID, domain.Usage{InputTokens: 3}, domain.AttemptMetrics{}, nil, true,
			FailureContext{Reason: CooldownReasonRateLimit, CredentialFP: newFP}); err != nil {
			t.Fatal(err)
		}
	}
	afterNewFail := findView(f.upstream.ID)
	if !afterNewFail.Cooling || afterNewFail.ConsecutiveFailures != 2 || afterNewFail.CooldownReason != CooldownReasonRateLimit {
		t.Fatalf("new credential failures did not cool normally: %+v", afterNewFail)
	}
}

func TestResetHealthClearsLadderKeepsFingerprint(t *testing.T) {
	f := newFixture(t, 1)
	ctx := context.Background()
	fp := domain.CredentialFingerprint("runtime-secret")
	if _, err := f.manager.RecordFailureWithContext(ctx, f.upstream.ID, domain.Usage{InputTokens: 12, OutputTokens: 3}, domain.AttemptMetrics{}, nil, true,
		FailureContext{Reason: CooldownReasonUpstream5xx, CredentialFP: fp}); err != nil {
		t.Fatal(err)
	}
	st := f.state(t)
	if st.CoolingUntil == nil || st.CredentialFingerprint != fp {
		t.Fatalf("precondition state = %+v", st)
	}
	if err := f.manager.ResetHealth(ctx, f.upstream.ID); err != nil {
		t.Fatal(err)
	}
	st = f.state(t)
	if st.CoolingUntil != nil || st.ConsecutiveFailures != 0 || st.CooldownLevel != 0 || st.CooldownReason != "" || st.CooldownBaseSeconds != 0 {
		t.Fatalf("ResetHealth did not clear ladder: %+v", st)
	}
	if st.CredentialFingerprint != fp || st.Usage.InputTokens != 12 || st.Usage.RequestCount != 1 {
		t.Fatalf("ResetHealth lost fingerprint or usage: %+v", st)
	}

	uEmpty := createUpstream(t, f.store, "reset-untouched", true)
	if err := f.manager.ResetHealth(ctx, uEmpty.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.store.Pool().QueryRow(ctx, `SELECT count(*) FROM upstream_runtime WHERE upstream_id = $1`, uEmpty.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("ResetHealth on untouched upstream created runtime row (n=%d, err=%v)", n, err)
	}
}

func TestNoteCredentialChangedSuppressesQueuedFailuresButKeepsUsage(t *testing.T) {
	f := newFixture(t, 2)
	ctx := context.Background()
	m := f.manager
	fpA := domain.CredentialFingerprint("cred-A")

	// Establish a runtime row with fingerprint fpA and baseline usage while online.
	if _, err := m.runWriteOp(ctx, f.upstream.ID, localOp{
		kind: opSuccess, at: f.now, credentialFP: fpA, usage: domain.Usage{InputTokens: 100, OutputTokens: 10},
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate PG outage and queue two failures of the old credential.
	m.Store = nil
	for i := 0; i < 2; i++ {
		f.now = f.now.Add(time.Second)
		if _, err := m.runWriteOp(ctx, f.upstream.ID, localOp{
			kind: opFailure, at: f.now, credentialFP: fpA, reason: CooldownReasonRateLimit,
			responded: true, usage: domain.Usage{InputTokens: 15, OutputTokens: 2},
		}); err != nil {
			t.Fatal(err)
		}
	}
	during := m.localStates[f.upstream.ID]
	if during.CoolingUntil == nil || during.ConsecutiveFailures != 2 {
		t.Fatalf("expected local cooldown during outage before key change, got %+v", during)
	}

	// Rotate key in PG (clears PG row and writes new fingerprint), then notify manager.
	rotKey := "sk-rotated-after-outage"
	fullIn := domain.UpstreamInput{
		Name: f.upstream.Name, Protocol: f.upstream.Protocol, BaseURL: f.upstream.BaseURL, APIKey: &rotKey,
		NativeModel: f.upstream.NativeModel, Headers: map[string]string{}, Enabled: true,
	}
	if _, err := f.store.UpdateUpstream(ctx, f.upstream.ID, fullIn); err != nil {
		t.Fatal(err)
	}
	fpB := domain.CredentialFingerprint(rotKey)
	m.NoteCredentialChanged(f.upstream.ID, fpB)

	// Restore PG and flush queued pre-change failures.
	m.Store = f.store
	if !m.flushUnflushed(ctx) {
		t.Fatal("flushUnflushed failed after credential change")
	}
	states, err := m.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st := states[f.upstream.ID]
	if st.CoolingUntil != nil || st.ConsecutiveFailures != 0 || st.CooldownLevel != 0 || st.CooldownReason != "" {
		t.Fatalf("queued pre-change failures re-cooled rotated credential: %+v", st)
	}
	if st.CredentialFingerprint != fpB {
		t.Fatalf("CredentialFingerprint = %q, want new fp %q", st.CredentialFingerprint, fpB)
	}
	// Baseline 100 + 2 * 15 = 130 input tokens, 10 + 2*2 = 14 output, 3 requests total.
	if st.Usage.InputTokens != 130 || st.Usage.OutputTokens != 14 || st.Usage.RequestCount != 3 {
		t.Fatalf("queued pre-change usage was lost or double counted: %+v", st.Usage)
	}

	// Verify PG row directly too (not only merged view).
	var cooling *time.Time
	var cf int
	var inTokens int64
	if err := f.store.Pool().QueryRow(ctx, `SELECT cooling_until, consecutive_failures, input_tokens FROM upstream_runtime WHERE upstream_id = $1`, f.upstream.ID).
		Scan(&cooling, &cf, &inTokens); err != nil {
		t.Fatal(err)
	}
	if cooling != nil || cf != 0 || inTokens != 130 {
		t.Fatalf("PG row after queued replay: cooling=%v cf=%d in=%d", cooling, cf, inTokens)
	}
}
