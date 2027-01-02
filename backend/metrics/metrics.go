// Package metrics renders zero-dependency Prometheus text exposition.
package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-relay/backend/reqlog"
	logruntime "github.com/aceaura/model-surge-relay/backend/runtime"
)

const (
	seriesWindow  = "15m"
	snapshotTTL   = 5 * time.Second
	degradedTTL   = time.Second
	pgQueryBudget = 1500 * time.Millisecond
)

type WriterStatsProvider interface {
	Stats() reqlog.WriterStats
}

type pricingInfo struct {
	currency      string
	inputMicros   float64
	outputMicros  float64
	cacheMicros   float64
	requestMicros float64
}

type quotaInfo struct {
	rpm, tpm, rpd, tpd float64
}

type upstreamMeta struct {
	pricing pricingInfo
	quota   quotaInfo
}

type policyStat struct {
	id, name, mode             string
	requests, success, retried int64
	switches                   int64
	p50, p95                   *float64
}

type upstreamAttemptStat struct {
	id                             string
	attempts, ok, cooled, switchIn int64
	p50, p95                       *float64
	inputTokens, outputTokens      int64
	cacheReadTokens                int64
}

type usageWindow struct {
	requests, tokens float64
}

type policyUpstreamTokens struct {
	policyID, upstreamID               string
	requests, input, output, cacheRead float64
}

type pgSnapshot struct {
	postgresUp       bool
	complete         bool
	upstreams        map[string]upstreamMeta
	policies         []policyStat
	upstreamAttempts []upstreamAttemptStat
	quotaUsage       map[string]map[string]usageWindow
	policyCostParts  []policyUpstreamTokens
}

type collector struct {
	pool       *pgxpool.Pool
	runtimeMgr *logruntime.Manager
	writer     WriterStatsProvider
	started    time.Time

	pgMu    sync.Mutex
	pgAt    time.Time
	pgTTL   time.Duration
	pgValue pgSnapshot
}

func New(pool *pgxpool.Pool, runtimeMgr *logruntime.Manager, writer WriterStatsProvider, started time.Time) http.Handler {
	if started.IsZero() {
		started = time.Now()
	}
	c := &collector{pool: pool, runtimeMgr: runtimeMgr, writer: writer, started: started}
	return http.HandlerFunc(c.serveHTTP)
}

func (c *collector) serveHTTP(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	writeMetric := func(name, kind, help string, lines []string) {
		if len(lines) == 0 {
			return
		}
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
		for _, line := range lines {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	gauge := func(name string, labels map[string]string, value float64) string {
		return fmt.Sprintf("%s%s %g", name, formatLabels(labels), value)
	}

	writeMetric("msr_up", "gauge", "Whether the Relay process is serving metrics.", []string{"msr_up 1"})
	writeMetric("msr_process_uptime_seconds", "gauge", "Seconds since process metrics initialization.", []string{
		fmt.Sprintf("msr_process_uptime_seconds %.3f", time.Since(c.started).Seconds()),
	})
	writeMetric("msr_go_goroutines", "gauge", "Current number of goroutines.", []string{
		fmt.Sprintf("msr_go_goroutines %d", runtime.NumGoroutine()),
	})

	if c.writer != nil {
		stats := c.writer.Stats()
		writeMetric("msr_reqlog_queue_depth", "gauge", "Queued request log entries not yet persisted.", []string{
			gauge("msr_reqlog_queue_depth", nil, float64(stats.Queued)),
		})
		writeMetric("msr_reqlog_written_total", "counter", "Request log entries written to storage.", []string{
			gauge("msr_reqlog_written_total", nil, float64(stats.Written)),
		})
		writeMetric("msr_reqlog_dropped_total", "counter", "Request log entries dropped because the queue was full.", []string{
			gauge("msr_reqlog_dropped_total", nil, float64(stats.Dropped)),
		})
		writeMetric("msr_reqlog_failed_batches_total", "counter", "Request log batches that failed to persist.", []string{
			gauge("msr_reqlog_failed_batches_total", nil, float64(stats.FailedBatches)),
		})
	}

	if c.runtimeMgr != nil {
		ctx, cancel := context.WithTimeout(r.Context(), pgQueryBudget)
		states, err := c.runtimeMgr.States(ctx)
		cancel()
		if err == nil {
			ids := make([]string, 0, len(states))
			for id := range states {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			var inflight, cooling, remaining, halfOpen, failures, successEWMA, windowMinute []string
			now := time.Now()
			for _, id := range ids {
				state := states[id]
				labels := map[string]string{"upstream_id": id}
				inflight = append(inflight, gauge("msr_upstream_inflight", labels, float64(state.Inflight)))
				cool := 0.0
				remainingSeconds := 0.0
				if state.CoolingUntil != nil && now.Before(*state.CoolingUntil) {
					cool = 1
					remainingSeconds = state.CoolingUntil.Sub(now).Seconds()
				}
				cooling = append(cooling, gauge("msr_upstream_cooldown_active", labels, cool))
				remaining = append(remaining, gauge("msr_upstream_cooldown_remaining_seconds", labels, remainingSeconds))
				half := 0.0
				if state.HalfOpen {
					half = 1
				}
				halfOpen = append(halfOpen, gauge("msr_upstream_half_open", labels, half))
				failures = append(failures, gauge("msr_upstream_consecutive_failures", labels, float64(state.ConsecutiveFailures)))
				rate := 1.0
				if state.SuccessEWMA != nil {
					rate = *state.SuccessEWMA
				}
				successEWMA = append(successEWMA, gauge("msr_upstream_success_ewma", labels, rate))
				if state.WindowUsage != nil {
					windowMinute = append(windowMinute, gauge("msr_upstream_minute_requests", labels, float64(state.WindowUsage.RequestCount)))
				}
			}
			writeMetric("msr_upstream_inflight", "gauge", "In-flight attempts on this instance per upstream.", inflight)
			writeMetric("msr_upstream_cooldown_active", "gauge", "1 when upstream is cooling.", cooling)
			writeMetric("msr_upstream_cooldown_remaining_seconds", "gauge", "Remaining cooldown seconds per upstream (0 when not cooling).", remaining)
			writeMetric("msr_upstream_half_open", "gauge", "1 when upstream cooldown expired and a half-open probe is allowed.", halfOpen)
			writeMetric("msr_upstream_consecutive_failures", "gauge", "Consecutive recorded upstream failures.", failures)
			writeMetric("msr_upstream_success_ewma", "gauge", "Upstream success EWMA (alpha 0.2).", successEWMA)
			writeMetric("msr_upstream_minute_requests", "gauge", "Current minute observed requests per upstream.", windowMinute)
		}
	}

	snap := c.pgSnapshot(r.Context())
	postgresUp := 0.0
	if snap.postgresUp {
		postgresUp = 1
	}
	writeMetric("msr_postgres_up", "gauge", "1 when PostgreSQL responds to a bounded ping, 0 otherwise.", []string{
		gauge("msr_postgres_up", nil, postgresUp),
	})
	snapshotComplete := 0.0
	if snap.complete {
		snapshotComplete = 1
	}
	writeMetric("msr_pg_snapshot_complete", "gauge", "1 when every metrics snapshot query finished without error, 0 when any failed or was cut short; the gauges below may then be missing or partial even though msr_postgres_up is 1.", []string{
		gauge("msr_pg_snapshot_complete", nil, snapshotComplete),
	})

	c.renderPolicyMetrics(writeMetric, gauge, snap)
	c.renderUpstreamWindowMetrics(writeMetric, gauge, snap)

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

func (c *collector) renderPolicyMetrics(writeMetric func(string, string, string, []string), gauge func(string, map[string]string, float64) string, snap pgSnapshot) {
	var requests, successRate, retryRate, switchCount, p50, p95 []string
	for _, p := range snap.policies {
		labels := map[string]string{"policy_id": p.id, "policy_name": p.name, "mode": p.mode, "window": seriesWindow}
		requests = append(requests, gauge("msr_policy_requests", labels, float64(p.requests)))
		if p.requests > 0 {
			successRate = append(successRate, gauge("msr_policy_success_rate", labels, float64(p.success)/float64(p.requests)))
			retryRate = append(retryRate, gauge("msr_policy_retry_rate", labels, float64(p.retried)/float64(p.requests)))
		}
		switchCount = append(switchCount, gauge("msr_policy_switch_count", labels, float64(p.switches)))
		if p.p50 != nil {
			p50 = append(p50, gauge("msr_policy_ttft_p50_ms", labels, *p.p50))
		}
		if p.p95 != nil {
			p95 = append(p95, gauge("msr_policy_ttft_p95_ms", labels, *p.p95))
		}
	}
	writeMetric("msr_policy_requests", "gauge", "Requests in trailing 15m window per policy.", requests)
	writeMetric("msr_policy_success_rate", "gauge", "Share of requests with status_class=success in trailing 15m window.", successRate)
	writeMetric("msr_policy_retry_rate", "gauge", "Share of requests with attempts>1 in trailing 15m window.", retryRate)
	writeMetric("msr_policy_switch_count", "gauge", "Upstream switches (extra attempts beyond the first) in trailing 15m window.", switchCount)
	writeMetric("msr_policy_ttft_p50_ms", "gauge", "P50 request TTFB/TTFT milliseconds in trailing 15m window.", p50)
	writeMetric("msr_policy_ttft_p95_ms", "gauge", "P95 request TTFB/TTFT milliseconds in trailing 15m window.", p95)

	type costKey struct{ policyID, currency string }
	costs := map[costKey]float64{}
	savings := map[costKey]float64{}
	for _, part := range snap.policyCostParts {
		meta, ok := snap.upstreams[part.upstreamID]
		if !ok || meta.pricing.currency == "" {
			continue
		}
		key := costKey{policyID: part.policyID, currency: meta.pricing.currency}
		costs[key] += estimateCostMicros(meta.pricing, part.requests, part.input, part.output, part.cacheRead)
		savings[key] += estimateCacheSavingsMicros(meta.pricing, part.input, part.cacheRead)
	}
	keys := make([]costKey, 0, len(costs))
	for key := range costs {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].policyID != keys[j].policyID {
			return keys[i].policyID < keys[j].policyID
		}
		return keys[i].currency < keys[j].currency
	})
	var costLines, savingsLines []string
	for _, key := range keys {
		labels := map[string]string{"policy_id": key.policyID, "currency": key.currency, "window": seriesWindow}
		costLines = append(costLines, gauge("msr_policy_estimated_cost_micros", labels, costs[key]))
		savingsLines = append(savingsLines, gauge("msr_policy_cache_savings_micros", labels, savings[key]))
	}
	writeMetric("msr_policy_estimated_cost_micros", "gauge", "Estimated declared-price cost in micros per currency (cache price 0 falls back to input price; excludes unpriced upstreams) in trailing 15m window.", costLines)
	writeMetric("msr_policy_cache_savings_micros", "gauge", "Estimated cache savings in micros per currency (max(0, input-cache_price) * cache_read_tokens, cache price 0 falls back to input price yielding 0; declared prices, not vendor bills) in trailing 15m window.", savingsLines)
}

func (c *collector) renderUpstreamWindowMetrics(writeMetric func(string, string, string, []string), gauge func(string, map[string]string, float64) string, snap pgSnapshot) {
	var attempts, successRate, cooled, switchIn, p50, p95, cost, cacheSavings, limit, utilization []string
	ids := make([]string, 0, len(snap.upstreams))
	for id := range snap.upstreams {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		q := snap.upstreams[id].quota
		minuteUsage := snap.quotaUsage[id]["minute"]
		dayUsage := snap.quotaUsage[id]["day"]
		for _, item := range []struct {
			name string
			used float64
			max  float64
		}{
			{"rpm", minuteUsage.requests, q.rpm},
			{"tpm", minuteUsage.tokens, q.tpm},
			{"rpd", dayUsage.requests, q.rpd},
			{"tpd", dayUsage.tokens, q.tpd},
		} {
			if item.max <= 0 {
				continue
			}
			labels := map[string]string{"upstream_id": id, "limit": item.name}
			limit = append(limit, gauge("msr_upstream_quota_limit", labels, item.max))
			utilization = append(utilization, gauge("msr_upstream_quota_utilization_ratio", labels, item.used/item.max))
		}
	}

	for _, u := range snap.upstreamAttempts {
		labels := map[string]string{"upstream_id": u.id, "window": seriesWindow}
		attempts = append(attempts, gauge("msr_upstream_attempts", labels, float64(u.attempts)))
		if u.attempts > 0 {
			successRate = append(successRate, gauge("msr_upstream_attempt_success_rate", labels, float64(u.ok)/float64(u.attempts)))
		}
		cooled = append(cooled, gauge("msr_upstream_cooldown_count", labels, float64(u.cooled)))
		switchIn = append(switchIn, gauge("msr_upstream_switch_in_count", labels, float64(u.switchIn)))
		if u.p50 != nil {
			p50 = append(p50, gauge("msr_upstream_ttft_p50_ms", labels, *u.p50))
		}
		if u.p95 != nil {
			p95 = append(p95, gauge("msr_upstream_ttft_p95_ms", labels, *u.p95))
		}
		if meta, ok := snap.upstreams[u.id]; ok && meta.pricing.currency != "" {
			costLabels := map[string]string{"upstream_id": u.id, "currency": meta.pricing.currency, "window": seriesWindow}
			value := estimateCostMicros(meta.pricing, float64(u.attempts), float64(u.inputTokens), float64(u.outputTokens), float64(u.cacheReadTokens))
			cost = append(cost, gauge("msr_upstream_estimated_cost_micros", costLabels, value))
			cacheSavings = append(cacheSavings, gauge("msr_upstream_cache_savings_micros", costLabels, estimateCacheSavingsMicros(meta.pricing, float64(u.inputTokens), float64(u.cacheReadTokens))))
		}
	}
	sort.Strings(attempts)
	sort.Strings(successRate)
	sort.Strings(cooled)
	sort.Strings(switchIn)
	sort.Strings(p50)
	sort.Strings(p95)
	sort.Strings(cost)
	sort.Strings(cacheSavings)

	writeMetric("msr_upstream_attempts", "gauge", "Executed attempts in trailing 15m window per upstream.", attempts)
	writeMetric("msr_upstream_attempt_success_rate", "gauge", "Share of attempts with empty error_kind in trailing 15m window (200 with stream interruption counts as failure).", successRate)
	writeMetric("msr_upstream_cooldown_count", "gauge", "Attempts that triggered a cooldown in trailing 15m window.", cooled)
	writeMetric("msr_upstream_switch_in_count", "gauge", "Attempts with seq>1 (traffic switched into this upstream after an earlier failed attempt) in trailing 15m window.", switchIn)
	writeMetric("msr_upstream_ttft_p50_ms", "gauge", "P50 attempt TTFB/TTFT milliseconds in trailing 15m window.", p50)
	writeMetric("msr_upstream_ttft_p95_ms", "gauge", "P95 attempt TTFB/TTFT milliseconds in trailing 15m window.", p95)
	writeMetric("msr_upstream_estimated_cost_micros", "gauge", "Estimated declared-price cost in micros per upstream in trailing 15m window (cache price 0 falls back to input price).", cost)
	writeMetric("msr_upstream_cache_savings_micros", "gauge", "Estimated cache savings in micros per upstream per currency (max(0, input-cache_price) * cache_read_tokens, cache price 0 falls back to input price yielding 0) in trailing 15m window.", cacheSavings)
	writeMetric("msr_upstream_quota_limit", "gauge", "Declared local quota limit (requests or tokens for minute/day windows; observed values, not vendor billing quotas).", limit)
	writeMetric("msr_upstream_quota_utilization_ratio", "gauge", "Observed usage divided by declared quota limit (may exceed 1.0; tokens=input+output matching router).", utilization)
}

func estimateCostMicros(p pricingInfo, requests, inputTokens, outputTokens, cacheReadTokens float64) float64 {
	if cacheReadTokens > inputTokens {
		cacheReadTokens = inputTokens
	}
	ordinaryInput := inputTokens - cacheReadTokens
	if ordinaryInput < 0 {
		ordinaryInput = 0
	}
	cachePrice := p.cacheMicros
	if cachePrice == 0 {
		cachePrice = p.inputMicros
	}
	return requests*p.requestMicros +
		(ordinaryInput*p.inputMicros+cacheReadTokens*cachePrice+outputTokens*p.outputMicros)/1e6
}

func estimateCacheSavingsMicros(p pricingInfo, inputTokens, cacheReadTokens float64) float64 {
	if inputTokens <= 0 || cacheReadTokens <= 0 {
		return 0
	}
	if cacheReadTokens > inputTokens {
		cacheReadTokens = inputTokens
	}
	cachePrice := p.cacheMicros
	if cachePrice == 0 {
		cachePrice = p.inputMicros
	}
	diff := p.inputMicros - cachePrice
	if diff <= 0 {
		return 0
	}
	return cacheReadTokens * diff / 1e6
}

// scanAll 遍历一个快照查询的结果。查询失败、扫描失败或迭代中途出错都把快照标记为
// 不完整：残缺结果不能被当成「这段时间没有流量」静默缓存下去。
func (s *pgSnapshot) scanAll(rows pgx.Rows, err error, scan func() error) {
	if err != nil {
		s.complete = false
		return
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(); err != nil {
			s.complete = false
			return
		}
	}
	if rows.Err() != nil {
		s.complete = false
	}
}

func (c *collector) pgSnapshot(ctx context.Context) pgSnapshot {
	if c.pool == nil {
		return pgSnapshot{}
	}
	c.pgMu.Lock()
	defer c.pgMu.Unlock()
	now := time.Now()
	if !c.pgAt.IsZero() && now.Sub(c.pgAt) < c.pgTTL {
		return c.pgValue
	}

	queryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pgQueryBudget)
	defer cancel()

	snap := pgSnapshot{}
	if err := c.pool.QueryRow(queryCtx, `SELECT 1`).Scan(new(int)); err != nil {
		c.pgValue, c.pgTTL, c.pgAt = snap, degradedTTL, now
		return snap
	}
	snap.postgresUp = true
	snap.complete = true

	snap.upstreams = make(map[string]upstreamMeta)
	rows, err := c.pool.Query(queryCtx, `SELECT id, COALESCE(routing, '{}'::jsonb)::text FROM upstreams`)
	snap.scanAll(rows, err, func() error {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		snap.upstreams[id] = parseUpstreamMeta(raw)
		return nil
	})

	nowUTC := time.Now().UTC()
	minuteStart := nowUTC.Truncate(time.Minute)
	dayStart := nowUTC.Truncate(24 * time.Hour)
	snap.quotaUsage = make(map[string]map[string]usageWindow)
	rows, err = c.pool.Query(queryCtx, `SELECT upstream_id, window_kind, request_count, input_tokens, output_tokens
		FROM upstream_usage_windows
		WHERE (window_kind = 'minute' AND window_start = $1) OR (window_kind = 'day' AND window_start = $2)`, minuteStart, dayStart)
	snap.scanAll(rows, err, func() error {
		var upstreamID, kind string
		var requests, inputTokens, outputTokens int64
		if err := rows.Scan(&upstreamID, &kind, &requests, &inputTokens, &outputTokens); err != nil {
			return err
		}
		if snap.quotaUsage[upstreamID] == nil {
			snap.quotaUsage[upstreamID] = make(map[string]usageWindow)
		}
		snap.quotaUsage[upstreamID][kind] = usageWindow{requests: float64(requests), tokens: float64(inputTokens + outputTokens)}
		return nil
	})

	since := nowUTC.Add(-15 * time.Minute)
	rows, err = c.pool.Query(queryCtx, `SELECT COALESCE(l.policy_id, ''),
		COALESCE((array_agg(COALESCE(l.policy_name, '') ORDER BY l.created_at DESC))[1], ''),
		COALESCE((array_agg(COALESCE(l.mode, '') ORDER BY l.created_at DESC))[1], ''),
		COUNT(*),
		COUNT(*) FILTER (WHERE l.status_class = 'success'),
		COUNT(*) FILTER (WHERE l.attempts > 1),
		COALESCE(SUM(GREATEST(l.attempts - 1, 0)), 0)::bigint,
		percentile_cont(0.5) WITHIN GROUP (ORDER BY l.ttfb_ms) FILTER (WHERE l.ttfb_ms IS NOT NULL),
		percentile_cont(0.95) WITHIN GROUP (ORDER BY l.ttfb_ms) FILTER (WHERE l.ttfb_ms IS NOT NULL)
		FROM request_logs l
		WHERE l.created_at >= $1 AND l.policy_id IS NOT NULL AND l.policy_id <> ''
		GROUP BY l.policy_id`, since)
	snap.scanAll(rows, err, func() error {
		var p policyStat
		if err := rows.Scan(&p.id, &p.name, &p.mode, &p.requests, &p.success, &p.retried, &p.switches, &p.p50, &p.p95); err != nil {
			return err
		}
		snap.policies = append(snap.policies, p)
		return nil
	})
	sort.Slice(snap.policies, func(i, j int) bool { return snap.policies[i].id < snap.policies[j].id })

	rows, err = c.pool.Query(queryCtx, `SELECT a.upstream_id, COUNT(*),
		COUNT(*) FILTER (WHERE COALESCE(a.error_kind, '') = ''),
		COUNT(*) FILTER (WHERE a.cooled),
		COUNT(*) FILTER (WHERE a.seq > 1),
		percentile_cont(0.5) WITHIN GROUP (ORDER BY a.ttfb_ms) FILTER (WHERE a.ttfb_ms IS NOT NULL),
		percentile_cont(0.95) WITHIN GROUP (ORDER BY a.ttfb_ms) FILTER (WHERE a.ttfb_ms IS NOT NULL),
		COALESCE(SUM(a.input_tokens), 0)::bigint,
		COALESCE(SUM(a.output_tokens), 0)::bigint,
		COALESCE(SUM(a.cache_read_tokens), 0)::bigint
		FROM request_attempts a
		WHERE a.started_at >= $1
		GROUP BY a.upstream_id`, since)
	snap.scanAll(rows, err, func() error {
		var u upstreamAttemptStat
		if err := rows.Scan(&u.id, &u.attempts, &u.ok, &u.cooled, &u.switchIn, &u.p50, &u.p95, &u.inputTokens, &u.outputTokens, &u.cacheReadTokens); err != nil {
			return err
		}
		snap.upstreamAttempts = append(snap.upstreamAttempts, u)
		return nil
	})

	rows, err = c.pool.Query(queryCtx, `SELECT l.policy_id, a.upstream_id, COUNT(*),
		COALESCE(SUM(a.input_tokens), 0)::float8,
		COALESCE(SUM(a.output_tokens), 0)::float8,
		COALESCE(SUM(a.cache_read_tokens), 0)::float8
		FROM request_attempts a
		JOIN request_logs l ON l.id = a.request_id
		WHERE l.created_at >= $1 AND l.policy_id IS NOT NULL AND l.policy_id <> ''
		GROUP BY l.policy_id, a.upstream_id`, since)
	snap.scanAll(rows, err, func() error {
		var part policyUpstreamTokens
		if err := rows.Scan(&part.policyID, &part.upstreamID, &part.requests, &part.input, &part.output, &part.cacheRead); err != nil {
			return err
		}
		snap.policyCostParts = append(snap.policyCostParts, part)
		return nil
	})

	// 残缺快照仍按完整 TTL 缓存：聚合查询失败通常意味着 PG 已经在过载，缩短 TTL
	// 会把「每 5s 一次重聚合」放大成近乎连续重查（预算 1.5s），反而加重负担。
	// 可见性由 msr_pg_snapshot_complete 负责；PG 不可达那条廉价 ping 失败才用降级 TTL。
	c.pgValue, c.pgTTL, c.pgAt = snap, snapshotTTL, time.Now()
	return snap
}

func parseUpstreamMeta(raw string) upstreamMeta {
	var parsed struct {
		Pricing struct {
			Currency                  string  `json:"currency"`
			InputMicrosPerMillion     float64 `json:"input_micros_per_million"`
			OutputMicrosPerMillion    float64 `json:"output_micros_per_million"`
			CacheReadMicrosPerMillion float64 `json:"cache_read_micros_per_million"`
			RequestMicros             float64 `json:"request_micros"`
		} `json:"pricing"`
		Quota struct {
			RequestsPerMinute float64 `json:"requests_per_minute"`
			TokensPerMinute   float64 `json:"tokens_per_minute"`
			RequestsPerDay    float64 `json:"requests_per_day"`
			TokensPerDay      float64 `json:"tokens_per_day"`
		} `json:"quota"`
	}
	_ = json.Unmarshal([]byte(raw), &parsed)
	return upstreamMeta{
		pricing: pricingInfo{
			currency:      parsed.Pricing.Currency,
			inputMicros:   parsed.Pricing.InputMicrosPerMillion,
			outputMicros:  parsed.Pricing.OutputMicrosPerMillion,
			cacheMicros:   parsed.Pricing.CacheReadMicrosPerMillion,
			requestMicros: parsed.Pricing.RequestMicros,
		},
		quota: quotaInfo{
			rpm: parsed.Quota.RequestsPerMinute,
			tpm: parsed.Quota.TokensPerMinute,
			rpd: parsed.Quota.RequestsPerDay,
			tpd: parsed.Quota.TokensPerDay,
		},
	}
}

func formatLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		value := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(labels[key])
		parts = append(parts, key+`=`+string(rune(34))+value+string(rune(34)))
	}
	return "{" + strings.Join(parts, ",") + "}"
}
