package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

// ReserveOffset atomically returns the previous offset and advances exactly one
// Policy+Protocol cursor. PostgreSQL, not Redis, serializes all service instances.
func (s *Store) ReserveOffset(ctx context.Context, policyID string, protocol domain.Protocol) (int64, error) {
	var offset int64
	err := s.pool.QueryRow(ctx, `INSERT INTO policy_cursors (policy_id, protocol, next_offset)
		VALUES ($1, $2, 1)
		ON CONFLICT (policy_id, protocol) DO UPDATE
		SET next_offset = policy_cursors.next_offset + 1
		RETURNING next_offset - 1`, policyID, protocol).Scan(&offset)
	return offset, err
}

// CurrentOffset is side-effect free and returns zero before the first reservation.
func (s *Store) CurrentOffset(ctx context.Context, policyID string, protocol domain.Protocol) (int64, error) {
	var offset int64
	err := s.pool.QueryRow(ctx, `SELECT next_offset FROM policy_cursors
		WHERE policy_id = $1 AND protocol = $2`, policyID, protocol).Scan(&offset)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return offset, err
}
