package adminapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/chat"
	"github.com/aceaura/model-surge-relay/backend/config"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	"github.com/aceaura/model-surge-relay/backend/settings"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

type systemChatGateway struct{}

func (systemChatGateway) ServeChat(context.Context, domain.Protocol, []byte) (int, []byte, string, error) {
	return http.StatusOK, []byte(`{"choices":[{"message":{"content":"admin chat answer"}}],"usage":{"prompt_tokens":5,"completion_tokens":2},"upstream":{"name":"chat-upstream"}}`), "chat-request-id", nil
}

func systemRequest(t *testing.T, handler http.Handler, method, path string, body any, authenticated bool) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	var err error
	if body != nil {
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	request := httptest.NewRequest(method, path, bytes.NewReader(raw))
	request.Header.Set("Content-Type", "application/json")
	if authenticated {
		request.Header.Set("Authorization", "Bearer admin-secret")
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestSystemSettingsAdminAPI(t *testing.T) {
	st := testenv.Store(t)
	service, err := settings.Load(context.Background(), settings.NewRepo(st.Pool()), settings.Settings{
		GatewayKey: "gateway-secret", CooldownThreshold: 3, CooldownDuration: time.Minute,
		ResponseHeaderTimeout: 2 * time.Second, LogRetentionDays: 7,
	}, "admin-secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MSR_ADMIN_KEY", "environment-admin-secret")
	t.Setenv("MSR_PG_DSN", "postgres://environment-secret")
	t.Setenv("MSR_REDIS_ADDR", "redis.internal:6379")
	handler := (&Server{Store: st, AdminKey: "admin-secret", Settings: service, Config: &config.Config{
		GatewayListen: ":8080", AdminListen: ":8081", RedisAddr: "redis.internal:6379", CacheTTL: time.Minute,
	}}).Handler()

	response := systemRequest(t, handler, http.MethodGet, "/admin/settings", nil, true)
	if response.Code != http.StatusOK {
		t.Fatalf("get settings = %d %s", response.Code, response.Body.String())
	}
	var body struct {
		Settings settings.Input `json:"settings"`
		Env      []struct {
			Name   string  `json:"name"`
			Value  *string `json:"value"`
			Secret bool    `json:"secret"`
			Set    bool    `json:"set"`
		} `json:"env"`
		Derived map[string]any `json:"derived"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Settings.GatewayKey != "gateway-secret" || body.Derived["gateway_listen"] != ":8080" || len(body.Env) == 0 {
		t.Fatalf("settings response = %+v", body)
	}
	for _, entry := range body.Env {
		if entry.Secret && entry.Value != nil {
			t.Fatalf("secret environment entry = %+v", entry)
		}
		if entry.Name == "MSR_REDIS_ADDR" && (entry.Value == nil || *entry.Value != "redis.internal:6379") {
			t.Fatalf("public environment entry = %+v", entry)
		}
	}
	if strings.Contains(response.Body.String(), "environment-admin-secret") || strings.Contains(response.Body.String(), "environment-secret") {
		t.Fatalf("settings leaked environment secrets: %s", response.Body.String())
	}

	input := body.Settings
	input.CooldownThreshold = 9
	response = systemRequest(t, handler, http.MethodPut, "/admin/settings", input, true)
	if response.Code != http.StatusOK || service.Current().CooldownThreshold != 9 {
		t.Fatalf("put settings = %d %s", response.Code, response.Body.String())
	}
	input.CooldownThreshold = 0
	response = systemRequest(t, handler, http.MethodPut, "/admin/settings", input, true)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "cooldown_threshold") {
		t.Fatalf("invalid settings = %d %s", response.Code, response.Body.String())
	}
	response = systemRequest(t, handler, http.MethodPut, "/admin/settings", map[string]any{"env": []any{}}, true)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("read-only settings update = %d %s", response.Code, response.Body.String())
	}
}

func TestSystemLogsUsageAndChatAdminAPI(t *testing.T) {
	ctx := context.Background()
	st := testenv.Store(t)
	logs := reqlog.NewRepo(st.Pool())
	ring := svclog.NewRing(10)
	ring.Append(svclog.Entry{Level: "INFO", Source: "test", Message: "service-entry"})
	chatService := chat.New(st.Pool(), st, systemChatGateway{})
	handler := (&Server{Store: st, AdminKey: "admin-secret", Logs: logs, ServiceLogs: ring, Chat: chatService}).Handler()

	for _, path := range []string{
		"/admin/logs/requests", "/admin/logs/requests/request-1", "/admin/logs/service",
		"/admin/usage/summary", "/admin/usage/trend", "/admin/usage/breakdown", "/admin/chat/sessions",
	} {
		response := systemRequest(t, handler, http.MethodGet, path, nil, false)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s = %d", path, response.Code)
		}
	}

	now := time.Now().UTC()
	_, err := st.Pool().Exec(ctx, `INSERT INTO request_logs
		(id, created_at, source, protocol, downstream_id, downstream_name, policy_id, policy_name, mode,
		 upstream_id, upstream_name, attempts, status, status_class, stream, duration_ms, input_tokens, output_tokens, cache_read_tokens, trace)
		VALUES ('request-1', $1, 'gateway', 'openai_chat', 'downstream-1', 'public', 'policy-1', 'policy', 'failover',
		 'upstream-1', 'upstream', 1, 200, 'success', false, 12, 8, 3, 1, '{"schema":1,"route":{},"facts":{},"context":{},"attempts":[],"terminal":{}}')`, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO request_attempts
		(request_id, seq, upstream_id, upstream_name, started_at, duration_ms, status, committed, cooled, retried)
		VALUES ('request-1', 1, 'upstream-1', 'upstream', $1, 12, 200, true, false, false)`, now); err != nil {
		t.Fatal(err)
	}

	response := systemRequest(t, handler, http.MethodGet, "/admin/logs/requests?source=gateway&status_class=success&limit=1", nil, true)
	var list struct {
		Logs []struct {
			RequestID string `json:"request_id"`
		} `json:"logs"`
		Next *string `json:"next_cursor"`
	}
	decodeErr := json.Unmarshal(response.Body.Bytes(), &list)
	if response.Code != http.StatusOK || decodeErr != nil || len(list.Logs) != 1 || list.Logs[0].RequestID != "request-1" {
		t.Fatalf("list request logs = %d decode=%v body=%s parsed=%+v", response.Code, decodeErr, response.Body.String(), list)
	}
	response = systemRequest(t, handler, http.MethodGet, "/admin/logs/requests/request-1", nil, true)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"attempts"`) || !strings.Contains(response.Body.String(), `"trace"`) {
		t.Fatalf("get request log = %d %s", response.Code, response.Body.String())
	}
	for _, path := range []string{"/admin/logs/requests?range=invalid", "/admin/usage/trend?tz=invalid"} {
		response = systemRequest(t, handler, http.MethodGet, path, nil, true)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("invalid query %s = %d %s", path, response.Code, response.Body.String())
		}
	}
	for _, test := range []struct{ path, key string }{
		{"/admin/usage/summary?range=all&tz=UTC", "requests"},
		{"/admin/usage/trend?range=all&tz=UTC", "points"},
		{"/admin/usage/breakdown?range=all&tz=UTC&by=upstream", "rows"},
	} {
		response = systemRequest(t, handler, http.MethodGet, test.path, nil, true)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"`+test.key+`"`) {
			t.Fatalf("usage %s = %d %s", test.path, response.Code, response.Body.String())
		}
	}
	response = systemRequest(t, handler, http.MethodGet, "/admin/logs/service?since=0&limit=10", nil, true)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "service-entry") {
		t.Fatalf("service logs = %d %s", response.Code, response.Body.String())
	}
	response = systemRequest(t, handler, http.MethodDelete, "/admin/logs/service", nil, true)
	if response.Code != http.StatusNoContent {
		t.Fatalf("clear service logs = %d", response.Code)
	}

	key := "upstream-secret"
	upstream, err := st.CreateUpstream(ctx, domain.UpstreamInput{Name: "chat-upstream", Protocol: domain.OpenAIChat, BaseURL: "https://upstream.invalid", APIKey: &key, NativeModel: "native", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := st.CreatePolicy(ctx, domain.PolicyInput{Name: "chat-policy", Enabled: true, Mode: domain.OrderFailover, Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: upstream.ID, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	downstream, err := st.CreateDownstream(ctx, "chat-public", "", true, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	response = systemRequest(t, handler, http.MethodPost, "/admin/chat/sessions", nil, true)
	var session chat.Session
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &session) != nil || session.ID == "" {
		t.Fatalf("create chat session = %d %s", response.Code, response.Body.String())
	}
	response = systemRequest(t, handler, http.MethodGet, "/admin/chat/sessions", nil, true)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), session.ID) {
		t.Fatalf("list chat sessions = %d %s", response.Code, response.Body.String())
	}
	response = systemRequest(t, handler, http.MethodPatch, "/admin/chat/sessions/"+session.ID, map[string]any{"title": "renamed"}, true)
	if response.Code != http.StatusNoContent {
		t.Fatalf("rename chat session = %d %s", response.Code, response.Body.String())
	}
	response = systemRequest(t, handler, http.MethodPost, "/admin/chat/sessions/"+session.ID+"/messages", map[string]any{"content": "hello", "downstream_id": downstream.ID, "protocol": domain.OpenAIChat}, true)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "chat-request-id") || !strings.Contains(response.Body.String(), "admin chat answer") {
		t.Fatalf("send chat message = %d %s", response.Code, response.Body.String())
	}
	response = systemRequest(t, handler, http.MethodGet, "/admin/chat/sessions/"+session.ID+"/messages", nil, true)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "admin chat answer") {
		t.Fatalf("list chat messages = %d %s", response.Code, response.Body.String())
	}
	response = systemRequest(t, handler, http.MethodDelete, "/admin/chat/sessions/"+session.ID+"/messages", nil, true)
	if response.Code != http.StatusNoContent {
		t.Fatalf("clear chat messages = %d", response.Code)
	}
	response = systemRequest(t, handler, http.MethodDelete, "/admin/chat/sessions/"+session.ID, nil, true)
	if response.Code != http.StatusNoContent {
		t.Fatalf("delete chat session = %d", response.Code)
	}
}
