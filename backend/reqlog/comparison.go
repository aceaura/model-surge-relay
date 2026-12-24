package reqlog

import (
	"context"
	"fmt"
)

// PolicyComparisonRow is one policy's horizontal usage comparison row over the
// filtered time window. Rates and percentiles are nil when undefined.
type PolicyComparisonRow struct {
	PolicyID            string   `json:"policy_id"`
	PolicyName          string   `json:"policy_name"`
	Mode                string   `json:"mode"`
	Requests            int64    `json:"requests"`
	SuccessRate         *float64 `json:"success_rate"`
	RetryRate           *float64 `json:"retry_rate"`
	SwitchRate          *float64 `json:"switch_rate"`
	TTFBP50MS           *float64 `json:"ttfb_p50_ms"`
	TTFBP95MS           *float64 `json:"ttfb_p95_ms"`
	EstimatedCostMicros float64  `json:"estimated_cost_micros"`
	Currency            string   `json:"currency"`
	CacheHitRate        *float64 `json:"cache_hit_rate"`
	InputTokens         int64    `json:"input_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
}

// PolicyComparison aggregates per-policy effectiveness metrics for request_logs
// matching f (including f.PolicyID when set). Attempt-level pricing and currency
// are pre-aggregated per request so joining attempts never fans out request rows.
// Cost is estimated in micros of the upstream-declared currency (per-million
// token prices are scaled by 1e-6; cache price 0/missing falls back to input
// price; request_micros is added only when an upstream row exists).
func (r *Repo) PolicyComparison(ctx context.Context, f Filter) ([]PolicyComparisonRow, error) {
	where, args := filterWhere(f, true, 0)
	if where == "" {
		where = " WHERE "
	} else {
		where += " AND "
	}
	where += "l.policy_id IS NOT NULL AND l.policy_id <> ''"

	query := fmt.Sprintf(`WITH filtered AS (
    SELECT l.id, l.policy_id, l.policy_name, l.mode, l.created_at, l.status_class,
           l.attempts, l.ttfb_ms, l.input_tokens, l.output_tokens, l.cache_read_tokens
    FROM request_logs l%s
),
priced_attempts AS (
    SELECT a.request_id,
           (
               GREATEST(a.input_tokens - COALESCE(a.cache_read_tokens, 0), 0)
                   * COALESCE(NULLIF((u.routing->'pricing'->>'input_micros_per_million')::numeric, 0), 0)
               + COALESCE(a.cache_read_tokens, 0)
                   * COALESCE(NULLIF((u.routing->'pricing'->>'cache_read_micros_per_million')::numeric, 0),
                              COALESCE(NULLIF((u.routing->'pricing'->>'input_micros_per_million')::numeric, 0), 0))
               + COALESCE(a.output_tokens, 0)
                   * COALESCE(NULLIF((u.routing->'pricing'->>'output_micros_per_million')::numeric, 0), 0)
           ) / 1000000.0 AS token_micros,
           CASE WHEN u.id IS NOT NULL
                THEN COALESCE(NULLIF((u.routing->'pricing'->>'request_micros')::numeric, 0), 0)
                ELSE 0
           END AS request_micros
    FROM filtered f
    JOIN request_attempts a ON a.request_id = f.id
    LEFT JOIN upstreams u ON u.id = a.upstream_id
),
request_costs AS (
    SELECT request_id, COALESCE(SUM(token_micros + request_micros), 0) AS micros
    FROM priced_attempts
    GROUP BY request_id
),
policy_currencies AS (
    SELECT f.policy_id,
           COUNT(DISTINCT NULLIF(u.routing->'pricing'->>'currency', '')) AS currency_count,
           MIN(NULLIF(u.routing->'pricing'->>'currency', '')) AS only_currency
    FROM filtered f
    JOIN request_attempts a ON a.request_id = f.id
    LEFT JOIN upstreams u ON u.id = a.upstream_id
    GROUP BY f.policy_id
)
SELECT f.policy_id,
       (array_agg(COALESCE(f.policy_name, '') ORDER BY f.created_at DESC, f.id DESC))[1],
       (array_agg(COALESCE(f.mode, '') ORDER BY f.created_at DESC, f.id DESC))[1],
       COUNT(*)::bigint,
       COUNT(*) FILTER (WHERE f.status_class = 'success')::bigint,
       COUNT(*) FILTER (WHERE f.attempts > 1)::bigint,
       COUNT(*) FILTER (WHERE EXISTS (
           SELECT 1 FROM request_attempts sa WHERE sa.request_id = f.id AND sa.retried = true
       ))::bigint,
       percentile_cont(0.5) WITHIN GROUP (ORDER BY f.ttfb_ms),
       percentile_cont(0.95) WITHIN GROUP (ORDER BY f.ttfb_ms),
       COALESCE(SUM(rc.micros), 0)::float8,
       CASE WHEN COALESCE(MAX(pc.currency_count), 0) = 1
            THEN COALESCE(MAX(pc.only_currency), '')
            ELSE ''
       END,
       COALESCE(SUM(f.input_tokens), 0)::bigint,
       COALESCE(SUM(f.output_tokens), 0)::bigint,
       COALESCE(SUM(f.cache_read_tokens), 0)::bigint
FROM filtered f
LEFT JOIN request_costs rc ON rc.request_id = f.id
LEFT JOIN policy_currencies pc ON pc.policy_id = f.policy_id
GROUP BY f.policy_id
ORDER BY COUNT(*) DESC, f.policy_id`, where)

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make([]PolicyComparisonRow, 0)
	for rows.Next() {
		var row PolicyComparisonRow
		var successes, retried, switched int64
		if err := rows.Scan(&row.PolicyID, &row.PolicyName, &row.Mode, &row.Requests,
			&successes, &retried, &switched, &row.TTFBP50MS, &row.TTFBP95MS,
			&row.EstimatedCostMicros, &row.Currency,
			&row.InputTokens, &row.OutputTokens, &row.CacheReadTokens); err != nil {
			return nil, err
		}
		if row.Requests > 0 {
			row.SuccessRate = ratio(successes, row.Requests)
			row.RetryRate = ratio(retried, row.Requests)
			row.SwitchRate = ratio(switched, row.Requests)
		}
		if denominator := row.InputTokens + row.CacheReadTokens; denominator > 0 {
			row.CacheHitRate = ratio(row.CacheReadTokens, denominator)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}
