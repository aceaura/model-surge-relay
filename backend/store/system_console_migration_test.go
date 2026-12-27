package store_test

import (
	"context"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/store"
)

func TestSystemConsoleSchemaIsIdempotent(t *testing.T) {
	ctx := context.Background()
	_, dsn, _ := legacySchema(t, "console_idempotent")
	first, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("first schema application: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("second schema application: %v", err)
	}
	defer second.Close()

	indexes := []string{
		"request_logs_created_idx", "request_logs_downstream_idx",
		"request_logs_policy_idx", "request_logs_status_idx",
		"request_attempts_upstream_idx", "chat_messages_session_idx",
	}
	for _, index := range indexes {
		var count int
		if err := second.Pool().QueryRow(ctx, `SELECT count(*) FROM pg_indexes
			WHERE schemaname = current_schema() AND indexname = $1`, index).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("index %s count = %d, want 1", index, count)
		}
	}
}

func TestSystemConsoleMigrationPreflightRejectsMissingColumn(t *testing.T) {
	ctx := context.Background()
	admin, dsn, _ := legacySchema(t, "console_missing_column")
	if _, err := admin.Exec(ctx, `CREATE TABLE system_settings (id SMALLINT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, dsn)
	if err == nil {
		_ = st.Close()
		t.Fatal("migration accepted system_settings with missing columns")
	}
	if !strings.Contains(err.Error(), "system console migration precheck") ||
		!strings.Contains(err.Error(), "system_settings") {
		t.Fatalf("missing-column error = %v", err)
	}
}

func TestSystemConsoleMigrationPreflightRejectsWrongColumnType(t *testing.T) {
	ctx := context.Background()
	admin, dsn, _ := legacySchema(t, "console_wrong_type")
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, `ALTER TABLE system_settings ALTER COLUMN cooldown_threshold TYPE BIGINT`); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(ctx, dsn)
	if err == nil {
		_ = st.Close()
		t.Fatal("migration accepted a wrong system_settings column type")
	}
	if !strings.Contains(err.Error(), "cooldown_threshold") ||
		!strings.Contains(err.Error(), "bigint") || !strings.Contains(err.Error(), "integer") {
		t.Fatalf("wrong-type error = %v", err)
	}
}

func openSystemConsoleSchema(t *testing.T, suffix string) *store.Store {
	t.Helper()
	_, dsn, _ := legacySchema(t, suffix)
	st, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSystemConsoleCheckConstraints(t *testing.T) {
	st := openSystemConsoleSchema(t, "console_checks")
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO system_settings (gateway_key, cooldown_threshold, cooldown_duration_seconds, response_header_timeout_seconds)
		 VALUES ('key', 0, 60, 60)`,
		`INSERT INTO system_settings (gateway_key, cooldown_threshold, cooldown_duration_seconds, response_header_timeout_seconds)
		 VALUES ('key', 3, 3601, 60)`,
		`INSERT INTO system_settings (gateway_key, cooldown_threshold, cooldown_duration_seconds, response_header_timeout_seconds)
		 VALUES ('key', 3, 60, 601)`,
		`INSERT INTO system_settings (gateway_key, cooldown_threshold, cooldown_duration_seconds, response_header_timeout_seconds, log_retention_days)
		 VALUES ('key', 3, 60, 60, 91)`,
	} {
		if _, err := st.Pool().Exec(ctx, query); err == nil {
			t.Fatalf("CHECK accepted invalid settings: %s", query)
		}
	}
	for _, test := range []struct{ id, source, statusClass string }{
		{"invalid-source", "internal", "success"},
		{"invalid-status-class", "gateway", "unknown"},
	} {
		if _, err := st.Pool().Exec(ctx, `INSERT INTO request_logs
			(id, created_at, source, protocol, status, status_class, duration_ms, trace)
			VALUES ($1, now(), $2, 'openai_chat', 200, $3, 1, '{}'::jsonb)`,
			test.id, test.source, test.statusClass); err == nil {
			t.Fatalf("CHECK accepted source=%q status_class=%q", test.source, test.statusClass)
		}
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO chat_sessions (id, protocol) VALUES ('session', 'openai_chat')`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO chat_messages (session_id, role, content)
		VALUES ('session', 'system', 'invalid')`); err == nil {
		t.Fatal("CHECK accepted invalid chat role")
	}
}

func TestRequestAttemptsCascadeWithRequestLog(t *testing.T) {
	st := openSystemConsoleSchema(t, "console_request_cascade")
	ctx := context.Background()
	if _, err := st.Pool().Exec(ctx, `INSERT INTO request_logs
		(id, created_at, source, protocol, status, status_class, duration_ms, trace)
		VALUES ('request', now(), 'gateway', 'openai_chat', 200, 'success', 1, '{}'::jsonb)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO request_attempts
		(request_id, seq, upstream_id, upstream_name, started_at, duration_ms, status, committed, cooled, retried)
		VALUES ('request', 1, 'upstream', 'upstream', now(), 1, 200, true, false, false)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `DELETE FROM request_logs WHERE id = 'request'`); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.Pool().QueryRow(ctx, `SELECT count(*) FROM request_attempts WHERE request_id = 'request'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("attempt rows after cascade = %d", count)
	}
}

func TestChatMessagesCascadeWithSession(t *testing.T) {
	st := openSystemConsoleSchema(t, "console_chat_cascade")
	ctx := context.Background()
	if _, err := st.Pool().Exec(ctx, `INSERT INTO chat_sessions (id, protocol) VALUES ('session', 'openai_chat')`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO chat_messages (session_id, role, content)
		VALUES ('session', 'user', 'hello')`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `DELETE FROM chat_sessions WHERE id = 'session'`); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.Pool().QueryRow(ctx, `SELECT count(*) FROM chat_messages WHERE session_id = 'session'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("message rows after cascade = %d", count)
	}
}
