package store_test

import (
	"context"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
)

func TestProtocolEnumMigrationAndLegacyAliasCompat(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)

	chatUp, err := st.CreateUpstream(ctx, testUpstreamInput("legacy-alias-chat", domain.Protocol("openai_chat")))
	if err != nil {
		t.Fatalf("CreateUpstream legacy alias: %v", err)
	}
	if chatUp.Protocol != "chat_completions" {
		t.Fatalf("legacy openai_chat alias stored as %q, want chat_completions", chatUp.Protocol)
	}
	respUp, err := st.CreateUpstream(ctx, testUpstreamInput("legacy-resp", domain.OpenAIResponses))
	if err != nil {
		t.Fatalf("CreateUpstream responses: %v", err)
	}
	p, err := st.CreatePolicy(ctx, domain.PolicyInput{
		Name: "legacy-proto-policy", Enabled: true, Mode: domain.OrderRoundRobin,
		Upstreams: membersOf(chatUp.ID),
	})
	if err != nil {
		t.Fatalf("CreatePolicy: %v", err)
	}

	updates := []struct {
		sql  string
		args []any
	}{
		{`UPDATE upstreams SET protocol = 'openai_chat', compat_report = '{"protocol":"openai_chat","overall_status":"compatible","checked_at":"2026-12-01T00:00:00Z"}'::jsonb WHERE id = $1`, []any{chatUp.ID}},
		{`UPDATE upstreams SET protocol = 'openai_responses', compat_report = '{"protocol":"openai_responses","overall_status":"compatible","checked_at":"2026-12-01T00:00:00Z"}'::jsonb WHERE id = $1`, []any{respUp.ID}},
		{`INSERT INTO policy_cursors (policy_id, protocol, next_offset) VALUES ($1, 'openai_chat', 3)`, []any{p.ID}},
		{`INSERT INTO policy_active_upstreams (policy_id, protocol, upstream_id, updated_at) VALUES ($1, 'openai_chat', $2, now())`, []any{p.ID, chatUp.ID}},
		{`INSERT INTO request_logs (id, created_at, source, protocol, status, status_class, duration_ms, trace) VALUES ('req-legacy-enum', now(), 'gateway', 'openai_responses', 200, 'success', 10, '{"facts":{"protocol":"openai_responses"}}'::jsonb)`, nil},
		{`INSERT INTO chat_sessions (id, protocol) VALUES ('sess-legacy-enum', 'openai_chat')`, nil},
	}
	for _, u := range updates {
		if _, err := st.Pool().Exec(ctx, u.sql, u.args...); err != nil {
			t.Fatalf("seed legacy row: %v", err)
		}
	}

	mig := testenv.Open(t)
	gotChat, err := mig.GetUpstream(ctx, chatUp.ID)
	if err != nil || gotChat.Protocol != domain.OpenAIChat {
		t.Fatalf("migrated chat upstream = %q err=%v", gotChat.Protocol, err)
	}
	if gotChat.CompatReport == nil || gotChat.CompatReport.Protocol != domain.OpenAIChat {
		t.Fatalf("migrated compat_report protocol = %+v, want chat_completions", gotChat.CompatReport)
	}
	gotResp, err := mig.GetUpstream(ctx, respUp.ID)
	if err != nil || gotResp.Protocol != domain.OpenAIResponses {
		t.Fatalf("migrated responses upstream = %q err=%v", gotResp.Protocol, err)
	}
	if gotResp.CompatReport == nil || gotResp.CompatReport.Protocol != domain.OpenAIResponses {
		t.Fatalf("migrated responses compat_report = %+v", gotResp.CompatReport)
	}

	legacyCounts := []struct {
		query string
	}{
		{`SELECT count(*) FROM upstreams WHERE protocol IN ('openai_chat', 'openai_responses')`},
		{`SELECT count(*) FROM policy_active_upstreams WHERE protocol IN ('openai_chat', 'openai_responses')`},
		{`SELECT count(*) FROM policy_cursors WHERE protocol IN ('openai_chat', 'openai_responses')`},
		{`SELECT count(*) FROM request_logs WHERE protocol IN ('openai_chat', 'openai_responses')`},
		{`SELECT count(*) FROM chat_sessions WHERE protocol IN ('openai_chat', 'openai_responses')`},
	}
	for _, q := range legacyCounts {
		var n int
		if err := mig.Pool().QueryRow(ctx, q.query).Scan(&n); err != nil || n != 0 {
			t.Fatalf("legacy protocol rows (%s) = %d err=%v", q.query, n, err)
		}
	}
	var traceProto string
	if err := mig.Pool().QueryRow(ctx, `SELECT trace->'facts'->>'protocol' FROM request_logs WHERE id = $1`, "req-legacy-enum").Scan(&traceProto); err != nil || traceProto != "responses" {
		t.Fatalf("migrated trace facts protocol = %q err=%v", traceProto, err)
	}
	var cursorCount int
	if err := mig.Pool().QueryRow(ctx, `SELECT count(*) FROM policy_cursors WHERE policy_id = $1 AND protocol = 'chat_completions' AND next_offset = 3`, p.ID).Scan(&cursorCount); err != nil || cursorCount != 1 {
		t.Fatalf("policy_cursors chat_completions rows = %d err=%v", cursorCount, err)
	}

	updated, err := mig.UpdateUpstream(ctx, chatUp.ID, testUpstreamInput("legacy-alias-chat", domain.Protocol("openai_responses")))
	if err != nil || updated.Protocol != domain.OpenAIResponses {
		t.Fatalf("UpdateUpstream legacy alias = %q err=%v", updated.Protocol, err)
	}
}
