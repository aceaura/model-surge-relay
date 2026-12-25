package reqlog

import (
	"context"
	"encoding/json"
	"fmt"
)

// PolicyCurrencyCost is the declared-price estimate for one currency bucket of a
// policy. Currencies are never summed together.
type PolicyCurrencyCost struct {
	Currency                    string  `json:"currency"`
	EstimatedCostMicros         float64 `json:"estimated_cost_micros"`
	EstimatedCacheSavingsMicros float64 `json:"estimated_cache_savings_micros"`
	CacheReadTokens             int64   `json:"cache_read_tokens"`
}

// PolicyComparisonRow is one policy's horizontal usage comparison row over the
// filtered time window. Rates and percentiles are nil when undefined.
type PolicyComparisonRow struct {
	PolicyID            string               `json:"policy_id"`
	PolicyName          string               `json:"policy_name"`
	Mode                string               `json:"mode"`
	Requests            int64                `json:"requests"`
	SuccessRate         *float64             `json:"success_rate"`
	RetryRate           *float64             `json:"retry_rate"`
	SwitchRate          *float64             `json:"switch_rate"`
	TTFBP50MS           *float64             `json:"ttfb_p50_ms"`
	TTFBP95MS           *float64             `json:"ttfb_p95_ms"`
	EstimatedCostMicros float64              `json:"estimated_cost_micros"`
	Currency            string               `json:"currency"`
	Costs               []PolicyCurrencyCost `json:"costs"`
	CacheHitRate        *float64             `json:"cache_hit_rate"`
	InputTokens         int64                `json:"input_tokens"`
	OutputTokens        int64                `json:"output_tokens"`
	CacheReadTokens     int64                `json:"cache_read_tokens"`
}

// PolicyComparison aggregates per-policy effectiveness metrics for request_logs
// matching f (including f.PolicyID when set). Attempt-level pricing is aggregated
// per (policy, currency) so joining attempts never fans out request rows and
// multiple currencies are never mixed into one amount. Costs lists every non-empty
// declared currency bucket sorted by currency; the top-level estimated_cost_micros
// and currency fields mirror costs only when len(Costs) == 1 (otherwise 0 and "").
// Cache savings estimate max(0, input_price - effective_cache_price) * cache tokens,
// where effective_cache_price falls back to input_price when 0 (savings 0), and
// cache tokens are clamped to [0, input_tokens].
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
    SELECT f.policy_id,
           COALESCE(NULLIF(u.routing->'pricing'->>'currency', ''), '') AS currency,
           ((
               GREATEST(a.input_tokens - COALESCE(a.cache_read_tokens, 0), 0)
                   * COALESCE(NULLIF((u.routing->'pricing'->>'input_micros_per_million')::numeric, 0), 0)
               + COALESCE(a.cache_read_tokens, 0)
                   * COALESCE(NULLIF((u.routing->'pricing'->>'cache_read_micros_per_million')::numeric, 0),
                              COALESCE(NULLIF((u.routing->'pricing'->>'input_micros_per_million')::numeric, 0), 0))
               + COALESCE(a.output_tokens, 0)
                   * COALESCE(NULLIF((u.routing->'pricing'->>'output_micros_per_million')::numeric, 0), 0)
           ) / 1000000.0
           + CASE WHEN u.id IS NOT NULL
                  THEN COALESCE(NULLIF((u.routing->'pricing'->>'request_micros')::numeric, 0), 0)
                  ELSE 0
             END) AS cost_micros,
           LEAST(GREATEST(COALESCE(a.cache_read_tokens, 0), 0), GREATEST(a.input_tokens, 0))
               * GREATEST(
                   COALESCE(NULLIF((u.routing->'pricing'->>'input_micros_per_million')::numeric, 0), 0)
                   - COALESCE(NULLIF((u.routing->'pricing'->>'cache_read_micros_per_million')::numeric, 0),
                              COALESCE(NULLIF((u.routing->'pricing'->>'input_micros_per_million')::numeric, 0), 0)),
                   0
               ) / 1000000.0 AS savings_micros,
           LEAST(GREATEST(COALESCE(a.cache_read_tokens, 0), 0), GREATEST(a.input_tokens, 0)) AS clamped_cache_tokens
    FROM filtered f
    JOIN request_attempts a ON a.request_id = f.id
    LEFT JOIN upstreams u ON u.id = a.upstream_id
),
currency_rows AS (
    SELECT policy_id, currency,
           SUM(cost_micros) AS cost_micros,
           SUM(savings_micros) AS savings_micros,
           SUM(clamped_cache_tokens)::bigint AS cache_tokens
    FROM priced_attempts
    WHERE currency <> ''
    GROUP BY policy_id, currency
),
currency_agg AS (
    SELECT policy_id,
           jsonb_agg(jsonb_build_object(
               'currency', currency,
               'estimated_cost_micros', cost_micros::float8,
               'estimated_cache_savings_micros', savings_micros::float8,
               'cache_read_tokens', cache_tokens
           ) ORDER BY currency) AS costs_json
    FROM currency_rows
    GROUP BY policy_id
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
       COALESCE(ca.costs_json, '[]'::jsonb),
       COALESCE(SUM(f.input_tokens), 0)::bigint,
       COALESCE(SUM(f.output_tokens), 0)::bigint,
       COALESCE(SUM(f.cache_read_tokens), 0)::bigint
FROM filtered f
LEFT JOIN currency_agg ca ON ca.policy_id = f.policy_id
GROUP BY f.policy_id, ca.costs_json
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
		var costsJSON []byte
		if err := rows.Scan(&row.PolicyID, &row.PolicyName, &row.Mode, &row.Requests,
			&successes, &retried, &switched, &row.TTFBP50MS, &row.TTFBP95MS,
			&costsJSON, &row.InputTokens, &row.OutputTokens, &row.CacheReadTokens); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(costsJSON, &row.Costs); err != nil {
			return nil, fmt.Errorf("decode policy currency costs: %w", err)
		}
		if row.Costs == nil {
			row.Costs = make([]PolicyCurrencyCost, 0)
		}
		if len(row.Costs) == 1 {
			row.Currency = row.Costs[0].Currency
			row.EstimatedCostMicros = row.Costs[0].EstimatedCostMicros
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
