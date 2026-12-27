package chat

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
)

const chatIntegrationDDL = `
CREATE TABLE IF NOT EXISTS chat_sessions (
  id TEXT PRIMARY KEY, title TEXT NOT NULL DEFAULT '新对话',
  downstream_id TEXT, protocol TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS chat_messages (
  id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES chat_sessions(id) ON DELETE CASCADE,
  role TEXT NOT NULL CHECK (role IN ('user','assistant','error')),
  content TEXT NOT NULL, request_id TEXT, meta JSONB,
  attachments JSONB NOT NULL DEFAULT '[]',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE chat_messages ADD COLUMN IF NOT EXISTS attachments JSONB NOT NULL DEFAULT '[]';
CREATE INDEX IF NOT EXISTS chat_messages_session_idx ON chat_messages (session_id, id);`

func integrationPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testenv.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, chatIntegrationDDL); err != nil {
		t.Fatalf("create chat integration tables: %v", err)
	}
	if _, err := pool.Exec(ctx, `TRUNCATE chat_sessions CASCADE`); err != nil {
		t.Fatalf("truncate chat integration tables: %v", err)
	}
	return pool
}

func TestPostgresSessionAndMessageLifecycle(t *testing.T) {
	pool := integrationPool(t)
	gateway := &fakeGateway{status: 200, requestID: "request-postgres", response: []byte(`{"choices":[{"message":{"content":" persisted answer "}}],"usage":{"prompt_tokens":8,"completion_tokens":3},"upstream":{"name":"upstream-postgres"}}`)}
	routes := &fakeRoutes{route: enabledRoute(domain.Protocols()...)}
	service := New(pool, routes, gateway)
	ctx := context.Background()

	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if session.ID == "" || session.Title != DefaultTitle || session.CreatedAt.IsZero() {
		t.Fatalf("created session = %+v", session)
	}
	turn, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "持久化问题"})
	if err != nil {
		t.Fatal(err)
	}
	if len(turn) != 2 || turn[0].ID == 0 || turn[1].ID <= turn[0].ID {
		t.Fatalf("persisted turn = %+v", turn)
	}
	if turn[1].RequestID != "request-postgres" || turn[1].Meta == nil || turn[1].Meta.UpstreamName != "upstream-postgres" || turn[1].Meta.InputTokens != 8 {
		t.Fatalf("persisted assistant = %+v", turn[1])
	}

	// Reconstructing Service verifies that the data is in PostgreSQL rather than
	// process memory and that JSONB metadata survives a fresh scan.
	reopened := New(pool, routes, gateway)
	sessions, err := reopened.Sessions(ctx)
	if err != nil || len(sessions) != 1 || sessions[0].Title != "持久化问题" {
		t.Fatalf("sessions = %+v, err=%v", sessions, err)
	}
	if sessions[0].DownstreamID != "downstream-1" || sessions[0].Protocol != domain.OpenAIChat {
		t.Fatalf("persisted route = %+v", sessions[0])
	}
	messages, err := reopened.Messages(ctx, session.ID)
	if err != nil || len(messages) != 2 || messages[1].Meta == nil || messages[1].Meta.OutputTokens != 3 {
		t.Fatalf("messages = %+v, err=%v", messages, err)
	}
	if err := reopened.RenameSession(ctx, session.ID, "手工标题"); err != nil {
		t.Fatal(err)
	}
	if err := reopened.ClearMessages(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	messages, err = reopened.Messages(ctx, session.ID)
	if err != nil || len(messages) != 0 {
		t.Fatalf("messages after clear = %+v, err=%v", messages, err)
	}
	if err := reopened.DeleteSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Messages(ctx, session.ID); apperr.From(err).Code != apperr.NotFound {
		t.Fatalf("deleted session error = %v", err)
	}
}

func TestPostgresChatAttachmentsRoundTripAndPrecheckAtomicity(t *testing.T) {
	pool := integrationPool(t)
	gateway := &fakeGateway{
		status: 200, requestID: "req-pg-image",
		response: []byte(`{"choices":[{"message":{"content":"看到了"}}],"upstream_name":"u-pg","effective_effort":"high","effort_adjusted":false}`),
	}
	routes := &fakeRoutes{route: routeWithUpstreams(chatTestUpstream("u-pg", domain.OpenAIChat, domain.TriSupported, "high"))}
	service := New(pool, routes, gateway)
	ctx := context.Background()

	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	png := testPNGAttachment(t)
	turn, err := service.Send(ctx, session.ID, SendInput{
		DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Effort: "high",
		Attachments: []Attachment{png},
	})
	if err != nil || len(turn) != 2 || turn[1].Role != RoleAssistant {
		t.Fatalf("postgres image send failed: turn=%+v err=%v", turn, err)
	}
	if turn[0].Content != "" || len(turn[0].Attachments) != 1 || turn[0].Attachments[0] != png {
		t.Fatalf("postgres user turn = %+v", turn[0])
	}
	if turn[1].Attachments == nil || len(turn[1].Attachments) != 0 {
		t.Fatalf("postgres assistant attachments = %#v", turn[1].Attachments)
	}
	if turn[1].Meta == nil || turn[1].Meta.EffectiveEffort != "high" {
		t.Fatalf("postgres assistant meta = %+v", turn[1].Meta)
	}

	reopened := New(pool, routes, gateway)
	messages, err := reopened.Messages(ctx, session.ID)
	if err != nil || len(messages) != 2 {
		t.Fatalf("postgres reload = %+v err=%v", messages, err)
	}
	if messages[0].Attachments == nil || len(messages[0].Attachments) != 1 || messages[0].Attachments[0] != png {
		t.Fatalf("postgres reloaded user attachments = %+v", messages[0].Attachments)
	}
	if messages[1].Attachments == nil || len(messages[1].Attachments) != 0 {
		t.Fatalf("postgres reloaded assistant attachments = %#v", messages[1].Attachments)
	}

	// Gateway failure after precheck retains user attachments and appends error with [].
	gateway.status = 503
	gateway.response = []byte(`{"error":{"message":"temporarily down"}}`)
	gateway.requestID = "req-pg-fail"
	failed, err := reopened.Send(ctx, session.ID, SendInput{
		DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "再来", Attachments: []Attachment{png},
	})
	if err != nil || len(failed) != 2 || failed[1].Role != RoleError {
		t.Fatalf("postgres failure turn = %+v err=%v", failed, err)
	}
	if len(failed[0].Attachments) != 1 || failed[1].Attachments == nil || len(failed[1].Attachments) != 0 {
		t.Fatalf("postgres failure attachments = user:%+v error:%+v", failed[0].Attachments, failed[1].Attachments)
	}

	// Precheck 400 writes neither user nor error rows.
	routes.route = routeWithUpstreams(chatTestUpstream("u-no-vision", domain.OpenAIChat, domain.TriUnsupported))
	beforeCount := 0
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM chat_messages WHERE session_id = $1`, session.ID).Scan(&beforeCount); err != nil {
		t.Fatal(err)
	}
	_, err = reopened.Send(ctx, session.ID, SendInput{
		DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Attachments: []Attachment{png},
	})
	if apperr.From(err).Code != apperr.CapabilityUnsupported || apperr.From(err).Field != "content" {
		t.Fatalf("postgres precheck error = %v", err)
	}
	var afterCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM chat_messages WHERE session_id = $1`, session.ID).Scan(&afterCount); err != nil {
		t.Fatal(err)
	}
	if afterCount != beforeCount || gateway.calls != 2 {
		t.Fatalf("precheck side effects: before=%d after=%d gatewayCalls=%d", beforeCount, afterCount, gateway.calls)
	}
}

func TestPostgresDeleteSessionCascadesMessages(t *testing.T) {
	pool := integrationPool(t)
	gateway := &fakeGateway{status: 200, response: []byte(`{"content":[{"type":"text","text":"answer"}]}`)}
	service := New(pool, &fakeRoutes{route: enabledRoute(domain.Protocols()...)}, gateway)
	ctx := context.Background()
	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.Anthropic, Content: "question"}); err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM chat_messages WHERE session_id = $1`, session.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("message count after cascade = %d", count)
	}
}
