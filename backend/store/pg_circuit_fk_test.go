package store_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestPGCircuitIgnoresConcurrentUpstreamDeleteFKConflict(t *testing.T) {
	st := testStore(t)
	fkErr := &pgconn.PgError{
		Code:           "23503",
		TableName:      "upstream_usage_windows",
		ConstraintName: "upstream_usage_windows_upstream_id_fkey",
		Message:        "insert or update on table \"upstream_usage_windows\" violates foreign key constraint",
	}
	for i := 0; i < 5; i++ {
		st.NotePGFailure(fkErr)
	}
	if st.PGCircuitOpen() {
		t.Fatal("concurrent-delete upstream FK violation (23503) is benign and must NOT open global PG circuit")
	}

	// Sanity: genuine PG connectivity errors still open the circuit on a fresh store.
	st2 := testStore(t)
	st2.NotePGFailure(&pgconn.PgError{Code: "08006", Message: "connection failure"})
	if !st2.PGCircuitOpen() {
		t.Fatal("real connection failure (08006) must still open PG circuit")
	}
}
