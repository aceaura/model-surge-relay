package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
)

type stubWriter struct{ stats reqlog.WriterStats }

func (w stubWriter) Stats() reqlog.WriterStats { return w.stats }

func TestFormatLabelsEscapesAndSorts(t *testing.T) {
	got := formatLabels(map[string]string{"b": "line\n\"quoted\"\\", "a": "1"})
	want := `{a="1",b="line\n\"quoted\"\\"}`
	if got != want {
		t.Fatalf("formatLabels = %q, want %q", got, want)
	}
	if formatLabels(nil) != "" {
		t.Fatal("nil labels must render empty string")
	}
}

func TestEstimateCostMicrosCacheFallback(t *testing.T) {
	p := pricingInfo{inputMicros: 1_000_000, cacheMicros: 0, outputMicros: 2_000_000, requestMicros: 1000}
	if got := estimateCostMicros(p, 1, 1000, 200, 400); got != 2400 {
		t.Fatalf("fallback cost = %v, want 2400", got)
	}
	p.cacheMicros = 100_000
	if got := estimateCostMicros(p, 1, 1000, 200, 400); got != 2040 {
		t.Fatalf("explicit cache cost = %v, want 2040", got)
	}
	if got := estimateCostMicros(pricingInfo{inputMicros: 1_000_000}, 1, 100, 0, 150); got != 100 {
		t.Fatalf("cache clamp cost = %v, want 100", got)
	}
}

func TestEstimateCacheSavingsMicros(t *testing.T) {
	p := pricingInfo{inputMicros: 1_000_000, cacheMicros: 250_000}
	if got := estimateCacheSavingsMicros(p, 1000, 400); got != 300 {
		t.Fatalf("normal savings = %v, want 300", got)
	}
	if got := estimateCacheSavingsMicros(p, 1000, 1200); got != 750 {
		t.Fatalf("clamped savings = %v, want 750", got)
	}
	p.cacheMicros = 0
	if got := estimateCacheSavingsMicros(p, 1000, 400); got != 0 {
		t.Fatalf("fallback cache price savings = %v, want 0", got)
	}
	p.cacheMicros = 2_000_000
	if got := estimateCacheSavingsMicros(p, 1000, 400); got != 0 {
		t.Fatalf("negative diff savings = %v, want 0", got)
	}
	for _, pair := range [][2]float64{{0, 100}, {-5, 100}, {100, 0}, {100, -20}} {
		if got := estimateCacheSavingsMicros(pricingInfo{inputMicros: 1_000_000, cacheMicros: 1}, pair[0], pair[1]); got != 0 {
			t.Fatalf("non-positive guard (%v,%v) savings = %v, want 0", pair[0], pair[1], got)
		}
	}
}

func TestMetricsWithoutPoolOrRuntime(t *testing.T) {
	handler := New(nil, nil, stubWriter{stats: reqlog.WriterStats{Queued: 3, Written: 11, Dropped: 7, FailedBatches: 2}}, time.Now())
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	lines := lineSet(recorder.Body.String())
	for _, want := range []string{
		"msr_up 1",
		"msr_postgres_up 0",
		"msr_reqlog_queue_depth 3",
		"msr_reqlog_dropped_total 7",
		"msr_reqlog_failed_batches_total 2",
	} {
		if !lines[want] {
			t.Errorf("missing metric line %q in:\n%s", want, recorder.Body.String())
		}
	}
}

func TestMetricsWithPostgresWindowAggregates(t *testing.T) {
	st := testenv.Store(t)
	ctx := context.Background()
	pool := st.Pool()

	for _, row := range []struct {
		id, routing string
	}{
		{"u-a", `{"pricing":{"currency":"USD","input_micros_per_million":1000000,"output_micros_per_million":2000000,"cache_read_micros_per_million":0,"request_micros":1000},"quota":{"requests_per_minute":10,"tokens_per_minute":100000}}`},
		{"u-b", `{"pricing":{"currency":"USD","input_micros_per_million":500000,"output_micros_per_million":500000,"cache_read_micros_per_million":100000,"request_micros":0},"quota":{}}`},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO upstreams
			(id, name, protocol, base_url, native_model, routing, enabled, created_at, updated_at)
			VALUES ($1, $1, 'openai_chat', 'http://127.0.0.1:9', 'm', $2::jsonb, true, now(), now())`, row.id, row.routing); err != nil {
			t.Fatalf("insert upstream %s: %v", row.id, err)
		}
	}

	now := time.Now().UTC()
	logs := []struct {
		id         string
		createdAt  time.Time
		policyID   any
		policyName string
		mode       string
		upstreamID string
		attempts   int
		status     int
		class      string
		errCode    any
		ttfb       int
	}{
		{"req-1", now.Add(-time.Minute), "p-1", "策略一", "cost_first", "u-a", 2, 200, "success", nil, 1200},
		{"req-2", now.Add(-30 * time.Second), "p-1", "策略一", "cost_first", "u-b", 1, 200, "upstream_error", "response_interrupted", 200},
		{"req-3", now.Add(-20 * time.Second), nil, "", "", "u-a", 1, 200, "success", nil, 100},
		{"req-old", now.Add(-20 * time.Minute), "p-1", "策略一", "cost_first", "u-a", 5, 503, "upstream_error", "no_available_upstream", 10},
	}
	for _, l := range logs {
		if _, err := pool.Exec(ctx, `INSERT INTO request_logs
			(id, created_at, source, protocol, policy_id, policy_name, mode, upstream_id, upstream_name,
			 attempts, status, status_class, error_code, ttfb_ms, duration_ms, trace)
			VALUES ($1, $2, 'gateway', 'openai_chat', $3, $4, $5, $6, $6, $7, $8, $9, $10, $11, $11, '{}'::jsonb)`,
			l.id, l.createdAt, l.policyID, l.policyName, l.mode, l.upstreamID, l.attempts, l.status, l.class, l.errCode, l.ttfb); err != nil {
			t.Fatalf("insert log %s: %v", l.id, err)
		}
	}

	attempts := []struct {
		id                 string
		seq                int
		upstreamID         string
		started            time.Time
		ttfb               int
		status             int
		errKind            any
		committed, cooled  bool
		retried            bool
		in, out, cacheRead int64
	}{
		{"req-1", 1, "u-a", now.Add(-time.Minute), 50, 502, "response", false, true, true, 0, 0, 0},
		{"req-1", 2, "u-a", now.Add(-time.Minute).Add(time.Millisecond), 1150, 200, nil, true, false, false, 1000, 200, 400},
		{"req-2", 1, "u-b", now.Add(-30 * time.Second), 200, 200, "response_interrupted", true, false, false, 500, 100, 100},
	}
	for _, a := range attempts {
		if _, err := pool.Exec(ctx, `INSERT INTO request_attempts
			(request_id, seq, upstream_id, upstream_name, started_at, ttfb_ms, duration_ms, status,
			 error_kind, committed, cooled, retried, input_tokens, output_tokens, cache_read_tokens)
			VALUES ($1, $2, $3, $3, $4, $5, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			a.id, a.seq, a.upstreamID, a.started, a.ttfb, a.status, a.errKind, a.committed, a.cooled, a.retried, a.in, a.out, a.cacheRead); err != nil {
			t.Fatalf("insert attempt %s/%d: %v", a.id, a.seq, err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO upstream_usage_windows
		(upstream_id, window_kind, window_start, input_tokens, output_tokens, cache_read_tokens, request_count)
		VALUES ('u-a', 'minute', $1, 100, 50, 20, 5)`, now.Truncate(time.Minute)); err != nil {
		t.Fatalf("insert usage window: %v", err)
	}

	handler := New(pool, nil, nil, time.Now())
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := recorder.Body.String()
	lines := lineSet(body)
	for _, want := range []string{
		"msr_postgres_up 1",
		`msr_policy_requests{mode="cost_first",policy_id="p-1",policy_name="策略一",window="15m"} 2`,
		`msr_policy_success_rate{mode="cost_first",policy_id="p-1",policy_name="策略一",window="15m"} 0.5`,
		`msr_policy_retry_rate{mode="cost_first",policy_id="p-1",policy_name="策略一",window="15m"} 0.5`,
		`msr_policy_switch_count{mode="cost_first",policy_id="p-1",policy_name="策略一",window="15m"} 1`,
		`msr_policy_ttft_p50_ms{mode="cost_first",policy_id="p-1",policy_name="策略一",window="15m"} 700`,
		`msr_upstream_attempts{upstream_id="u-a",window="15m"} 2`,
		`msr_upstream_attempt_success_rate{upstream_id="u-a",window="15m"} 0.5`,
		`msr_upstream_attempt_success_rate{upstream_id="u-b",window="15m"} 0`,
		`msr_upstream_cooldown_count{upstream_id="u-a",window="15m"} 1`,
		`msr_upstream_switch_in_count{upstream_id="u-a",window="15m"} 1`,
		`msr_upstream_estimated_cost_micros{currency="USD",upstream_id="u-a",window="15m"} 3400`,
		`msr_upstream_estimated_cost_micros{currency="USD",upstream_id="u-b",window="15m"} 260`,
		`msr_policy_estimated_cost_micros{currency="USD",policy_id="p-1",window="15m"} 3660`,
		`msr_upstream_cache_savings_micros{currency="USD",upstream_id="u-a",window="15m"} 0`,
		`msr_upstream_cache_savings_micros{currency="USD",upstream_id="u-b",window="15m"} 40`,
		`msr_policy_cache_savings_micros{currency="USD",policy_id="p-1",window="15m"} 40`,
		`msr_upstream_quota_limit{limit="rpm",upstream_id="u-a"} 10`,
		`msr_upstream_quota_utilization_ratio{limit="rpm",upstream_id="u-a"} 0.5`,
		`msr_upstream_quota_utilization_ratio{limit="tpm",upstream_id="u-a"} 0.0015`,
	} {
		if !lines[want] {
			t.Errorf("missing metric line %q", want)
		}
	}

	closed := testenv.Open(t)
	pool2 := closed.Pool()
	closed.Close()
	degraded := New(pool2, nil, nil, time.Now())
	degradedRec := httptest.NewRecorder()
	degraded.ServeHTTP(degradedRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if degradedRec.Code != http.StatusOK || !lineSet(degradedRec.Body.String())["msr_postgres_up 0"] {
		t.Fatalf("closed pool metrics = %d, msr_postgres_up missing", degradedRec.Code)
	}
}

func lineSet(body string) map[string]bool {
	lines := make(map[string]bool)
	for _, line := range strings.Split(body, "\n") {
		if strings.TrimSpace(line) != "" {
			lines[line] = true
		}
	}
	return lines
}
