package httpapi

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

func TestSlogLoggerBranchesRingAndStdout(t *testing.T) {
	var stdout bytes.Buffer
	ring := svclog.NewRing(20)
	logger := slog.New(svclog.Tee(slog.NewJSONHandler(&stdout, nil), ring))
	l := SlogLogger{Log: logger}
	ttfb := int64(286)
	cases := []struct {
		entry gateway.LogEntry
		level string
		src   string
		msg   string
	}{
		{
			gateway.LogEntry{RequestID: "r1", Model: "chat-main", Protocol: domain.OpenAIChat, PolicyName: "主力分组", Mode: "weighted_round_robin", UpstreamName: "kimi-main", Status: 200, Stream: true, Attempts: 1, TTFBMS: &ttfb, Duration: 1240 * time.Millisecond, InputTokens: 42, OutputTokens: 118},
			"info", "proxy",
			"gateway request completed model=chat-main upstream=kimi-main policy=主力分组 mode=weighted_round_robin protocol=chat_completions status=200 stream=true attempts=1 ttfb_ms=286 duration_ms=1240 input_tokens=42 output_tokens=118 cache_read_tokens=0 request_id=r1",
		},
		{
			gateway.LogEntry{RequestID: "r2", Model: "chat-main", Status: 404, UpstreamName: "up", PolicyName: "p", Mode: "failover", Protocol: domain.OpenAIChat, Attempts: 1, Duration: 5 * time.Millisecond},
			"warn", "proxy",
			"gateway request completed model=chat-main upstream=up policy=p mode=failover protocol=chat_completions status=404 stream=false attempts=1 ttfb_ms=- duration_ms=5 input_tokens=0 output_tokens=0 cache_read_tokens=0 request_id=r2",
		},
		{
			gateway.LogEntry{RequestID: "r3", Status: 401, Error: "unauthorized", Protocol: domain.OpenAIChat, RejectSource: "proxy", Duration: time.Millisecond},
			"warn", "proxy",
			"← reject model=- status=401 reason=unauthorized protocol=chat_completions attempts=0 duration_ms=1 request_id=r3",
		},
		{
			gateway.LogEntry{RequestID: "r4", Status: 404, Error: "not_found", Protocol: "anthropic", Duration: time.Millisecond},
			"warn", "resolve",
			"← reject model=- status=404 reason=not_found protocol=anthropic attempts=0 duration_ms=1 request_id=r4",
		},
		{
			gateway.LogEntry{RequestID: "r5", Model: "m", Status: 403, Error: "disabled", Protocol: domain.OpenAIChat},
			"warn", "policy",
			"← reject model=m status=403 reason=disabled protocol=chat_completions attempts=0 duration_ms=0 request_id=r5",
		},
		{
			gateway.LogEntry{RequestID: "r6", Model: "chat-main", UpstreamName: "kimi-main", PolicyName: "主力分组", Status: 503, Error: "no_available_upstream", Attempts: 3, Duration: 1520 * time.Millisecond},
			"error", "proxy",
			"gateway request failed model=chat-main upstream=kimi-main policy=主力分组 status=503 error=no_available_upstream attempts=3 duration_ms=1520 request_id=r6",
		},
		{
			gateway.LogEntry{RequestID: "r7", Status: 502},
			"error", "proxy",
			"gateway request failed model=- upstream=- policy=- status=502 error=status_502 attempts=0 duration_ms=0 request_id=r7",
		},
		{
			gateway.LogEntry{RequestID: "r8", Model: "chat-main", UpstreamName: "kimi-main", PolicyName: "主力分组", Attempts: 1, Status: 499, Error: "client_canceled", Duration: 530 * time.Millisecond},
			"info", "proxy",
			"gateway request canceled model=chat-main upstream=kimi-main policy=主力分组 attempts=1 duration_ms=530 request_id=r8 reason=client_canceled",
		},
		{
			gateway.LogEntry{RequestID: "r9", Model: "Kimi 模型", UpstreamName: `up "a"`, Status: 200, Protocol: domain.OpenAIChat},
			"info", "proxy",
			`gateway request completed model="Kimi 模型" upstream="up \"a\"" policy=- mode=- protocol=chat_completions status=200 stream=false attempts=0 ttfb_ms=- duration_ms=0 input_tokens=0 output_tokens=0 cache_read_tokens=0 request_id=r9`,
		},
	}
	for _, c := range cases {
		l.GatewayRequest(c.entry)
	}
	entries, _, _ := ring.Since(0, 20)
	if len(entries) != len(cases) {
		t.Fatalf("ring len = %d, want %d", len(entries), len(cases))
	}
	for i, e := range entries {
		c := cases[i]
		if e.Level != c.level || e.Source != c.src || e.Message != c.msg {
			t.Errorf("case %d mismatch:\n got level=%s src=%s msg=%s\nwant level=%s src=%s msg=%s", i, e.Level, e.Source, e.Message, c.level, c.src, c.msg)
		}
		if strings.Contains(e.Message, "%!") || strings.Contains(e.Message, "_svclog_raw") {
			t.Errorf("case %d bad format/markers: %s", i, e.Message)
		}
	}
	if strings.Contains(stdout.String(), "_svclog_raw") || strings.Contains(stdout.String(), `"level":"info"`) {
		t.Fatalf("stdout leaked raw marker or lowercase level: %s", stdout.String())
	}
	for _, key := range []string{`"request_id"`, `"model"`, `"protocol"`, `"policy_id"`, `"upstream_id"`, `"attempts"`, `"status"`, `"duration_ms"`} {
		if !strings.Contains(stdout.String(), key) {
			t.Fatalf("stdout missing %s", key)
		}
	}
}

func TestRequestLoggerRingSourceAndSkip(t *testing.T) {
	var stdout bytes.Buffer
	ring := svclog.NewRing(20)
	logger := slog.New(svclog.Tee(slog.NewJSONHandler(&stdout, nil), ring))
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/admin/policies" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	handler := RequestLogger(logger, next)
	for _, p := range []string{"/healthz", "/livez", "/metrics", "/admin/logs/service"} {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p+"?since=1", nil))
	}
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/admin/upstreams?secret=value", nil))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/admin/policies", nil))
	entries, _, _ := ring.Since(0, 20)
	if len(entries) != 2 {
		t.Fatalf("expected 2 ring entries, got %d: %#v", len(entries), entries)
	}
	e0, e1 := entries[0], entries[1]
	if e0.Source != "http" || e0.Level != "info" || e1.Level != "warn" {
		t.Fatalf("levels/sources wrong: %+v %+v", e0, e1)
	}
	if !strings.HasPrefix(e0.Message, "GET /admin/upstreams → 200 (") || !strings.HasSuffix(e0.Message, ")") {
		t.Fatalf("e0 message = %q", e0.Message)
	}
	if strings.Contains(e0.Message, "secret=value") || strings.Contains(e0.Message, "method=") || strings.Contains(e0.Message, "path=") {
		t.Fatalf("e0 leaked query or suffix attrs: %q", e0.Message)
	}
	if e0.Attrs["path"] != "/admin/upstreams" || e0.Attrs["status"] != int64(200) || e0.Attrs["method"] != "GET" {
		t.Fatalf("e0 structured attrs wrong: %#v", e0.Attrs)
	}
	if !strings.HasPrefix(e1.Message, "GET /admin/policies → 401 (") {
		t.Fatalf("e1 message = %q", e1.Message)
	}
	if strings.Contains(stdout.String(), "_svclog_raw") || !strings.Contains(stdout.String(), `"path":"/admin/upstreams"`) {
		t.Fatalf("stdout wrong: %s", stdout.String())
	}

	slog.SetDefault(logger)
	defer slog.SetDefault(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	RequestLogger(nil, next).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/admin/policies", nil))
}
