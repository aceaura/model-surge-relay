// Package sqlitemigrate performs the one-way, offline SQLite to PostgreSQL
// migration. The SQLite driver is confined to this package and its tests.
package sqlitemigrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/store"
)

const migrationLock int64 = 0x4d53525f4d494752

type Result struct {
	PoliciesInserted        int `json:"policies_inserted"`
	PoliciesSkipped         int `json:"policies_skipped"`
	UpstreamsInserted       int `json:"upstreams_inserted"`
	UpstreamsSkipped        int `json:"upstreams_skipped"`
	DownstreamsInserted     int `json:"downstreams_inserted"`
	DownstreamsSkipped      int `json:"downstreams_skipped"`
	PolicyUpstreamsInserted int `json:"policy_upstreams_inserted"`
	PolicyUpstreamsSkipped  int `json:"policy_upstreams_skipped"`
	RuntimeInserted         int `json:"runtime_inserted"`
	RuntimeSkipped          int `json:"runtime_skipped"`
	Modified                int `json:"modified"`
}

// Migrate imports one consistent read-only SQLite backup in a single PG data
// transaction. Identical rows are skipped; conflicts and extra target rows are
// never overwritten. The optional cache is invalidated after commit.
func Migrate(ctx context.Context, sqlitePath, pgDSN string, caches ...*cache.Cache) (Result, error) {
	var result Result
	source, err := ReadSnapshot(ctx, sqlitePath)
	if err != nil {
		return result, err
	}
	st, err := store.Open(ctx, pgDSN)
	if err != nil {
		return result, err
	}
	defer st.Close()
	tx, err := st.Pool().BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, migrationLock); err != nil {
		return result, errors.New("lock PostgreSQL migration")
	}
	target, err := readTarget(ctx, tx)
	if err != nil {
		return result, err
	}
	if err := ensureNoExtras(source, target); err != nil {
		return result, err
	}
	if result, err = importRows(ctx, tx, source, target); err != nil {
		return Result{}, err
	}
	committed, err := readTarget(ctx, tx)
	if err != nil {
		return Result{}, err
	}
	if err := verify(source, committed); err != nil {
		return Result{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	if len(caches) > 0 {
		invalidate(context.WithoutCancel(ctx), caches[0])
	}
	return result, nil
}

func importRows(ctx context.Context, tx pgx.Tx, source, target *Snapshot) (Result, error) {
	var result Result
	targetPolicies := policyMap(target.Policies)
	targetPolicyNames := make(map[string]string, len(target.Policies))
	for _, policy := range target.Policies {
		targetPolicyNames[policy.Name] = policy.ID
	}
	for _, policy := range source.Policies {
		if id, exists := targetPolicyNames[policy.Name]; exists && id != policy.ID {
			return Result{}, errors.New("migration conflict: policy name belongs to another id")
		}
		if existing, exists := targetPolicies[policy.ID]; exists {
			if !equalPolicy(existing, policy) {
				return Result{}, errors.New("migration conflict: policy id has different content")
			}
			result.PoliciesSkipped++
			continue
		}
		custom, err := encodePolicyConfig(policy.Config)
		if err != nil {
			return Result{}, errors.New("encode policy strategy config for migration")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO policies (id, name, note, enabled, mode, custom, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8)`, policy.ID, policy.Name, policy.Note, policy.Enabled,
			policy.Mode, custom, policy.CreatedAt, policy.UpdatedAt); err != nil {
			return Result{}, errors.New("import PostgreSQL policy")
		}
		result.PoliciesInserted++
	}

	targetUpstreams := upstreamMap(target.Upstreams)
	for _, upstream := range source.Upstreams {
		if existing, exists := targetUpstreams[upstream.ID]; exists {
			if !equalUpstream(existing, upstream) {
				return Result{}, errors.New("migration conflict: upstream id has different content")
			}
			result.UpstreamsSkipped++
			continue
		}
		headers, err := json.Marshal(nonNil(upstream.Headers))
		if err != nil {
			return Result{}, errors.New("encode upstream headers for migration")
		}
		defaults, err := json.Marshal(nonNilObject(upstream.Defaults))
		if err != nil {
			return Result{}, errors.New("encode upstream defaults for migration")
		}
		overrides, err := json.Marshal(nonNilObject(upstream.Overrides))
		if err != nil {
			return Result{}, errors.New("encode upstream overrides for migration")
		}
		strip, err := json.Marshal(nonNilStrip(upstream.Strip))
		if err != nil {
			return Result{}, errors.New("encode upstream strip for migration")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO upstreams
			(id, name, protocol, base_url, api_key, native_model, headers_json, defaults, overrides, strip, enabled, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9::jsonb, $10::jsonb, $11, $12, $13)`,
			upstream.ID, upstream.Name, upstream.Protocol, upstream.BaseURL, upstream.APIKey, upstream.NativeModel,
			string(headers), string(defaults), string(overrides), string(strip), upstream.Enabled, upstream.CreatedAt, upstream.UpdatedAt); err != nil {
			return Result{}, errors.New("import PostgreSQL upstream")
		}
		result.UpstreamsInserted++
	}

	targetDownstreams := downstreamMap(target.Downstreams)
	targetDownstreamNames := make(map[string]string, len(target.Downstreams))
	for _, downstream := range target.Downstreams {
		targetDownstreamNames[downstream.Name] = downstream.ID
	}
	for _, downstream := range source.Downstreams {
		if id, exists := targetDownstreamNames[downstream.Name]; exists && id != downstream.ID {
			return Result{}, errors.New("migration conflict: downstream name belongs to another id")
		}
		if existing, exists := targetDownstreams[downstream.ID]; exists {
			if !equalDownstream(existing, downstream) {
				return Result{}, errors.New("migration conflict: downstream id has different content")
			}
			result.DownstreamsSkipped++
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO downstreams (id, name, note, enabled, policy_id, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, downstream.ID, downstream.Name, downstream.Note, downstream.Enabled,
			downstream.PolicyID, downstream.CreatedAt, downstream.UpdatedAt); err != nil {
			return Result{}, errors.New("import PostgreSQL downstream")
		}
		result.DownstreamsInserted++
	}

	targetPolicyUpstreams := policyUpstreamMap(target.PolicyUpstreams)
	for _, binding := range source.PolicyUpstreams {
		key := policyUpstreamKey{policyID: binding.PolicyID, upstreamID: binding.UpstreamID}
		if existing, exists := targetPolicyUpstreams[key]; exists {
			if existing != binding {
				return Result{}, errors.New("migration conflict: policy upstream binding has different content")
			}
			result.PolicyUpstreamsSkipped++
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO policy_upstreams (policy_id, upstream_id, enabled, weight, position)
			VALUES ($1, $2, $3, $4, $5)`, binding.PolicyID, binding.UpstreamID, binding.Enabled, binding.Weight, binding.Position); err != nil {
			return Result{}, errors.New("import PostgreSQL policy upstream binding")
		}
		result.PolicyUpstreamsInserted++
	}

	targetRuntime := runtimeMap(target.Runtime)
	for _, state := range source.Runtime {
		if existing, exists := targetRuntime[state.UpstreamID]; exists {
			if !equalRuntime(existing, state) {
				return Result{}, errors.New("migration conflict: runtime id has different content")
			}
			result.RuntimeSkipped++
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO upstream_runtime
			(upstream_id, cooling_until, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, state.UpstreamID, state.CoolingUntil, state.ConsecutiveFailures,
			state.Usage.InputTokens, state.Usage.OutputTokens, state.Usage.CacheReadTokens, state.Usage.RequestCount, state.UpdatedAt); err != nil {
			return Result{}, errors.New("import PostgreSQL upstream runtime")
		}
		result.RuntimeInserted++
	}
	return result, nil
}

func ensureNoExtras(source, target *Snapshot) error {
	policies := policyMap(source.Policies)
	upstreams := upstreamMap(source.Upstreams)
	policyUpstreams := policyUpstreamMap(source.PolicyUpstreams)
	downstreams := downstreamMap(source.Downstreams)
	states := runtimeMap(source.Runtime)
	for id := range policyMap(target.Policies) {
		if _, ok := policies[id]; !ok {
			return errors.New("migration conflict: target contains an extra policy")
		}
	}
	for id := range upstreamMap(target.Upstreams) {
		if _, ok := upstreams[id]; !ok {
			return errors.New("migration conflict: target contains an extra upstream")
		}
	}
	for key := range policyUpstreamMap(target.PolicyUpstreams) {
		if _, ok := policyUpstreams[key]; !ok {
			return errors.New("migration conflict: target contains an extra policy upstream binding")
		}
	}
	for id := range downstreamMap(target.Downstreams) {
		if _, ok := downstreams[id]; !ok {
			return errors.New("migration conflict: target contains an extra downstream")
		}
	}
	for id := range runtimeMap(target.Runtime) {
		if _, ok := states[id]; !ok {
			return errors.New("migration conflict: target contains an extra runtime row")
		}
	}
	return nil
}

func (s *Snapshot) PoliciesByID() map[string]domain.Policy    { return policyMap(s.Policies) }
func (s *Snapshot) UpstreamsByID() map[string]domain.Upstream { return upstreamMap(s.Upstreams) }
func (s *Snapshot) DownstreamsByID() map[string]domain.Downstream {
	return downstreamMap(s.Downstreams)
}
func (s *Snapshot) RuntimeByID() map[string]domain.Runtime { return runtimeMap(s.Runtime) }

func policyMap(policies []domain.Policy) map[string]domain.Policy {
	out := make(map[string]domain.Policy, len(policies))
	for _, policy := range policies {
		out[policy.ID] = policy
	}
	return out
}

func upstreamMap(upstreams []domain.Upstream) map[string]domain.Upstream {
	out := make(map[string]domain.Upstream, len(upstreams))
	for _, upstream := range upstreams {
		out[upstream.ID] = upstream
	}
	return out
}

func downstreamMap(downstreams []domain.Downstream) map[string]domain.Downstream {
	out := make(map[string]domain.Downstream, len(downstreams))
	for _, downstream := range downstreams {
		out[downstream.ID] = downstream
	}
	return out
}

type policyUpstreamKey struct {
	policyID   string
	upstreamID string
}

func policyUpstreamMap(bindings []PolicyUpstreamBinding) map[policyUpstreamKey]PolicyUpstreamBinding {
	out := make(map[policyUpstreamKey]PolicyUpstreamBinding, len(bindings))
	for _, binding := range bindings {
		out[policyUpstreamKey{policyID: binding.PolicyID, upstreamID: binding.UpstreamID}] = binding
	}
	return out
}

func runtimeMap(states []domain.Runtime) map[string]domain.Runtime {
	out := make(map[string]domain.Runtime, len(states))
	for _, state := range states {
		out[state.UpstreamID] = state
	}
	return out
}

func verify(source, target *Snapshot) error {
	if len(source.Policies) != len(target.Policies) ||
		len(source.Upstreams) != len(target.Upstreams) ||
		len(source.PolicyUpstreams) != len(target.PolicyUpstreams) ||
		len(source.Downstreams) != len(target.Downstreams) ||
		len(source.Runtime) != len(target.Runtime) {
		return errors.New("migration verification failed: table counts differ")
	}
	targetPolicies := policyMap(target.Policies)
	for _, policy := range source.Policies {
		if existing, ok := targetPolicies[policy.ID]; !ok || !equalPolicy(policy, existing) {
			return errors.New("migration verification failed: policy fields differ")
		}
	}
	targetUpstreams := upstreamMap(target.Upstreams)
	for _, upstream := range source.Upstreams {
		if existing, ok := targetUpstreams[upstream.ID]; !ok || !equalUpstream(upstream, existing) {
			return errors.New("migration verification failed: upstream fields or headers differ")
		}
	}
	targetPolicyUpstreams := policyUpstreamMap(target.PolicyUpstreams)
	for _, binding := range source.PolicyUpstreams {
		key := policyUpstreamKey{policyID: binding.PolicyID, upstreamID: binding.UpstreamID}
		if existing, ok := targetPolicyUpstreams[key]; !ok || existing != binding {
			return errors.New("migration verification failed: policy upstream binding fields differ")
		}
	}
	targetDownstreams := downstreamMap(target.Downstreams)
	for _, downstream := range source.Downstreams {
		if existing, ok := targetDownstreams[downstream.ID]; !ok || !equalDownstream(downstream, existing) {
			return errors.New("migration verification failed: downstream fields differ")
		}
	}
	var sourceTotals, targetTotals domain.Usage
	for _, state := range source.Runtime {
		sourceTotals = add(sourceTotals, state.Usage)
	}
	for _, state := range target.Runtime {
		targetTotals = add(targetTotals, state.Usage)
	}
	targetRuntime := runtimeMap(target.Runtime)
	for _, state := range source.Runtime {
		existing, ok := targetRuntime[state.UpstreamID]
		if !ok || !equalRuntime(state, existing) || state.Usage != existing.Usage {
			return errors.New("migration verification failed: runtime fields or per-row sums differ")
		}
	}
	if sourceTotals != targetTotals {
		return errors.New("migration verification failed: global usage sums differ")
	}
	return nil
}

func add(a, b domain.Usage) domain.Usage {
	return domain.Usage{InputTokens: a.InputTokens + b.InputTokens, OutputTokens: a.OutputTokens + b.OutputTokens,
		CacheReadTokens: a.CacheReadTokens + b.CacheReadTokens, RequestCount: a.RequestCount + b.RequestCount}
}

func equalPolicy(a, b domain.Policy) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Note == b.Note && a.Enabled == b.Enabled &&
		a.Mode == b.Mode && reflect.DeepEqual(a.Config, b.Config) &&
		a.CreatedAt.Equal(b.CreatedAt) && a.UpdatedAt.Equal(b.UpdatedAt)
}

func equalUpstream(a, b domain.Upstream) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Protocol == b.Protocol && a.BaseURL == b.BaseURL &&
		a.APIKey == b.APIKey && a.NativeModel == b.NativeModel && reflect.DeepEqual(a.Routing, b.Routing) &&
		reflect.DeepEqual(nonNil(a.Headers), nonNil(b.Headers)) &&
		reflect.DeepEqual(nonNilObject(a.Defaults), nonNilObject(b.Defaults)) &&
		reflect.DeepEqual(nonNilObject(a.Overrides), nonNilObject(b.Overrides)) &&
		reflect.DeepEqual(nonNilStrip(a.Strip), nonNilStrip(b.Strip)) &&
		a.Enabled == b.Enabled && a.CreatedAt.Equal(b.CreatedAt) && a.UpdatedAt.Equal(b.UpdatedAt)
}

func equalDownstream(a, b domain.Downstream) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Note == b.Note && a.Enabled == b.Enabled &&
		a.PolicyID == b.PolicyID && a.CreatedAt.Equal(b.CreatedAt) && a.UpdatedAt.Equal(b.UpdatedAt)
}

func equalRuntime(a, b domain.Runtime) bool {
	return a.UpstreamID == b.UpstreamID && equalOptionalTime(a.CoolingUntil, b.CoolingUntil) && a.ConsecutiveFailures == b.ConsecutiveFailures &&
		a.Usage == b.Usage && a.UpdatedAt.Equal(b.UpdatedAt)
}

func equalOptionalTime(a, b *time.Time) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Equal(*b)
}

func nonNil(headers map[string]string) map[string]string {
	if headers == nil {
		return map[string]string{}
	}
	return headers
}

func nonNilObject(object map[string]any) map[string]any {
	if object == nil {
		return map[string]any{}
	}
	return object
}

func nonNilStrip(strip []string) []string {
	if strip == nil {
		return []string{}
	}
	return strip
}

func encodePolicyConfig(config *domain.StrategyConfig) (any, error) {
	if config == nil {
		return nil, nil
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return nil, err
	}
	return string(raw), nil
}

func readTarget(ctx context.Context, tx pgx.Tx) (*Snapshot, error) {
	target := newSnapshot()
	rows, err := tx.Query(ctx, `SELECT id, name, note, enabled, mode, custom, created_at, updated_at FROM policies ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var policy domain.Policy
		var custom []byte
		if err := rows.Scan(&policy.ID, &policy.Name, &policy.Note, &policy.Enabled, &policy.Mode,
			&custom, &policy.CreatedAt, &policy.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		if len(custom) > 0 {
			var value domain.StrategyConfig
			if err := json.Unmarshal(custom, &value); err != nil {
				rows.Close()
				return nil, errors.New("decode PostgreSQL policy strategy config")
			}
			value.RetryOn = append([]domain.RetryCondition{}, value.RetryOn...)
			policy.Config = &value
		}
		policy.CreatedAt, policy.UpdatedAt = policy.CreatedAt.UTC(), policy.UpdatedAt.UTC()
		target.Policies = append(target.Policies, policy)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = tx.Query(ctx, `SELECT id, name, protocol, base_url, api_key, native_model, routing,
		headers_json, defaults, overrides, strip, enabled, created_at, updated_at FROM upstreams ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var upstream domain.Upstream
		var protocol string
		var headers, defaults, overrides, strip, routing []byte
		if err := rows.Scan(&upstream.ID, &upstream.Name, &protocol, &upstream.BaseURL, &upstream.APIKey,
			&upstream.NativeModel, &routing, &headers, &defaults, &overrides, &strip, &upstream.Enabled, &upstream.CreatedAt, &upstream.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		upstream.Protocol = domain.NormalizeProtocol(domain.Protocol(protocol))
		if err := json.Unmarshal(routing, &upstream.Routing); err != nil {
			rows.Close()
			return nil, errors.New("decode PostgreSQL upstream routing")
		}
		upstream.Routing, err = domain.NormalizeUpstreamRouting(upstream.Routing)
		if err != nil {
			rows.Close()
			return nil, errors.New("decode PostgreSQL upstream routing")
		}
		upstream.Headers = make(map[string]string)
		if err := json.Unmarshal(headers, &upstream.Headers); err != nil {
			rows.Close()
			return nil, errors.New("decode PostgreSQL upstream headers")
		}
		if err := decodeJSONUseNumber(defaults, &upstream.Defaults); err != nil {
			rows.Close()
			return nil, errors.New("decode PostgreSQL upstream defaults")
		}
		if err := decodeJSONUseNumber(overrides, &upstream.Overrides); err != nil {
			rows.Close()
			return nil, errors.New("decode PostgreSQL upstream overrides")
		}
		upstream.Strip = make([]string, 0)
		if err := json.Unmarshal(strip, &upstream.Strip); err != nil {
			rows.Close()
			return nil, errors.New("decode PostgreSQL upstream strip")
		}
		upstream.Defaults, upstream.Overrides = nonNilObject(upstream.Defaults), nonNilObject(upstream.Overrides)
		upstream.CreatedAt, upstream.UpdatedAt = upstream.CreatedAt.UTC(), upstream.UpdatedAt.UTC()
		target.Upstreams = append(target.Upstreams, upstream)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = tx.Query(ctx, `SELECT policy_id, upstream_id, enabled, weight, position FROM policy_upstreams ORDER BY policy_id, upstream_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var binding PolicyUpstreamBinding
		if err := rows.Scan(&binding.PolicyID, &binding.UpstreamID, &binding.Enabled, &binding.Weight, &binding.Position); err != nil {
			rows.Close()
			return nil, err
		}
		target.PolicyUpstreams = append(target.PolicyUpstreams, binding)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = tx.Query(ctx, `SELECT id, name, note, enabled, policy_id, created_at, updated_at FROM downstreams ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var downstream domain.Downstream
		if err := rows.Scan(&downstream.ID, &downstream.Name, &downstream.Note, &downstream.Enabled, &downstream.PolicyID,
			&downstream.CreatedAt, &downstream.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		downstream.CreatedAt, downstream.UpdatedAt = downstream.CreatedAt.UTC(), downstream.UpdatedAt.UTC()
		target.Downstreams = append(target.Downstreams, downstream)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = tx.Query(ctx, `SELECT upstream_id, cooling_until, consecutive_failures,
		input_tokens, output_tokens, cache_read_tokens, request_count, updated_at FROM upstream_runtime ORDER BY upstream_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var state domain.Runtime
		if err := rows.Scan(&state.UpstreamID, &state.CoolingUntil, &state.ConsecutiveFailures, &state.Usage.InputTokens,
			&state.Usage.OutputTokens, &state.Usage.CacheReadTokens, &state.Usage.RequestCount, &state.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		state.UpdatedAt = state.UpdatedAt.UTC()
		if state.CoolingUntil != nil {
			value := state.CoolingUntil.UTC()
			state.CoolingUntil = &value
		}
		target.Runtime = append(target.Runtime, state)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return target, nil
}

func invalidate(ctx context.Context, c *cache.Cache) {
	if c == nil {
		return
	}
	c.Invalidate(ctx, store.RoutesCacheKey)
	// Invalidate every legacy route snapshot during a coordinated offline
	// upgrade; current processes use RoutesCacheKey while older processes may
	// still read v6, v5, v4 or v3 snapshots.
	for _, legacy := range []string{"msr:v7:routes", "msr:v6:routes", "msr:v5:routes", "msr:v4:routes", cache.RoutesKey()} {
		c.Invalidate(ctx, legacy)
	}
}

// String deliberately contains counts only, never DSNs, upstream keys or headers.
func (r Result) String() string {
	return fmt.Sprintf("policies=%d/%d downstreams=%d/%d upstreams=%d/%d policy_upstreams=%d/%d runtime=%d/%d modified=%d",
		r.PoliciesInserted, r.PoliciesSkipped, r.DownstreamsInserted, r.DownstreamsSkipped,
		r.UpstreamsInserted, r.UpstreamsSkipped, r.PolicyUpstreamsInserted, r.PolicyUpstreamsSkipped,
		r.RuntimeInserted, r.RuntimeSkipped, r.Modified)
}
