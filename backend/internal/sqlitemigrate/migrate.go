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
	GroupsInserted  int `json:"groups_inserted"`
	GroupsSkipped   int `json:"groups_skipped"`
	MembersInserted int `json:"members_inserted"`
	MembersSkipped  int `json:"members_skipped"`
	RuntimeInserted int `json:"runtime_inserted"`
	RuntimeSkipped  int `json:"runtime_skipped"`
	Modified        int `json:"modified"`
}

// Migrate imports one consistent read-only SQLite backup in a single PG data
// transaction. Identical rows are skipped; conflicts and extra target rows are
// never overwritten. Optional caches are invalidated key-by-key after commit.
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
		invalidate(context.WithoutCancel(ctx), caches[0], source)
	}
	return result, nil
}

func importRows(ctx context.Context, tx pgx.Tx, source, target *Snapshot) (Result, error) {
	var result Result
	targetGroups := groupMap(target.Groups)
	targetNames := make(map[string]string, len(target.Groups))
	for _, group := range target.Groups {
		targetNames[group.Name] = group.ID
	}
	for _, group := range source.Groups {
		if id, exists := targetNames[group.Name]; exists && id != group.ID {
			return Result{}, errors.New("migration conflict: public group name belongs to another id")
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

	targetMembers := memberMap(target.Members)
	targetMemberNames := make(map[string]string, len(target.Members))
	for _, member := range target.Members {
		targetMemberNames[member.GroupID+"\x00"+member.Name] = member.ID
	}
	for _, member := range source.Members {
		nameKey := member.GroupID + "\x00" + member.Name
		if id, exists := targetMemberNames[nameKey]; exists && id != member.ID {
			return Result{}, errors.New("migration conflict: member name belongs to another id")
		}
		if existing, exists := targetMembers[member.ID]; exists {
			if !equalMember(existing, member) {
				return Result{}, errors.New("migration conflict: member id has different content")
			}
			result.MembersSkipped++
			continue
		}
		headers, err := json.Marshal(nonNil(member.Headers))
		if err != nil {
			return Result{}, errors.New("encode member headers for migration")
		}
		defaults, err := json.Marshal(nonNilObject(member.Defaults))
		if err != nil {
			return Result{}, errors.New("encode member defaults for migration")
		}
		overrides, err := json.Marshal(nonNilObject(member.Overrides))
		if err != nil {
			return Result{}, errors.New("encode member overrides for migration")
		}
		strip, err := json.Marshal(nonNilStrip(member.Strip))
		if err != nil {
			return Result{}, errors.New("encode member strip for migration")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO members
			(id, group_id, name, protocol, base_url, api_key, native_model, headers_json, defaults, overrides, strip, enabled, position, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9::jsonb, $10::jsonb, $11::jsonb, $12, $13, $14, $15)`, member.ID, member.GroupID,
			member.Name, member.Protocol, member.BaseURL, member.APIKey, member.NativeModel, string(headers), string(defaults), string(overrides), string(strip), member.Enabled,
			member.Position, member.CreatedAt, member.UpdatedAt); err != nil {
			return Result{}, errors.New("import PostgreSQL member")
		}
		result.MembersInserted++
	}

	targetRuntime := runtimeMap(target.Runtime)
	for _, state := range source.Runtime {
		if existing, exists := targetRuntime[state.MemberID]; exists {
			if !equalRuntime(existing, state) {
				return Result{}, errors.New("migration conflict: runtime id has different content")
			}
			result.RuntimeSkipped++
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO member_runtime
			(member_id, cooling_until, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, state.MemberID, state.CoolingUntil, state.ConsecutiveFailures,
			state.Usage.InputTokens, state.Usage.OutputTokens, state.Usage.CacheReadTokens, state.Usage.RequestCount, state.UpdatedAt); err != nil {
			return Result{}, errors.New("import PostgreSQL member runtime")
		}
		result.RuntimeInserted++
	}
	return result, nil
}

func ensureNoExtras(source, target *Snapshot) error {
	groups, members, states := groupMap(source.Groups), memberMap(source.Members), runtimeMap(source.Runtime)
	for id := range target.GroupsByID() {
		if _, ok := groups[id]; !ok {
			return errors.New("migration conflict: target contains an extra group")
		}
	}
	for id := range target.MembersByID() {
		if _, ok := members[id]; !ok {
			return errors.New("migration conflict: target contains an extra member")
		}
	}
	for id := range target.RuntimeByID() {
		if _, ok := states[id]; !ok {
			return errors.New("migration conflict: target contains an extra runtime row")
		}
	}
	return nil
}

func (s *Snapshot) GroupsByID() map[string]domain.Group    { return groupMap(s.Groups) }
func (s *Snapshot) MembersByID() map[string]domain.Member  { return memberMap(s.Members) }
func (s *Snapshot) RuntimeByID() map[string]domain.Runtime { return runtimeMap(s.Runtime) }

func groupMap(groups []domain.Group) map[string]domain.Group {
	out := make(map[string]domain.Group, len(groups))
	for _, group := range groups {
		out[group.ID] = group
	}
	return out
}
func memberMap(members []domain.Member) map[string]domain.Member {
	out := make(map[string]domain.Member, len(members))
	for _, member := range members {
		out[member.ID] = member
	}
	return out
}
func runtimeMap(states []domain.Runtime) map[string]domain.Runtime {
	out := make(map[string]domain.Runtime, len(states))
	for _, state := range states {
		out[state.MemberID] = state
	}
	return out
}

func verify(source, target *Snapshot) error {
	if len(source.Groups) != len(target.Groups) || len(source.Members) != len(target.Members) || len(source.Runtime) != len(target.Runtime) {
		return errors.New("migration verification failed: table counts differ")
	}
	targetGroups, targetMembers, targetRuntime := groupMap(target.Groups), memberMap(target.Members), runtimeMap(target.Runtime)
	for _, group := range source.Groups {
		if existing, ok := targetGroups[group.ID]; !ok || !equalGroup(group, existing) {
			return errors.New("migration verification failed: group fields differ")
		}
	}
	for _, member := range source.Members {
		if existing, ok := targetMembers[member.ID]; !ok || !equalMember(member, existing) {
			return errors.New("migration verification failed: member fields or headers differ")
		}
	}
	var sourceTotals, targetTotals domain.Usage
	for _, state := range source.Runtime {
		sourceTotals = add(sourceTotals, state.Usage)
	}
	for _, state := range target.Runtime {
		targetTotals = add(targetTotals, state.Usage)
	}
	for _, state := range source.Runtime {
		existing, ok := targetRuntime[state.MemberID]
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
func equalMember(a, b domain.Member) bool {
	return a.ID == b.ID && a.GroupID == b.GroupID && a.Name == b.Name && a.Protocol == b.Protocol && a.BaseURL == b.BaseURL &&
		a.APIKey == b.APIKey && a.NativeModel == b.NativeModel && reflect.DeepEqual(nonNil(a.Headers), nonNil(b.Headers)) &&
		reflect.DeepEqual(nonNilObject(a.Defaults), nonNilObject(b.Defaults)) &&
		reflect.DeepEqual(nonNilObject(a.Overrides), nonNilObject(b.Overrides)) &&
		reflect.DeepEqual(nonNilStrip(a.Strip), nonNilStrip(b.Strip)) &&
		a.Enabled == b.Enabled && a.Position == b.Position && a.CreatedAt.Equal(b.CreatedAt) && a.UpdatedAt.Equal(b.UpdatedAt)
}
func equalRuntime(a, b domain.Runtime) bool {
	return a.MemberID == b.MemberID && equalOptionalTime(a.CoolingUntil, b.CoolingUntil) && a.ConsecutiveFailures == b.ConsecutiveFailures &&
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
	target := &Snapshot{Groups: make([]domain.Group, 0), Members: make([]domain.Member, 0), Runtime: make([]domain.Runtime, 0)}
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

	rows, err = tx.Query(ctx, `SELECT id, group_id, name, protocol, base_url, api_key,
		native_model, headers_json, defaults, overrides, strip, enabled, position, created_at, updated_at FROM members ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var member domain.Member
		var protocol string
		var headers, defaults, overrides, strip []byte
		if err := rows.Scan(&member.ID, &member.GroupID, &member.Name, &protocol, &member.BaseURL, &member.APIKey,
			&member.NativeModel, &headers, &defaults, &overrides, &strip, &member.Enabled, &member.Position, &member.CreatedAt, &member.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		member.Protocol = domain.Protocol(protocol)
		member.Headers = make(map[string]string)
		if err := json.Unmarshal(headers, &member.Headers); err != nil {
			rows.Close()
			return nil, errors.New("decode PostgreSQL member headers")
		}
		if err := decodeJSONUseNumber(defaults, &member.Defaults); err != nil {
			rows.Close()
			return nil, errors.New("decode PostgreSQL member defaults")
		}
		if err := decodeJSONUseNumber(overrides, &member.Overrides); err != nil {
			rows.Close()
			return nil, errors.New("decode PostgreSQL member overrides")
		}
		member.Strip = make([]string, 0)
		if err := json.Unmarshal(strip, &member.Strip); err != nil {
			rows.Close()
			return nil, errors.New("decode PostgreSQL member strip")
		}
		member.Defaults, member.Overrides = nonNilObject(member.Defaults), nonNilObject(member.Overrides)
		member.CreatedAt, member.UpdatedAt = member.CreatedAt.UTC(), member.UpdatedAt.UTC()
		target.Members = append(target.Members, member)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = tx.Query(ctx, `SELECT member_id, cooling_until, consecutive_failures,
		input_tokens, output_tokens, cache_read_tokens, request_count, updated_at FROM member_runtime ORDER BY member_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var state domain.Runtime
		if err := rows.Scan(&state.MemberID, &state.CoolingUntil, &state.ConsecutiveFailures, &state.Usage.InputTokens,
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

func invalidate(ctx context.Context, c *cache.Cache, source *Snapshot) {
	if c == nil {
		return
	}
	for _, group := range source.Groups {
		c.Invalidate(ctx, cache.GroupIDKey(group.ID), cache.GroupNameKey(group.Name), cache.RouteKey(group.ID))
	}
}

// String deliberately contains counts only, never DSNs, member keys or headers.
func (r Result) String() string {
	return fmt.Sprintf("groups=%d/%d members=%d/%d runtime=%d/%d modified=%d",
		r.GroupsInserted, r.GroupsSkipped, r.MembersInserted, r.MembersSkipped, r.RuntimeInserted, r.RuntimeSkipped, r.Modified)
}
