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
	GroupsInserted           int `json:"groups_inserted"`
	GroupsSkipped            int `json:"groups_skipped"`
	UpstreamsInserted        int `json:"upstreams_inserted"`
	UpstreamsSkipped         int `json:"upstreams_skipped"`
	DownstreamsInserted      int `json:"downstreams_inserted"`
	DownstreamsSkipped       int `json:"downstreams_skipped"`
	GroupUpstreamsInserted   int `json:"group_upstreams_inserted"`
	GroupUpstreamsSkipped    int `json:"group_upstreams_skipped"`
	DownstreamGroupsInserted int `json:"downstream_groups_inserted"`
	DownstreamGroupsSkipped  int `json:"downstream_groups_skipped"`
	RuntimeInserted          int `json:"runtime_inserted"`
	RuntimeSkipped           int `json:"runtime_skipped"`
	Modified                 int `json:"modified"`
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
	targetGroups := groupMap(target.Groups)
	targetGroupNames := make(map[string]string, len(target.Groups))
	for _, group := range target.Groups {
		targetGroupNames[group.Name] = group.ID
	}
	for _, group := range source.Groups {
		if id, exists := targetGroupNames[group.Name]; exists && id != group.ID {
			return Result{}, errors.New("migration conflict: group name belongs to another id")
		}
		if existing, exists := targetGroups[group.ID]; exists {
			if !equalGroup(existing, group) {
				return Result{}, errors.New("migration conflict: group id has different content")
			}
			result.GroupsSkipped++
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO groups (id, name, note, enabled, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6)`, group.ID, group.Name, group.Note, group.Enabled, group.CreatedAt, group.UpdatedAt); err != nil {
			return Result{}, errors.New("import PostgreSQL group")
		}
		result.GroupsInserted++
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
		if _, err := tx.Exec(ctx, `INSERT INTO downstreams (id, name, note, enabled, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6)`, downstream.ID, downstream.Name, downstream.Note, downstream.Enabled,
			downstream.CreatedAt, downstream.UpdatedAt); err != nil {
			return Result{}, errors.New("import PostgreSQL downstream")
		}
		result.DownstreamsInserted++
	}

	targetGroupUpstreams := groupUpstreamMap(target.GroupUpstreams)
	for _, binding := range source.GroupUpstreams {
		key := groupUpstreamKey{groupID: binding.GroupID, upstreamID: binding.UpstreamID}
		if existing, exists := targetGroupUpstreams[key]; exists {
			if existing != binding {
				return Result{}, errors.New("migration conflict: group upstream binding has different content")
			}
			result.GroupUpstreamsSkipped++
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO group_upstreams (group_id, upstream_id, enabled, position)
			VALUES ($1, $2, $3, $4)`, binding.GroupID, binding.UpstreamID, binding.Enabled, binding.Position); err != nil {
			return Result{}, errors.New("import PostgreSQL group upstream binding")
		}
		result.GroupUpstreamsInserted++
	}

	targetDownstreamGroups := downstreamGroupMap(target.DownstreamGroups)
	for _, binding := range source.DownstreamGroups {
		key := downstreamGroupKey{downstreamID: binding.DownstreamID, groupID: binding.GroupID}
		if existing, exists := targetDownstreamGroups[key]; exists {
			if existing != binding {
				return Result{}, errors.New("migration conflict: downstream group binding has different content")
			}
			result.DownstreamGroupsSkipped++
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO downstream_groups (downstream_id, group_id, enabled, position)
			VALUES ($1, $2, $3, $4)`, binding.DownstreamID, binding.GroupID, binding.Enabled, binding.Position); err != nil {
			return Result{}, errors.New("import PostgreSQL downstream group binding")
		}
		result.DownstreamGroupsInserted++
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
	groups := groupMap(source.Groups)
	upstreams := upstreamMap(source.Upstreams)
	groupUpstreams := groupUpstreamMap(source.GroupUpstreams)
	downstreams := downstreamMap(source.Downstreams)
	downstreamGroups := downstreamGroupMap(source.DownstreamGroups)
	states := runtimeMap(source.Runtime)
	for id := range groupMap(target.Groups) {
		if _, ok := groups[id]; !ok {
			return errors.New("migration conflict: target contains an extra group")
		}
	}
	for id := range upstreamMap(target.Upstreams) {
		if _, ok := upstreams[id]; !ok {
			return errors.New("migration conflict: target contains an extra upstream")
		}
	}
	for key := range groupUpstreamMap(target.GroupUpstreams) {
		if _, ok := groupUpstreams[key]; !ok {
			return errors.New("migration conflict: target contains an extra group upstream binding")
		}
	}
	for id := range downstreamMap(target.Downstreams) {
		if _, ok := downstreams[id]; !ok {
			return errors.New("migration conflict: target contains an extra downstream")
		}
	}
	for key := range downstreamGroupMap(target.DownstreamGroups) {
		if _, ok := downstreamGroups[key]; !ok {
			return errors.New("migration conflict: target contains an extra downstream group binding")
		}
	}
	for id := range runtimeMap(target.Runtime) {
		if _, ok := states[id]; !ok {
			return errors.New("migration conflict: target contains an extra runtime row")
		}
	}
	return nil
}

func (s *Snapshot) GroupsByID() map[string]domain.Group       { return groupMap(s.Groups) }
func (s *Snapshot) UpstreamsByID() map[string]domain.Upstream { return upstreamMap(s.Upstreams) }
func (s *Snapshot) DownstreamsByID() map[string]domain.Downstream {
	return downstreamMap(s.Downstreams)
}
func (s *Snapshot) RuntimeByID() map[string]domain.Runtime { return runtimeMap(s.Runtime) }

func groupMap(groups []domain.Group) map[string]domain.Group {
	out := make(map[string]domain.Group, len(groups))
	for _, group := range groups {
		out[group.ID] = group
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

type groupUpstreamKey struct {
	groupID    string
	upstreamID string
}

func groupUpstreamMap(bindings []GroupUpstreamBinding) map[groupUpstreamKey]GroupUpstreamBinding {
	out := make(map[groupUpstreamKey]GroupUpstreamBinding, len(bindings))
	for _, binding := range bindings {
		out[groupUpstreamKey{groupID: binding.GroupID, upstreamID: binding.UpstreamID}] = binding
	}
	return out
}

type downstreamGroupKey struct {
	downstreamID string
	groupID      string
}

func downstreamGroupMap(bindings []DownstreamGroupBinding) map[downstreamGroupKey]DownstreamGroupBinding {
	out := make(map[downstreamGroupKey]DownstreamGroupBinding, len(bindings))
	for _, binding := range bindings {
		out[downstreamGroupKey{downstreamID: binding.DownstreamID, groupID: binding.GroupID}] = binding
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
	if len(source.Groups) != len(target.Groups) ||
		len(source.Upstreams) != len(target.Upstreams) ||
		len(source.GroupUpstreams) != len(target.GroupUpstreams) ||
		len(source.Downstreams) != len(target.Downstreams) ||
		len(source.DownstreamGroups) != len(target.DownstreamGroups) ||
		len(source.Runtime) != len(target.Runtime) {
		return errors.New("migration verification failed: table counts differ")
	}
	targetGroups := groupMap(target.Groups)
	for _, group := range source.Groups {
		if existing, ok := targetGroups[group.ID]; !ok || !equalGroup(group, existing) {
			return errors.New("migration verification failed: group fields differ")
		}
	}
	targetUpstreams := upstreamMap(target.Upstreams)
	for _, upstream := range source.Upstreams {
		if existing, ok := targetUpstreams[upstream.ID]; !ok || !equalUpstream(upstream, existing) {
			return errors.New("migration verification failed: upstream fields or headers differ")
		}
	}
	targetGroupUpstreams := groupUpstreamMap(target.GroupUpstreams)
	for _, binding := range source.GroupUpstreams {
		key := groupUpstreamKey{groupID: binding.GroupID, upstreamID: binding.UpstreamID}
		if existing, ok := targetGroupUpstreams[key]; !ok || existing != binding {
			return errors.New("migration verification failed: group upstream binding fields differ")
		}
	}
	targetDownstreams := downstreamMap(target.Downstreams)
	for _, downstream := range source.Downstreams {
		if existing, ok := targetDownstreams[downstream.ID]; !ok || !equalDownstream(downstream, existing) {
			return errors.New("migration verification failed: downstream fields differ")
		}
	}
	targetDownstreamGroups := downstreamGroupMap(target.DownstreamGroups)
	for _, binding := range source.DownstreamGroups {
		key := downstreamGroupKey{downstreamID: binding.DownstreamID, groupID: binding.GroupID}
		if existing, ok := targetDownstreamGroups[key]; !ok || existing != binding {
			return errors.New("migration verification failed: downstream group binding fields differ")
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

func equalGroup(a, b domain.Group) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Note == b.Note && a.Enabled == b.Enabled && a.CreatedAt.Equal(b.CreatedAt) && a.UpdatedAt.Equal(b.UpdatedAt)
}

func equalUpstream(a, b domain.Upstream) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Protocol == b.Protocol && a.BaseURL == b.BaseURL &&
		a.APIKey == b.APIKey && a.NativeModel == b.NativeModel && reflect.DeepEqual(nonNil(a.Headers), nonNil(b.Headers)) &&
		reflect.DeepEqual(nonNilObject(a.Defaults), nonNilObject(b.Defaults)) &&
		reflect.DeepEqual(nonNilObject(a.Overrides), nonNilObject(b.Overrides)) &&
		reflect.DeepEqual(nonNilStrip(a.Strip), nonNilStrip(b.Strip)) &&
		a.Enabled == b.Enabled && a.CreatedAt.Equal(b.CreatedAt) && a.UpdatedAt.Equal(b.UpdatedAt)
}

func equalDownstream(a, b domain.Downstream) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Note == b.Note && a.Enabled == b.Enabled && a.CreatedAt.Equal(b.CreatedAt) && a.UpdatedAt.Equal(b.UpdatedAt)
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

func readTarget(ctx context.Context, tx pgx.Tx) (*Snapshot, error) {
	target := newSnapshot()
	rows, err := tx.Query(ctx, `SELECT id, name, note, enabled, created_at, updated_at FROM groups ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var group domain.Group
		if err := rows.Scan(&group.ID, &group.Name, &group.Note, &group.Enabled, &group.CreatedAt, &group.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		group.CreatedAt, group.UpdatedAt = group.CreatedAt.UTC(), group.UpdatedAt.UTC()
		target.Groups = append(target.Groups, group)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = tx.Query(ctx, `SELECT id, name, protocol, base_url, api_key, native_model,
		headers_json, defaults, overrides, strip, enabled, created_at, updated_at FROM upstreams ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var upstream domain.Upstream
		var protocol string
		var headers, defaults, overrides, strip []byte
		if err := rows.Scan(&upstream.ID, &upstream.Name, &protocol, &upstream.BaseURL, &upstream.APIKey,
			&upstream.NativeModel, &headers, &defaults, &overrides, &strip, &upstream.Enabled, &upstream.CreatedAt, &upstream.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		upstream.Protocol = domain.Protocol(protocol)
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

	rows, err = tx.Query(ctx, `SELECT group_id, upstream_id, enabled, position FROM group_upstreams ORDER BY group_id, upstream_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var binding GroupUpstreamBinding
		if err := rows.Scan(&binding.GroupID, &binding.UpstreamID, &binding.Enabled, &binding.Position); err != nil {
			rows.Close()
			return nil, err
		}
		target.GroupUpstreams = append(target.GroupUpstreams, binding)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = tx.Query(ctx, `SELECT id, name, note, enabled, created_at, updated_at FROM downstreams ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var downstream domain.Downstream
		if err := rows.Scan(&downstream.ID, &downstream.Name, &downstream.Note, &downstream.Enabled,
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

	rows, err = tx.Query(ctx, `SELECT downstream_id, group_id, enabled, position FROM downstream_groups ORDER BY downstream_id, group_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var binding DownstreamGroupBinding
		if err := rows.Scan(&binding.DownstreamID, &binding.GroupID, &binding.Enabled, &binding.Position); err != nil {
			rows.Close()
			return nil, err
		}
		target.DownstreamGroups = append(target.DownstreamGroups, binding)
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
	c.Invalidate(ctx, cache.RoutesKey())
}

// String deliberately contains counts only, never DSNs, upstream keys or headers.
func (r Result) String() string {
	return fmt.Sprintf("groups=%d/%d downstreams=%d/%d upstreams=%d/%d group_upstreams=%d/%d downstream_groups=%d/%d runtime=%d/%d modified=%d",
		r.GroupsInserted, r.GroupsSkipped, r.DownstreamsInserted, r.DownstreamsSkipped,
		r.UpstreamsInserted, r.UpstreamsSkipped, r.GroupUpstreamsInserted, r.GroupUpstreamsSkipped,
		r.DownstreamGroupsInserted, r.DownstreamGroupsSkipped, r.RuntimeInserted, r.RuntimeSkipped, r.Modified)
}
