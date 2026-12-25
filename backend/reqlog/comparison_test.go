package reqlog

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
)

func comparisonPtr[T any](value T) *T { return &value }

func assertFloatPtrEqual(t *testing.T, label string, got *float64, want *float64) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Fatalf("%s = %v, want nil", label, *got)
		}
		return
	}
	if got == nil {
		t.Fatalf("%s = nil, want %v", label, *want)
	}
	if math.Abs(*got-*want) > 1e-9 {
		t.Fatalf("%s = %v, want %v", label, *got, *want)
	}
}

func TestPolicyComparisonIntegration(t *testing.T) {
	st := testenv.Store(t)
	_ = testenv.RedisRequired(t)
	ctx := context.Background()
	repo := NewRepo(st.Pool())
	base := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

	createUpstream := func(name, routingJSON string) string {
		t.Helper()
		key := "secret-" + name
		up, err := st.CreateUpstream(ctx, domain.UpstreamInput{
			Name: name, Protocol: domain.OpenAIChat, BaseURL: "https://upstream.invalid",
			APIKey: &key, NativeModel: "native-" + name, Enabled: true,
		})
		if err != nil {
			t.Fatalf("CreateUpstream %s: %v", name, err)
		}
		if _, err := st.Pool().Exec(ctx, `UPDATE upstreams SET routing = $2::jsonb WHERE id = $1`, up.ID, routingJSON); err != nil {
			t.Fatalf("set routing %s: %v", name, err)
		}
		return up.ID
	}

	// Prices are micros per million tokens. uA: input 1 micro/token, output 2,
	// cache 0.5, request 10 micros. uB: input 2, output 4, cache 0 (falls back to
	// input 2), request 20. uC: input 3, output 6, cache key omitted (falls back
	// to input 3), request_micros omitted (0). uD has no pricing at all.
	uA := createUpstream("cmp-up-a", `{"pricing":{"currency":"USD","input_micros_per_million":1000000,"output_micros_per_million":2000000,"cache_read_micros_per_million":500000,"request_micros":10}}`)
	uB := createUpstream("cmp-up-b", `{"pricing":{"currency":"USD","input_micros_per_million":2000000,"output_micros_per_million":4000000,"cache_read_micros_per_million":0,"request_micros":20}}`)
	uC := createUpstream("cmp-up-c", `{"pricing":{"currency":"CNY","input_micros_per_million":3000000,"output_micros_per_million":6000000}}`)
	uD := createUpstream("cmp-up-d", `{}`)

	mkAttempt := func(seq int, upID string, status int, errKind string, retried bool, ttfb *int64, in, out, cache int64) AttemptRow {
		return AttemptRow{
			Seq: seq, UpstreamID: upID, UpstreamName: "name-" + upID, StartedAt: base,
			TTFBMS: ttfb, DurationMS: 50, Status: status, ErrorKind: errKind,
			Committed: status >= 200 && status < 300, Retried: retried,
			InputTokens: in, OutputTokens: out, CacheReadTokens: cache,
		}
	}
	mkLog := func(id string, created time.Time, policyID, policyName, mode string, status int, statusClass, errCode string, ttfb *int64, in, out, cache int64, attempts []AttemptRow) RequestLog {
		return RequestLog{
			RequestID: id, CreatedAt: created, Source: "gateway", Protocol: "openai_chat",
			DownstreamID: "ds-1", DownstreamName: "public",
			PolicyID: policyID, PolicyName: policyName, Mode: mode,
			Status: status, StatusClass: statusClass, ErrorCode: errCode, Stream: true,
			TTFBMS: ttfb, DurationMS: 100, InputTokens: in, OutputTokens: out, CacheReadTokens: cache,
			Trace: json.RawMessage(`{"schema":1}`), Attempts: attempts,
		}
	}

	logs := []RequestLog{
		// Policy Alpha, request 1: switched after a 502 (cost 510 + 1110 = 1620 micros).
		mkLog("cmp-p1-1", base, "pol-alpha", "Alpha", "adaptive", 200, StatusSuccess, "", comparisonPtr(int64(100)), 1000, 100, 200, []AttemptRow{
			mkAttempt(1, uA, 502, "response", true, comparisonPtr(int64(50)), 500, 0, 0),
			mkAttempt(2, uA, 200, "", false, comparisonPtr(int64(100)), 1000, 100, 200),
		}),
		// Request 2: single attempt on uB (cost 5220 micros).
		mkLog("cmp-p1-2", base.Add(time.Minute), "pol-alpha", "Alpha", "adaptive", 200, StatusSuccess, "", comparisonPtr(int64(200)), 2000, 300, 0, []AttemptRow{
			mkAttempt(1, uB, 200, "", false, comparisonPtr(int64(200)), 2000, 300, 0),
		}),
		// Request 3: retried then committed stream interrupted (200 but upstream_error).
		// Cost: uB attempt1 cache=500 fallback -> 0*2 + 500*2 + 20*4 + 20 = 1100;
		// uB attempt2 -> 400*2 + 100*2 + 50*4 + 20 = 1220; total 2320 micros.
		mkLog("cmp-p1-3", base.Add(2*time.Minute), "pol-alpha", "Alpha", "adaptive", 200, StatusUpstreamError, "response_interrupted", comparisonPtr(int64(300)), 500, 50, 100, []AttemptRow{
			mkAttempt(1, uB, 503, "response", true, comparisonPtr(int64(60)), 500, 20, 500),
			mkAttempt(2, uB, 200, "response_interrupted", false, comparisonPtr(int64(300)), 500, 50, 100),
		}),
		// Request 4: rejected before any upstream attempt (0 attempts, nil TTFB).
		mkLog("cmp-p1-4", base.Add(3*time.Minute), "pol-alpha", "Alpha", "adaptive", 429, StatusRejected, "rate_limit_exceeded", nil, 0, 0, 0, []AttemptRow{}),

		// Policy Beta: 4 older failover logs (CNY only, 360 micros each).
		mkLog("cmp-p2-1", base.Add(-10*time.Minute), "pol-beta", "Beta Old", "failover", 503, StatusUpstreamError, "", nil, 0, 0, 0, []AttemptRow{
			mkAttempt(1, uC, 503, "response", false, nil, 100, 10, 0),
		}),
		mkLog("cmp-p2-2", base.Add(-10*time.Minute+10*time.Second), "pol-beta", "Beta Old", "failover", 503, StatusUpstreamError, "", nil, 0, 0, 0, []AttemptRow{
			mkAttempt(1, uC, 503, "response", false, nil, 100, 10, 0),
		}),
		mkLog("cmp-p2-3", base.Add(-10*time.Minute+20*time.Second), "pol-beta", "Beta Old", "failover", 503, StatusUpstreamError, "", nil, 0, 0, 0, []AttemptRow{
			mkAttempt(1, uC, 503, "response", false, nil, 100, 10, 0),
		}),
		mkLog("cmp-p2-4", base.Add(-10*time.Minute+30*time.Second), "pol-beta", "Beta Old", "failover", 503, StatusUpstreamError, "", nil, 0, 0, 0, []AttemptRow{
			mkAttempt(1, uC, 503, "response", false, nil, 100, 10, 0),
		}),
		// Latest Beta log: renamed policy/mode, mixed CNY+USD currencies, 3 attempts
		// (360 + 1210 + 0 = 1570 micros). Top-level token columns intentionally 0.
		mkLog("cmp-p2-5", base.Add(10*time.Minute), "pol-beta", "Beta Latest", "round_robin", 503, StatusUpstreamError, "", nil, 0, 0, 0, []AttemptRow{
			mkAttempt(1, uC, 503, "response", true, nil, 100, 10, 0),
			mkAttempt(2, uA, 503, "response", false, nil, 1000, 100, 0),
			mkAttempt(3, uD, 503, "transport", false, nil, 50, 5, 0),
		}),
		// Log without policy_id (NULL in DB) must never appear in comparison.
		mkLog("cmp-no-policy", base.Add(20*time.Minute), "", "No Policy", "failover", 200, StatusSuccess, "", comparisonPtr(int64(10)), 10, 5, 0, nil),
	}
	writeIntegrationLogs(t, repo, logs)

	// Unfiltered: ordered by requests DESC, policy_id ASC (Beta 5, Alpha 4; NULL policy excluded).
	all, err := repo.PolicyComparison(ctx, Filter{})
	if err != nil {
		t.Fatalf("PolicyComparison all: %v", err)
	}
	if len(all) != 2 || all[0].PolicyID != "pol-beta" || all[1].PolicyID != "pol-alpha" {
		t.Fatalf("unfiltered order/ids = %#v", all)
	}

	beta := all[0]
	if beta.PolicyName != "Beta Latest" || beta.Mode != "round_robin" || beta.Requests != 5 {
		t.Fatalf("beta identity/requests = %+v", beta)
	}
	assertFloatPtrEqual(t, "beta.SuccessRate", beta.SuccessRate, comparisonPtr(0.0))
	assertFloatPtrEqual(t, "beta.RetryRate", beta.RetryRate, comparisonPtr(0.2))
	assertFloatPtrEqual(t, "beta.SwitchRate", beta.SwitchRate, comparisonPtr(0.2))
	assertFloatPtrEqual(t, "beta.TTFBP50MS", beta.TTFBP50MS, nil)
	assertFloatPtrEqual(t, "beta.TTFBP95MS", beta.TTFBP95MS, nil)
	if beta.EstimatedCostMicros != 0 || beta.Currency != "" ||
		beta.InputTokens != 0 || beta.OutputTokens != 0 || beta.CacheReadTokens != 0 {
		t.Fatalf("beta cost/currency/tokens = %+v", beta)
	}
	assertCurrencyCosts(t, "beta.Costs", beta.Costs, []PolicyCurrencyCost{
		{Currency: "CNY", EstimatedCostMicros: 1800, EstimatedCacheSavingsMicros: 0, CacheReadTokens: 0},
		{Currency: "USD", EstimatedCostMicros: 1210, EstimatedCacheSavingsMicros: 0, CacheReadTokens: 0},
	})
	assertFloatPtrEqual(t, "beta.CacheHitRate", beta.CacheHitRate, nil)

	alpha := all[1]
	if alpha.PolicyName != "Alpha" || alpha.Mode != "adaptive" || alpha.Requests != 4 {
		t.Fatalf("alpha identity/requests = %+v", alpha)
	}
	assertFloatPtrEqual(t, "alpha.SuccessRate", alpha.SuccessRate, comparisonPtr(0.5))
	assertFloatPtrEqual(t, "alpha.RetryRate", alpha.RetryRate, comparisonPtr(0.5))
	assertFloatPtrEqual(t, "alpha.SwitchRate", alpha.SwitchRate, comparisonPtr(0.5))
	assertFloatPtrEqual(t, "alpha.TTFBP50MS", alpha.TTFBP50MS, comparisonPtr(200.0))
	assertFloatPtrEqual(t, "alpha.TTFBP95MS", alpha.TTFBP95MS, comparisonPtr(290.0))
	if alpha.EstimatedCostMicros != 9160 || alpha.Currency != "USD" ||
		alpha.InputTokens != 3500 || alpha.OutputTokens != 450 || alpha.CacheReadTokens != 300 {
		t.Fatalf("alpha cost/currency/tokens = %+v", alpha)
	}
	assertCurrencyCosts(t, "alpha.Costs", alpha.Costs, []PolicyCurrencyCost{
		{Currency: "USD", EstimatedCostMicros: 9160, EstimatedCacheSavingsMicros: 100, CacheReadTokens: 800},
	})
	assertFloatPtrEqual(t, "alpha.CacheHitRate", alpha.CacheHitRate, comparisonPtr(float64(300)/float64(3800)))

	// f.PolicyID filter.
	onlyAlpha, err := repo.PolicyComparison(ctx, Filter{PolicyID: "pol-alpha"})
	if err != nil || len(onlyAlpha) != 1 || onlyAlpha[0].Requests != 4 || onlyAlpha[0].EstimatedCostMicros != 9160 {
		t.Fatalf("PolicyID filter = %+v err=%v", onlyAlpha, err)
	}

	// From/To filter with exclusive To boundary (Req3 at base+120s excluded when To == base+120s).
	windowed, err := repo.PolicyComparison(ctx, Filter{
		PolicyID: "pol-alpha", From: base.Add(30 * time.Second), To: base.Add(120 * time.Second),
	})
	if err != nil || len(windowed) != 1 {
		t.Fatalf("windowed rows=%+v err=%v", windowed, err)
	}
	w := windowed[0]
	if w.Requests != 1 || w.EstimatedCostMicros != 5220 || w.Currency != "USD" ||
		w.InputTokens != 2000 || w.OutputTokens != 300 || w.CacheReadTokens != 0 {
		t.Fatalf("windowed row = %+v", w)
	}
	assertCurrencyCosts(t, "w.Costs", w.Costs, []PolicyCurrencyCost{
		{Currency: "USD", EstimatedCostMicros: 5220, EstimatedCacheSavingsMicros: 0, CacheReadTokens: 0},
	})
	assertFloatPtrEqual(t, "w.SuccessRate", w.SuccessRate, comparisonPtr(1.0))
	assertFloatPtrEqual(t, "w.RetryRate", w.RetryRate, comparisonPtr(0.0))
	assertFloatPtrEqual(t, "w.SwitchRate", w.SwitchRate, comparisonPtr(0.0))
	assertFloatPtrEqual(t, "w.TTFBP50MS", w.TTFBP50MS, comparisonPtr(200.0))
	assertFloatPtrEqual(t, "w.TTFBP95MS", w.TTFBP95MS, comparisonPtr(200.0))
	assertFloatPtrEqual(t, "w.CacheHitRate", w.CacheHitRate, comparisonPtr(0.0))

	// status_class filter composes with filterWhere and policy_id IS NOT NULL clause.
	byClass, err := repo.PolicyComparison(ctx, Filter{StatusClass: StatusUpstreamError})
	if err != nil || len(byClass) != 2 || byClass[0].PolicyID != "pol-beta" || byClass[1].PolicyID != "pol-alpha" {
		t.Fatalf("status_class filter = %+v err=%v", byClass, err)
	}
	if byClass[0].Requests != 5 || byClass[1].Requests != 1 || byClass[1].EstimatedCostMicros != 2320 {
		t.Fatalf("status_class filtered metrics = %+v", byClass)
	}
	assertCurrencyCosts(t, "byClass[0].Costs", byClass[0].Costs, []PolicyCurrencyCost{
		{Currency: "CNY", EstimatedCostMicros: 1800, EstimatedCacheSavingsMicros: 0, CacheReadTokens: 0},
		{Currency: "USD", EstimatedCostMicros: 1210, EstimatedCacheSavingsMicros: 0, CacheReadTokens: 0},
	})
	assertCurrencyCosts(t, "byClass[1].Costs", byClass[1].Costs, []PolicyCurrencyCost{
		{Currency: "USD", EstimatedCostMicros: 2320, EstimatedCacheSavingsMicros: 0, CacheReadTokens: 600},
	})

	// UpstreamID filter exercises filterWhere's EXISTS subquery with alias l/a.
	byUpstream, err := repo.PolicyComparison(ctx, Filter{UpstreamID: uB})
	if err != nil || len(byUpstream) != 1 || byUpstream[0].PolicyID != "pol-alpha" {
		t.Fatalf("upstream filter = %+v err=%v", byUpstream, err)
	}
	u := byUpstream[0]
	if u.Requests != 2 || u.InputTokens != 2500 || u.OutputTokens != 350 || u.CacheReadTokens != 100 || u.EstimatedCostMicros != 7540 {
		t.Fatalf("upstream filtered row = %+v", u)
	}
	assertCurrencyCosts(t, "u.Costs", u.Costs, []PolicyCurrencyCost{
		{Currency: "USD", EstimatedCostMicros: 7540, EstimatedCacheSavingsMicros: 0, CacheReadTokens: 600},
	})
	assertFloatPtrEqual(t, "u.SuccessRate", u.SuccessRate, comparisonPtr(0.5))
	assertFloatPtrEqual(t, "u.TTFBP50MS", u.TTFBP50MS, comparisonPtr(250.0))
	assertFloatPtrEqual(t, "u.TTFBP95MS", u.TTFBP95MS, comparisonPtr(295.0))
	assertFloatPtrEqual(t, "u.CacheHitRate", u.CacheHitRate, comparisonPtr(float64(100)/float64(2600)))

	// range=7d resolves via ParseFilterAt to From/To and filters the latest Beta row out.
	range7d, err := ParseFilterAt(url.Values{"range": {"7d"}, "tz": {"UTC"}}, base.Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	rangedRows, err := repo.PolicyComparison(ctx, range7d)
	if err != nil || len(rangedRows) != 2 {
		t.Fatalf("range=7d rows=%+v err=%v", rangedRows, err)
	}
	// Both policies now have 4 requests -> tie-break by policy_id ASC ("pol-alpha" < "pol-beta").
	if rangedRows[0].PolicyID != "pol-alpha" || rangedRows[0].Requests != 4 ||
		rangedRows[1].PolicyID != "pol-beta" || rangedRows[1].Requests != 4 {
		t.Fatalf("range=7d tie-break order = %+v", rangedRows)
	}
	betaOld := rangedRows[1]
	if betaOld.PolicyName != "Beta Old" || betaOld.Mode != "failover" || betaOld.Currency != "CNY" || betaOld.EstimatedCostMicros != 1440 {
		t.Fatalf("range=7d beta old row = %+v", betaOld)
	}
	assertCurrencyCosts(t, "betaOld.Costs", betaOld.Costs, []PolicyCurrencyCost{
		{Currency: "CNY", EstimatedCostMicros: 1440, EstimatedCacheSavingsMicros: 0, CacheReadTokens: 0},
	})
	assertFloatPtrEqual(t, "betaOld.RetryRate", betaOld.RetryRate, comparisonPtr(0.0))
	assertFloatPtrEqual(t, "betaOld.SwitchRate", betaOld.SwitchRate, comparisonPtr(0.0))

	// range=all includes everything; range=today on the next day returns non-nil empty slice.
	rangeAll, err := ParseFilterAt(url.Values{"range": {"all"}}, base.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	allRows, err := repo.PolicyComparison(ctx, rangeAll)
	if err != nil || len(allRows) != 2 {
		t.Fatalf("range=all rows=%+v err=%v", allRows, err)
	}
	todayNextDay, err := ParseFilterAt(url.Values{"range": {"today"}, "tz": {"UTC"}}, base.AddDate(0, 0, 1).Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	noneRows, err := repo.PolicyComparison(ctx, todayNextDay)
	if err != nil || noneRows == nil || len(noneRows) != 0 {
		t.Fatalf("range=today next day rows=%#v err=%v", noneRows, err)
	}

	// RetryRate uses l.attempts > 1 while SwitchRate uses request_attempts.retried.
	if _, err := st.Pool().Exec(ctx, `UPDATE request_attempts SET retried = false WHERE request_id = 'cmp-p1-3'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `UPDATE request_logs SET attempts = 1 WHERE id IN ('cmp-p1-1', 'cmp-p1-3')`); err != nil {
		t.Fatal(err)
	}
	diverged, err := repo.PolicyComparison(ctx, Filter{PolicyID: "pol-alpha"})
	if err != nil || len(diverged) != 1 {
		t.Fatalf("diverged query rows=%+v err=%v", diverged, err)
	}
	assertFloatPtrEqual(t, "diverged.RetryRate", diverged[0].RetryRate, comparisonPtr(0.0))
	assertFloatPtrEqual(t, "diverged.SwitchRate", diverged[0].SwitchRate, comparisonPtr(0.25))

	// Empty result must be non-nil empty slice marshaling to [].
	empty, err := repo.PolicyComparison(ctx, Filter{PolicyID: "missing-policy"})
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty comparison = %#v err=%v", empty, err)
	}
	if encoded, err := json.Marshal(empty); err != nil || string(encoded) != "[]" {
		t.Fatalf("empty comparison JSON = %s err=%v", encoded, err)
	}
}

func assertCurrencyCosts(t *testing.T, label string, got, want []PolicyCurrencyCost) {
	t.Helper()
	if got == nil || len(got) != len(want) {
		t.Fatalf("%s len/nil = %#v, want %d non-nil items", label, got, len(want))
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Currency != w.Currency ||
			math.Abs(g.EstimatedCostMicros-w.EstimatedCostMicros) > 1e-6 ||
			math.Abs(g.EstimatedCacheSavingsMicros-w.EstimatedCacheSavingsMicros) > 1e-6 ||
			g.CacheReadTokens != w.CacheReadTokens {
			t.Fatalf("%s[%d] = %+v, want %+v (all: %+v)", label, i, g, w, got)
		}
	}
}

func TestPolicyComparisonCurrencySavingsAndClamp(t *testing.T) {
	st := testenv.Store(t)
	_ = testenv.RedisRequired(t)
	ctx := context.Background()
	repo := NewRepo(st.Pool())
	now := time.Date(2026, 3, 12, 9, 0, 0, 0, time.UTC)

	mkUp := func(name, routingJSON string) string {
		t.Helper()
		key := "secret-" + name
		up, err := st.CreateUpstream(ctx, domain.UpstreamInput{
			Name: name, Protocol: domain.OpenAIChat, BaseURL: "https://upstream.invalid",
			APIKey: &key, NativeModel: "native-" + name, Enabled: true,
		})
		if err != nil {
			t.Fatalf("CreateUpstream %s: %v", name, err)
		}
		if _, err := st.Pool().Exec(ctx, `UPDATE upstreams SET routing = $2::jsonb WHERE id = $1`, up.ID, routingJSON); err != nil {
			t.Fatalf("set routing %s: %v", name, err)
		}
		return up.ID
	}

	uCheap := mkUp("cs-up-cheap", `{"pricing":{"currency":"USD","input_micros_per_million":1000000,"output_micros_per_million":2000000,"cache_read_micros_per_million":250000}}`)
	uExpCache := mkUp("cs-up-expcache", `{"pricing":{"currency":"CNY","input_micros_per_million":3000000,"output_micros_per_million":2000000,"cache_read_micros_per_million":4000000}}`)
	uNoCurrency := mkUp("cs-up-nocurrency", `{"pricing":{"currency":"","input_micros_per_million":1000000,"cache_read_micros_per_million":100000}}`)

	logs := []RequestLog{
		{
			RequestID: "cs-req-1", CreatedAt: now, Source: "gateway", Protocol: "openai_chat",
			DownstreamID: "ds-cs", PolicyID: "pol-cs", PolicyName: "CS", Mode: "failover",
			Status: 200, StatusClass: StatusSuccess, Stream: true, DurationMS: 50,
			Trace: json.RawMessage(`{"schema":1}`),
			Attempts: []AttemptRow{
				{Seq: 1, UpstreamID: uCheap, UpstreamName: "cheap", StartedAt: now, Status: 200, Committed: true, DurationMS: 20, InputTokens: 1000, CacheReadTokens: 1200},
				{Seq: 2, UpstreamID: uCheap, UpstreamName: "cheap", StartedAt: now.Add(time.Second), Status: 200, Committed: true, DurationMS: 20, InputTokens: 2000, OutputTokens: 100, CacheReadTokens: 400},
				{Seq: 3, UpstreamID: uExpCache, UpstreamName: "exp", StartedAt: now.Add(2 * time.Second), Status: 200, Committed: true, DurationMS: 20, InputTokens: 1000, OutputTokens: 100, CacheReadTokens: 400},
			},
		},
		{
			RequestID: "cs-req-nocur", CreatedAt: now.Add(time.Minute), Source: "gateway", Protocol: "openai_chat",
			DownstreamID: "ds-cs", PolicyID: "pol-cs-nocur", PolicyName: "CS NoCur", Mode: "failover",
			Status: 200, StatusClass: StatusSuccess, Stream: true, DurationMS: 50,
			Trace: json.RawMessage(`{"schema":1}`),
			Attempts: []AttemptRow{
				{Seq: 1, UpstreamID: uNoCurrency, UpstreamName: "nocur", StartedAt: now.Add(time.Minute), Status: 200, Committed: true, DurationMS: 20, InputTokens: 900, CacheReadTokens: 900},
			},
		},
	}
	writeIntegrationLogs(t, repo, logs)

	rows, err := repo.PolicyComparison(ctx, Filter{PolicyID: "pol-cs"})
	if err != nil || len(rows) != 1 {
		t.Fatalf("PolicyComparison pol-cs rows=%+v err=%v", rows, err)
	}
	row := rows[0]
	if row.EstimatedCostMicros != 0 || row.Currency != "" {
		t.Fatalf("multi-currency top-level projection must be zeroed: %+v", row)
	}
	assertCurrencyCosts(t, "row.Costs", row.Costs, []PolicyCurrencyCost{
		{Currency: "CNY", EstimatedCostMicros: 3600, EstimatedCacheSavingsMicros: 0, CacheReadTokens: 400},
		{Currency: "USD", EstimatedCostMicros: 2200, EstimatedCacheSavingsMicros: 1050, CacheReadTokens: 1400},
	})

	noPricing, err := repo.PolicyComparison(ctx, Filter{PolicyID: "pol-cs-nocur"})
	if err != nil || len(noPricing) != 1 {
		t.Fatalf("PolicyComparison no-currency rows=%+v err=%v", noPricing, err)
	}
	if noPricing[0].Costs == nil || len(noPricing[0].Costs) != 0 || noPricing[0].Currency != "" || noPricing[0].EstimatedCostMicros != 0 {
		t.Fatalf("currency='' pricing must not produce a currency bucket: %+v", noPricing[0])
	}
}

func TestBreakdownUpstreamExcludesFailedAttempts(t *testing.T) {
	st := testenv.Store(t)
	_ = testenv.RedisRequired(t)
	ctx := context.Background()
	repo := NewRepo(st.Pool())
	now := time.Date(2026, 3, 11, 8, 0, 0, 0, time.UTC)

	log := RequestLog{
		RequestID: "break-up-1", CreatedAt: now, Source: "gateway", Protocol: "openai_chat",
		Status: 200, StatusClass: StatusSuccess, Stream: true, DurationMS: 100,
		Trace: json.RawMessage(`{"schema":1}`),
		Attempts: []AttemptRow{
			{Seq: 1, UpstreamID: "up-mixed", UpstreamName: "Mixed", StartedAt: now, Status: 200, ErrorKind: "response_interrupted", Committed: true, DurationMS: 20},
			{Seq: 2, UpstreamID: "up-mixed", UpstreamName: "Mixed", StartedAt: now.Add(time.Second), Status: 200, ErrorKind: "", Committed: true, DurationMS: 30},
			{Seq: 3, UpstreamID: "up-mixed", UpstreamName: "Mixed", StartedAt: now.Add(2 * time.Second), Status: 200, ErrorKind: "stream_idle_timeout", Committed: true, DurationMS: 40},
			{Seq: 4, UpstreamID: "up-mixed", UpstreamName: "Mixed", StartedAt: now.Add(3 * time.Second), Status: 200, ErrorKind: "transport", Committed: false, DurationMS: 10},
		},
	}
	writeIntegrationLogs(t, repo, []RequestLog{log})

	rows, err := repo.Breakdown(ctx, Filter{}, DimensionUpstream)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != "up-mixed" || rows[0].Requests != 4 {
		t.Fatalf("upstream breakdown rows = %+v", rows)
	}
	if rows[0].SuccessRate == nil || *rows[0].SuccessRate != float64(1)/float64(4) {
		t.Fatalf("upstream breakdown success rate = %v, want 0.25", rows[0].SuccessRate)
	}
}
