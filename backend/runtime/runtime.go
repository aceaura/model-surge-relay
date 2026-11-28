// Package runtime owns persistent health and cumulative member usage.
package runtime

import (
	"context"
	"database/sql"
	"errors"
	"time"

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
		return time.Now().UTC()
	}
	return m.Now().UTC()
}

func (m *Manager) States(ctx context.Context) (map[string]domain.Runtime, error) {
	rows, err := m.Store.DB().QueryContext(ctx, `SELECT member_id, cooling_until, consecutive_failures,
		input_tokens, output_tokens, cache_read_tokens, request_count, updated_at FROM member_runtime`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := make(map[string]domain.Runtime)
	for rows.Next() {
		var state domain.Runtime
		var cooling sql.NullString
		var updated string
		if err := rows.Scan(&state.MemberID, &cooling, &state.ConsecutiveFailures, &state.Usage.InputTokens,
			&state.Usage.OutputTokens, &state.Usage.CacheReadTokens, &state.Usage.RequestCount, &updated); err != nil {
			return nil, err
		}
		if cooling.Valid {
			value, err := time.Parse(time.RFC3339Nano, cooling.String)
			if err != nil {
				return nil, errors.New("decode runtime cooling timestamp")
			}
			value = value.UTC()
			state.CoolingUntil = &value
		}
		state.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
		if err != nil {
			return nil, errors.New("decode runtime update timestamp")
		}
		state.UpdatedAt = state.UpdatedAt.UTC()
		states[state.MemberID] = state
	}
	return states, rows.Err()
}

// RecordSuccess records one completed upstream response, accumulates its usage,
// and restores only that member's health.
func (m *Manager) RecordSuccess(ctx context.Context, memberID string, usage domain.Usage) error {
	usage = cleanUsage(usage)
	usage.RequestCount = 0
	now := m.now()
	_, err := m.Store.DB().ExecContext(ctx, `INSERT INTO member_runtime
		(member_id, cooling_until, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES (?, NULL, 0, ?, ?, ?, 1, ?)
		ON CONFLICT(member_id) DO UPDATE SET cooling_until = NULL, consecutive_failures = 0,
		input_tokens = member_runtime.input_tokens + excluded.input_tokens,
		output_tokens = member_runtime.output_tokens + excluded.output_tokens,
		cache_read_tokens = member_runtime.cache_read_tokens + excluded.cache_read_tokens,
		request_count = member_runtime.request_count + 1, updated_at = excluded.updated_at`,
		memberID, usage.InputTokens, usage.OutputTokens, usage.CacheReadTokens, stamp(now))
	return err
}

// RecordFinal records a final response that is neither a health success nor a
// retryable failure (ordinary 4xx, redirects, or an interrupted 2xx stream).
func (m *Manager) RecordFinal(ctx context.Context, memberID string, usage domain.Usage) error {
	usage = cleanUsage(usage)
	usage.RequestCount = 0
	now := m.now()
	_, err := m.Store.DB().ExecContext(ctx, `INSERT INTO member_runtime
		(member_id, cooling_until, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES (?, NULL, 0, ?, ?, ?, 1, ?)
		ON CONFLICT(member_id) DO UPDATE SET
		input_tokens = member_runtime.input_tokens + excluded.input_tokens,
		output_tokens = member_runtime.output_tokens + excluded.output_tokens,
		cache_read_tokens = member_runtime.cache_read_tokens + excluded.cache_read_tokens,
		request_count = member_runtime.request_count + 1, updated_at = excluded.updated_at`,
		memberID, usage.InputTokens, usage.OutputTokens, usage.CacheReadTokens, stamp(now))
	return err
}

// RecordFailure records a transport or retryable response failure. Transport
// failures pass responded=false and therefore do not increment request_count.
func (m *Manager) RecordFailure(ctx context.Context, memberID string, retryAfter *time.Time, responded bool) error {
	tx, err := m.Store.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	state, err := stateForUpdate(ctx, tx, memberID)
	if err != nil {
		return err
	}
	now := m.now()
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
	return tx.Commit()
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
	value := candidate.UTC()
	return &value
}

func stateForUpdate(ctx context.Context, tx *sql.Tx, memberID string) (domain.Runtime, error) {
	var state domain.Runtime
	state.MemberID = memberID
	var cooling sql.NullString
	var updated string
	err := tx.QueryRowContext(ctx, `SELECT cooling_until, consecutive_failures, input_tokens,
		output_tokens, cache_read_tokens, request_count, updated_at FROM member_runtime WHERE member_id = ?`, memberID).
		Scan(&cooling, &state.ConsecutiveFailures, &state.Usage.InputTokens, &state.Usage.OutputTokens,
			&state.Usage.CacheReadTokens, &state.Usage.RequestCount, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return domain.Runtime{}, err
	}
	if cooling.Valid {
		value, parseErr := time.Parse(time.RFC3339Nano, cooling.String)
		if parseErr != nil {
			return domain.Runtime{}, errors.New("decode runtime cooling timestamp")
		}
		value = value.UTC()
		state.CoolingUntil = &value
	}
	state.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
	return state, err
}

func saveState(ctx context.Context, tx *sql.Tx, state domain.Runtime) error {
	var cooling any
	if state.CoolingUntil != nil {
		cooling = stamp(*state.CoolingUntil)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO member_runtime
		(member_id, cooling_until, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(member_id) DO UPDATE SET cooling_until = excluded.cooling_until,
		consecutive_failures = excluded.consecutive_failures, input_tokens = excluded.input_tokens,
		output_tokens = excluded.output_tokens, cache_read_tokens = excluded.cache_read_tokens,
		request_count = excluded.request_count, updated_at = excluded.updated_at`,
		state.MemberID, cooling, state.ConsecutiveFailures, state.Usage.InputTokens, state.Usage.OutputTokens,
		state.Usage.CacheReadTokens, state.Usage.RequestCount, stamp(state.UpdatedAt))
	return err
}

func (m *Manager) AddUsage(ctx context.Context, memberID string, usage domain.Usage) error {
	usage = cleanUsage(usage)
	_, err := m.Store.DB().ExecContext(ctx, `INSERT INTO member_runtime
		(member_id, cooling_until, consecutive_failures, input_tokens, output_tokens, cache_read_tokens, request_count, updated_at)
		VALUES (?, NULL, 0, ?, ?, ?, ?, ?)
		ON CONFLICT(member_id) DO UPDATE SET input_tokens = member_runtime.input_tokens + excluded.input_tokens,
		output_tokens = member_runtime.output_tokens + excluded.output_tokens,
		cache_read_tokens = member_runtime.cache_read_tokens + excluded.cache_read_tokens,
		request_count = member_runtime.request_count + excluded.request_count, updated_at = excluded.updated_at`,
		memberID, usage.InputTokens, usage.OutputTokens, usage.CacheReadTokens, usage.RequestCount, stamp(m.now()))
	return err
}

// ResetHealth preserves all usage and does not invent a row for an untouched member.
func (m *Manager) ResetHealth(ctx context.Context, memberID string) error {
	if _, err := m.Store.GetMember(ctx, memberID); err != nil {
		return err
	}
	_, err := m.Store.DB().ExecContext(ctx, `UPDATE member_runtime SET cooling_until = NULL,
		consecutive_failures = 0, updated_at = ? WHERE member_id = ?`, stamp(m.now()), memberID)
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
			GroupName: location.GroupName, Enabled: member.Enabled,
			Usage: domain.Usage{},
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

func stamp(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) }
