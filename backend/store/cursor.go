package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

// ReserveOffset atomically returns the previous offset and advances exactly one
// Policy+Protocol cursor. PostgreSQL, not Redis, serializes all service instances.
// When PG is unreachable or circuit-open, a bounded local cursor takes over.
func (s *Store) ReserveOffset(ctx context.Context, policyID string, protocol domain.Protocol) (int64, error) {
	key := policyID + "|" + string(protocol)
	if !s.PGCircuitOpen() {
		qctx, cancel := context.WithTimeout(ctx, pgDataQueryTimeout)
		var offset int64
		err := s.pool.QueryRow(qctx, `INSERT INTO policy_cursors (policy_id, protocol, next_offset)
			VALUES ($1, $2, 1)
			ON CONFLICT (policy_id, protocol) DO UPDATE
			SET next_offset = policy_cursors.next_offset + 1
			RETURNING next_offset - 1`, policyID, protocol).Scan(&offset)
		cancel()
		if err == nil {
			s.NotePGSuccess()
			s.fallbackMu.Lock()
			if s.localNextOffset == nil {
				s.localNextOffset = make(map[string]int64)
			}
			s.localNextOffset[key] = offset + 1
			s.fallbackMu.Unlock()
			return offset, nil
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			// policy_cursors references policies(id): the policy was deleted concurrently.
			// This is deterministic data absence, not a PG outage; never fall back to a
			// local cursor starting at 0 that would collide with PG-issued offsets.
			return 0, apperr.New(apperr.NotFound, "policy not found")
		}
		s.NotePGFailure(err)
	}

	s.fallbackMu.Lock()
	defer s.fallbackMu.Unlock()
	if s.localNextOffset == nil {
		s.localNextOffset = make(map[string]int64)
	}
	local := s.localNextOffset[key]
	s.localNextOffset[key] = local + 1
	return local, nil
}

// CurrentOffset is side-effect free and returns zero before the first reservation.
func (s *Store) CurrentOffset(ctx context.Context, policyID string, protocol domain.Protocol) (int64, error) {
	key := policyID + "|" + string(protocol)
	if !s.PGCircuitOpen() {
		qctx, cancel := context.WithTimeout(ctx, pgDataQueryTimeout)
		var offset int64
		err := s.pool.QueryRow(qctx, `SELECT next_offset FROM policy_cursors
			WHERE policy_id = $1 AND protocol = $2`, policyID, protocol).Scan(&offset)
		cancel()
		if err == nil {
			s.NotePGSuccess()
			s.fallbackMu.Lock()
			if s.localNextOffset == nil {
				s.localNextOffset = make(map[string]int64)
			}
			s.localNextOffset[key] = offset
			s.fallbackMu.Unlock()
			return offset, nil
		}
		if errors.Is(err, pgx.ErrNoRows) {
			s.NotePGSuccess()
			s.fallbackMu.Lock()
			if s.localNextOffset == nil {
				s.localNextOffset = make(map[string]int64)
			}
			s.localNextOffset[key] = 0
			s.fallbackMu.Unlock()
			return 0, nil
		}
		s.NotePGFailure(err)
	}

	s.fallbackMu.Lock()
	defer s.fallbackMu.Unlock()
	if s.localNextOffset == nil {
		s.localNextOffset = make(map[string]int64)
	}
	return s.localNextOffset[key], nil
}
