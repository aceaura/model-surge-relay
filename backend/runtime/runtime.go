// Package runtime owns persistent health and cumulative member usage.
package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/store"
)

type Manager struct {
	Store            *store.Store
	FailureThreshold int
	CooldownDuration time.Duration
	Now              func() time.Time
}

func New(st *store.Store, threshold int, cooldown time.Duration) *Manager {
	return &Manager{Store: st, FailureThreshold: threshold, CooldownDuration: cooldown, Now: func() time.Time { return time.Now().UTC() }}
}

func (m *Manager) now() time.Time {
	if m.Now == nil {
		return time.Now().UTC().Truncate(time.Microsecond)
	}
	return m.Now().UTC().Truncate(time.Microsecond)
}

func (m *Manager) States(ctx context.Context) (map[string]domain.Runtime, error) {
	rows, err := m.Store.Pool().Query(ctx, `SELECT member_id, cooling_until, consecutive_failures,
		input_tokens, output_tokens, cache_read_tokens, request_count, updated_at FROM member_runtime`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := make(map[string]domain.Runtime)
	for rows.Next() {
		var state domain.Runtime
		if err := rows.Scan(&state.MemberID, &state.CoolingUntil, &state.ConsecutiveFailures, &state.Usage.InputTokens,
			&state.Usage.OutputTokens, &state.Usage.CacheReadTokens, &state.Usage.RequestCount, &state.UpdatedAt); err != nil {
			return nil, err
		}
		state.UpdatedAt = state.UpdatedAt.UTC()
		if state.CoolingUntil != nil {
			cooling := state.CoolingUntil.UTC()
			state.CoolingUntil = &cooling
		}
		states[state.MemberID] = state
	}
	return states, rows.Err()
}

// RecordSuccess records one completed upstream response, accumulates its usage,
// and restores only that member's health. All counters are atomically adjusted
// by PostgreSQL, never replaced from a stale Go snapshot.
func (m *Manager) RecordSuccess(ctx context.Context, memberID string, usage domain.Usage) error {
	usage = cleanUsage(usage)
	now := m.now()
	_, err := m.Store.Pool().Exec(ctx, `INSERT INTO member_runtime
		(member_id, cooling_until, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES ($1, NULL, 0, $2, $3, $4, 1, $5)
		ON CONFLICT(member_id) DO UPDATE SET cooling_until = NULL, consecutive_failures = 0,
		input_tokens = member_runtime.input_tokens + excluded.input_tokens,
		output_tokens = member_runtime.output_tokens + excluded.output_tokens,
		cache_read_tokens = member_runtime.cache_read_tokens + excluded.cache_read_tokens,
		request_count = member_runtime.request_count + excluded.request_count, updated_at = excluded.updated_at`,
		memberID, usage.InputTokens, usage.OutputTokens, usage.CacheReadTokens, now)
	return err
}

// RecordFinal records a final response that is neither a health success nor a
// retryable failure (ordinary 4xx, redirects, or an interrupted 2xx stream).
func (m *Manager) RecordFinal(ctx context.Context, memberID string, usage domain.Usage) error {
	usage = cleanUsage(usage)
	now := m.now()
	_, err := m.Store.Pool().Exec(ctx, `INSERT INTO member_runtime
		(member_id, cooling_until, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES ($1, NULL, 0, $2, $3, $4, 1, $5)
		ON CONFLICT(member_id) DO UPDATE SET
		input_tokens = member_runtime.input_tokens + excluded.input_tokens,
		output_tokens = member_runtime.output_tokens + excluded.output_tokens,
		cache_read_tokens = member_runtime.cache_read_tokens + excluded.cache_read_tokens,
		request_count = member_runtime.request_count + excluded.request_count, updated_at = excluded.updated_at`,
		memberID, usage.InputTokens, usage.OutputTokens, usage.CacheReadTokens, now)
	return err
}

// RecordFailure ensures the row exists and then holds SELECT FOR UPDATE for the
// complete read/calculate/write transaction. Concurrent usage UPSERTs serialize
// on the same PG row, so failure writes cannot restore stale token totals.
func (m *Manager) RecordFailure(ctx context.Context, memberID string, retryAfter *time.Time, responded bool) error {
	tx, err := m.Store.Pool().BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	now := m.now()
	if _, err := tx.Exec(ctx, `INSERT INTO member_runtime
		(member_id, cooling_until, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES ($1, NULL, 0, 0, 0, 0, 0, $2) ON CONFLICT(member_id) DO NOTHING`, memberID, now); err != nil {
		return err
	}
	state, err := stateForUpdate(ctx, tx, memberID)
	if err != nil {
		return err
	}
	state.ConsecutiveFailures++
	state.UpdatedAt = now
	if state.CoolingUntil != nil && !now.Before(*state.CoolingUntil) {
		state.CoolingUntil = nil
	}
	if responded {
		state.Usage.RequestCount++
	}
	if trustedRetryAfter(now, retryAfter) {
		state.CoolingUntil = later(state.CoolingUntil, retryAfter)
	} else if m.FailureThreshold > 0 && state.ConsecutiveFailures >= m.FailureThreshold {
		until := now.Add(m.CooldownDuration)
		state.CoolingUntil = later(state.CoolingUntil, &until)
	}
	if err := saveState(ctx, tx, state); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func trustedRetryAfter(now time.Time, retryAfter *time.Time) bool {
	return retryAfter != nil && retryAfter.After(now) && !retryAfter.After(now.Add(24*time.Hour))
}

func later(current, candidate *time.Time) *time.Time {
	if candidate == nil {
		return current
	}
	if current != nil && current.After(*candidate) {
		return current
	}
	value := candidate.UTC().Truncate(time.Microsecond)
	return &value
}

func stateForUpdate(ctx context.Context, tx pgx.Tx, memberID string) (domain.Runtime, error) {
	state := domain.Runtime{MemberID: memberID}
	err := tx.QueryRow(ctx, `SELECT cooling_until, consecutive_failures, input_tokens,
		output_tokens, cache_read_tokens, request_count, updated_at FROM member_runtime WHERE member_id = $1 FOR UPDATE`, memberID).
		Scan(&state.CoolingUntil, &state.ConsecutiveFailures, &state.Usage.InputTokens, &state.Usage.OutputTokens,
			&state.Usage.CacheReadTokens, &state.Usage.RequestCount, &state.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Runtime{}, errors.New("ensure member runtime row")
	}
	if err != nil {
		return domain.Runtime{}, err
	}
	state.UpdatedAt = state.UpdatedAt.UTC()
	if state.CoolingUntil != nil {
		cooling := state.CoolingUntil.UTC()
		state.CoolingUntil = &cooling
	}
	return state, nil
}

func saveState(ctx context.Context, tx pgx.Tx, state domain.Runtime) error {
	_, err := tx.Exec(ctx, `UPDATE member_runtime SET cooling_until = $2,
		consecutive_failures = $3, input_tokens = $4, output_tokens = $5,
		cache_read_tokens = $6, request_count = $7, updated_at = $8 WHERE member_id = $1`,
		state.MemberID, state.CoolingUntil, state.ConsecutiveFailures, state.Usage.InputTokens, state.Usage.OutputTokens,
		state.Usage.CacheReadTokens, state.Usage.RequestCount, state.UpdatedAt)
	return err
}

func (m *Manager) AddUsage(ctx context.Context, memberID string, usage domain.Usage) error {
	usage = cleanUsage(usage)
	_, err := m.Store.Pool().Exec(ctx, `INSERT INTO member_runtime
		(member_id, cooling_until, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES ($1, NULL, 0, $2, $3, $4, $5, $6)
		ON CONFLICT(member_id) DO UPDATE SET input_tokens = member_runtime.input_tokens + excluded.input_tokens,
		output_tokens = member_runtime.output_tokens + excluded.output_tokens,
		cache_read_tokens = member_runtime.cache_read_tokens + excluded.cache_read_tokens,
		request_count = member_runtime.request_count + excluded.request_count, updated_at = excluded.updated_at`,
		memberID, usage.InputTokens, usage.OutputTokens, usage.CacheReadTokens, usage.RequestCount, m.now())
	return err
}

// ResetHealth preserves all usage and does not invent a row for an untouched member.
func (m *Manager) ResetHealth(ctx context.Context, memberID string) error {
	if _, err := m.Store.GetMember(ctx, memberID); err != nil {
		return err
	}
	_, err := m.Store.Pool().Exec(ctx, `UPDATE member_runtime SET cooling_until = NULL,
		consecutive_failures = 0, updated_at = $1 WHERE member_id = $2`, m.now(), memberID)
	return err
}

func (m *Manager) List(ctx context.Context) ([]domain.RuntimeView, error) {
	members, err := m.Store.ListMembersWithGroups(ctx)
	if err != nil {
		return nil, err
	}
	states, err := m.States(ctx)
	if err != nil {
		return nil, err
	}
	now := m.now()
	views := make([]domain.RuntimeView, 0, len(members))
	for _, location := range members {
		member := location.Member
		view := domain.RuntimeView{
			MemberID: member.ID, MemberName: member.Name, GroupID: member.GroupID,
			GroupName: location.GroupName, Enabled: member.Enabled, Usage: domain.Usage{},
		}
		if state, ok := states[member.ID]; ok {
			view.HasRecord = true
			view.ConsecutiveFailures = state.ConsecutiveFailures
			view.Usage = state.Usage
			updated := state.UpdatedAt
			view.UpdatedAt = &updated
			if state.CoolingUntil != nil && now.Before(*state.CoolingUntil) {
				view.Cooling = true
				until := *state.CoolingUntil
				view.CoolingUntil = &until
			}
		}
		views = append(views, view)
	}
	return views, nil
}

func cleanUsage(usage domain.Usage) domain.Usage {
	if usage.InputTokens < 0 {
		usage.InputTokens = 0
	}
	if usage.OutputTokens < 0 {
		usage.OutputTokens = 0
	}
	if usage.CacheReadTokens < 0 {
		usage.CacheReadTokens = 0
	}
	if usage.RequestCount < 0 {
		usage.RequestCount = 0
	}
	return usage
}
