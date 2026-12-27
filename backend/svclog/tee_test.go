package svclog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

func TestTeeForwardsAndCapturesWithAttrsAndGroups(t *testing.T) {
	t.Parallel()
	var stdout bytes.Buffer
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	logger.With("component", "gateway", "request_id", "r1").WithGroup("http").With("path", "/v1/messages", "status", 200).
		Info("request completed", "duration_ms", 12)
	if output := stdout.String(); !strings.Contains(output, "request completed") || !strings.Contains(output, "request_id") ||
		!strings.Contains(output, `"http"`) || !strings.Contains(output, "duration_ms") {
		t.Fatalf("next handler output = %s", output)
	}
	entries, next, reset := ring.Since(0, 10)
	if reset || next != 1 || len(entries) != 1 {
		t.Fatalf("Since = %#v next=%d reset=%v", entries, next, reset)
	}
	entry := entries[0]
	if entry.Source != "gateway" || entry.Level != "info" || entry.Message != "request completed duration_ms=12 http.path=/v1/messages http.status=200 request_id=r1" {
		t.Fatalf("entry = %#v", entry)
	}
	if entry.Attrs["request_id"] != "r1" {
		t.Fatalf("entry attrs = %#v", entry.Attrs)
	}
	httpAttrs, ok := entry.Attrs["http"].(map[string]any)
	if !ok || httpAttrs["path"] != "/v1/messages" || httpAttrs["status"] != int64(200) || httpAttrs["duration_ms"] != int64(12) {
		t.Fatalf("group attrs = %#v", entry.Attrs)
	}
	if _, duplicate := entry.Attrs["component"]; duplicate {
		t.Fatal("component duplicated in attrs")
	}
}

func TestTeeSkippedPathsOnlyBypassRing(t *testing.T) {
	t.Parallel()
	var stdout bytes.Buffer
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	for _, path := range []string{"/healthz", "/admin/logs/service", "/admin/logs/service?since=10"} {
		logger.Info("http request", "path", path)
	}
	entries, _, _ := ring.Since(0, 10)
	if len(entries) != 0 {
		t.Fatalf("skipped paths entered ring: %#v", entries)
	}
	if count := strings.Count(stdout.String(), "http request"); count != 3 {
		t.Fatalf("next handler received %d records", count)
	}
	logger.Info("http request", "path", "/v1/models")
	entries, _, _ = ring.Since(0, 10)
	if len(entries) != 1 {
		t.Fatalf("normal path missing from ring: %#v", entries)
	}
}

func TestTeeConcurrentWrites(t *testing.T) {
	t.Parallel()
	var stdout bytes.Buffer
	ring := NewRing(100)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	var wait sync.WaitGroup
	for worker := 0; worker < 10; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for index := 0; index < 10; index++ {
				logger.Info("concurrent", "component", "test")
			}
		}()
	}
	wait.Wait()
	entries, next, reset := ring.Since(0, 100)
	if reset || next != 100 || len(entries) != 100 {
		t.Fatalf("entries=%d next=%d reset=%v", len(entries), next, reset)
	}
	if count := strings.Count(stdout.String(), "concurrent"); count != 100 {
		t.Fatalf("stdout records = %d", count)
	}
}

func TestTeeForwardsHandlerErrorAndStillCaptures(t *testing.T) {
	t.Parallel()
	ring := NewRing(1)
	handler := Tee(errorHandler{}, ring)
	if err := handler.Handle(context.Background(), slog.Record{Message: "failure"}); err == nil {
		t.Fatal("next handler error was not returned")
	}
	entries, _, _ := ring.Since(0, 1)
	if len(entries) != 1 || entries[0].Message != "failure" {
		t.Fatalf("entries = %#v", entries)
	}
}

type errorHandler struct{}

func (errorHandler) Enabled(context.Context, slog.Level) bool  { return true }
func (errorHandler) Handle(context.Context, slog.Record) error { return errTestHandler }
func (h errorHandler) WithAttrs([]slog.Attr) slog.Handler      { return h }
func (h errorHandler) WithGroup(string) slog.Handler           { return h }

var errTestHandler = &handlerError{}

type handlerError struct{}

func (*handlerError) Error() string { return "handler error" }

func TestTeeLevelsAndSourceDefaults(t *testing.T) {
	var stdout bytes.Buffer
	ring := NewRing(20)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, &slog.HandlerOptions{Level: slog.LevelDebug}), ring))
	logger.Debug("d", "component", "misc")
	logger.Info("i")
	logger.Warn("w", "component", "proxy")
	logger.Error("e", "component", "http")
	logger.Log(context.Background(), slog.Level(12), "ve")
	entries, _, _ := ring.Since(0, 20)
	if len(entries) != 5 {
		t.Fatalf("entries = %d", len(entries))
	}
	wantLevels := []string{"debug", "info", "warn", "error", "error"}
	wantSources := []string{"misc", "server", "proxy", "http", "server"}
	for i, entry := range entries {
		if entry.Level != wantLevels[i] || entry.Source != wantSources[i] {
			t.Fatalf("entry %d = %+v", i, entry)
		}
	}
	for _, upper := range []string{`"level":"DEBUG"`, `"level":"INFO"`, `"level":"WARN"`, `"level":"ERROR"`} {
		if !strings.Contains(stdout.String(), upper) {
			t.Fatalf("stdout missing %s: %s", upper, stdout.String())
		}
	}
}

func TestNormalizeSlogLevelBoundaries(t *testing.T) {
	cases := []struct {
		in   slog.Level
		want string
	}{
		{-100, "debug"}, {-4, "debug"}, {-1, "debug"}, {0, "info"}, {3, "info"},
		{4, "warn"}, {7, "warn"}, {8, "error"}, {100, "error"},
	}
	for _, c := range cases {
		if got := normalizeSlogLevel(c.in); got != c.want {
			t.Fatalf("normalizeSlogLevel(%d) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestTeeRawMessageStripsMarkerAndAttrsPreserved(t *testing.T) {
	var stdout bytes.Buffer
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	logger.Warn("← reject model=- status=401", "component", "proxy", "_svclog_raw", true, "status", 401)
	logger.Info("no attrs message", "_svclog_raw", true)
	entries, _, _ := ring.Since(0, 10)
	if len(entries) != 2 {
		t.Fatalf("entries = %#v", entries)
	}
	if entries[0].Message != "← reject model=- status=401" || entries[0].Source != "proxy" || entries[0].Level != "warn" {
		t.Fatalf("entry0 = %+v", entries[0])
	}
	if entries[0].Attrs["status"] != int64(401) || entries[0].Attrs["_svclog_raw"] != nil {
		t.Fatalf("entry0 attrs = %#v", entries[0].Attrs)
	}
	if _, ok := entries[0].Attrs["component"]; ok {
		t.Fatalf("component leaked: %#v", entries[0].Attrs)
	}
	if entries[1].Message != "no attrs message" || entries[1].Attrs != nil {
		t.Fatalf("entry1 = %+v", entries[1])
	}
	if strings.Contains(stdout.String(), "_svclog_raw") {
		t.Fatalf("raw marker leaked to stdout: %s", stdout.String())
	}
}

func TestTeeSensitiveAttrsAndErrorStringified(t *testing.T) {
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&bytes.Buffer{}, nil), ring))
	logger.Warn("db failed",
		"api_key", "sk-live-secret", "password", "p@ss", "Authorization", "Bearer secret",
		"prompt_cache_key", "pc-123", "key", "plain-key", "tokens", 3,
		"error", errors.New("connection refused: timeout"),
		slog.Group("auth", "apiKey", "nested-secret", "duration_ms", 12),
	)
	entries, _, _ := ring.Since(0, 10)
	e := entries[0]
	if e.Attrs["api_key"] != "***" || e.Attrs["password"] != "***" || e.Attrs["Authorization"] != "***" {
		t.Fatalf("secrets not masked: %#v", e.Attrs)
	}
	if e.Attrs["prompt_cache_key"] != "pc-123" || e.Attrs["key"] != "plain-key" || e.Attrs["tokens"] != int64(3) {
		t.Fatalf("non-secrets wrongly masked: %#v", e.Attrs)
	}
	if e.Attrs["error"] != "connection refused: timeout" {
		t.Fatalf("error not stringified: %#v", e.Attrs["error"])
	}
	auth := e.Attrs["auth"].(map[string]any)
	if auth["apiKey"] != "***" || e.Attrs["duration_ms"] != int64(12) {
		t.Fatalf("group promotion/masking wrong: %#v", e.Attrs)
	}
	want := `db failed Authorization=*** api_key=*** auth.apiKey=*** duration_ms=12 error="connection refused: timeout" key=plain-key password=*** prompt_cache_key=pc-123 tokens=3`
	if e.Message != want {
		t.Fatalf("message = %q, want %q", e.Message, want)
	}
	raw, err := json.Marshal(e)
	if err != nil || strings.Contains(string(raw), `"error":{}`) || strings.Contains(string(raw), "sk-live-secret") {
		t.Fatalf("marshal = %s err=%v", raw, err)
	}
}

func TestTeeSkippedPathsExpandedAndExact(t *testing.T) {
	var stdout bytes.Buffer
	ring := NewRing(20)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	for _, p := range []string{"/healthz", "/livez", "/metrics", "/admin/logs/service", "/livez?x=1"} {
		logger.Info("probe", "path", p)
	}
	logger.Info("keep1", "path", "/livez/extra")
	logger.Info("drop-dotted-http-path", "http.path", "/metrics")
	logger.Info("keep2", slog.Group("http", slog.String("path", "/admin/logs")))
	entries, _, _ := ring.Since(0, 20)
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d: %#v", len(entries), entries)
	}
	if entries[0].Message != "keep1 path=/livez/extra" || entries[1].Message != "keep2 http.path=/admin/logs" {
		t.Fatalf("unexpected messages: %q / %q", entries[0].Message, entries[1].Message)
	}
	if strings.Count(stdout.String(), "probe") != 5 || strings.Count(stdout.String(), "drop-dotted") != 1 {
		t.Fatalf("stdout did not receive all skipped records")
	}
}

type namedProto string

func TestTeeFormatAttrValueVariants(t *testing.T) {
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&bytes.Buffer{}, nil), ring))
	logger.Info("m", "p", namedProto("open chat"), "empty", "", "nil", nil, "b", true, "q", `a"b`)
	e, _, _ := ring.Since(0, 10)
	want := `m b=true empty=- nil=- p="open chat" q="a\"b"`
	if e[0].Message != want {
		t.Fatalf("got %q want %q", e[0].Message, want)
	}
}

func TestRingPushNormalizesAndKeepsMultiline(t *testing.T) {
	ring := NewRing(10)
	ring.Push("INFO", "proxy", "line1\nline2")
	ring.Push("Warning", "", "w")
	ring.Push(" ERROR ", "policy", "e")
	ring.Push("debug", "resolve", "d")
	ring.Push("", "chat", "default")
	entries, _, _ := ring.Since(0, 10)
	wantLevels := []string{"info", "warn", "error", "debug", "info"}
	wantSources := []string{"proxy", "server", "policy", "resolve", "chat"}
	for i := range entries {
		if entries[i].Level != wantLevels[i] || entries[i].Source != wantSources[i] || entries[i].Attrs != nil {
			t.Fatalf("push %d = %+v", i, entries[i])
		}
	}
	if entries[0].Message != "line1\nline2" || entries[4].Seq != 5 {
		t.Fatalf("multiline or seq broken: %+v", entries[0])
	}
}

func TestTeeDottedSensitiveKeysMaskedInAttrsAndMessage(t *testing.T) {
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&bytes.Buffer{}, nil), ring))
	logger.Warn("dotted",
		"auth.token", "at-secret-1",
		"http.api_key", "hk-secret-2",
		"config.api_key", "ck-secret-3",
		"proxy.authorization", "pa-secret-4",
		"prompt_cache_key", "pc-keep-99",
	)
	entries, _, _ := ring.Since(0, 10)
	if len(entries) != 1 {
		t.Fatalf("entries = %d", len(entries))
	}
	e := entries[0]
	for k, v := range map[string]string{"auth.token": "***", "http.api_key": "***", "config.api_key": "***", "proxy.authorization": "***", "prompt_cache_key": "pc-keep-99"} {
		if e.Attrs[k] != v {
			t.Fatalf("Attrs[%q] = %#v, want %v", k, e.Attrs[k], v)
		}
	}
	for _, pair := range []string{"auth.token=***", "http.api_key=***", "config.api_key=***", "proxy.authorization=***", "prompt_cache_key=pc-keep-99"} {
		if !strings.Contains(e.Message, pair) {
			t.Fatalf("Message missing %q: %s", pair, e.Message)
		}
	}
	raw, _ := json.Marshal(e)
	for _, secret := range []string{"at-secret-1", "hk-secret-2", "ck-secret-3", "pa-secret-4"} {
		if strings.Contains(e.Message, secret) || strings.Contains(string(raw), secret) {
			t.Fatalf("secret %q leaked in message/attrs: %s", secret, e.Message)
		}
	}
}

func TestTeeRecursiveSanitizeKindAnyAndSensitiveGroups(t *testing.T) {
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&bytes.Buffer{}, nil), ring))
	logger.Info("rec",
		slog.Any("cfg", map[string]any{
			"api_key": "sk-x",
			"list":    []any{map[string]any{"token": "t-y"}, "plain-ok"},
		}),
		slog.Group("credentials", "value", "grp-parent-secret"),
		slog.Group("outer", slog.Any("m", map[string]any{"cookie": "nested-cookie-secret"})),
	)
	logger.WithGroup("password").With("sub", "with-group-secret").Info("rec2", "k", "v")
	entries, _, _ := ring.Since(0, 10)
	if len(entries) != 2 {
		t.Fatalf("entries = %d", len(entries))
	}
	e := entries[0]
	cfg, ok := e.Attrs["cfg"].(map[string]any)
	if !ok || cfg["api_key"] != "***" {
		t.Fatalf("cfg api_key not masked: %#v", e.Attrs["cfg"])
	}
	list, ok := cfg["list"].([]any)
	if !ok || len(list) != 2 || list[1] != "plain-ok" {
		t.Fatalf("cfg list wrong: %#v", cfg["list"])
	}
	first, ok := list[0].(map[string]any)
	if !ok || first["token"] != "***" {
		t.Fatalf("list[0] token not masked: %#v", list[0])
	}
	if e.Attrs["credentials"] != "***" {
		t.Fatalf("sensitive parent group not masked to ***: %#v", e.Attrs["credentials"])
	}
	outer, ok := e.Attrs["outer"].(map[string]any)
	if !ok {
		t.Fatalf("outer group missing: %#v", e.Attrs["outer"])
	}
	m, ok := outer["m"].(map[string]any)
	if !ok || m["cookie"] != "***" {
		t.Fatalf("nested group map cookie not masked: %#v", outer["m"])
	}

	raw0, _ := json.Marshal(entries)
	for _, secret := range []string{"sk-x", "t-y", "grp-parent-secret", "nested-cookie-secret", "with-group-secret"} {
		if strings.Contains(entries[0].Message, secret) || strings.Contains(entries[1].Message, secret) || strings.Contains(string(raw0), secret) {
			t.Fatalf("secret %q leaked: msg0=%s msg1=%s", secret, entries[0].Message, entries[1].Message)
		}
	}
	if entries[1].Message != "rec2 password.k=*** password.sub=***" {
		t.Fatalf("WithGroup sensitive parent message = %q", entries[1].Message)
	}
}

func TestTeeNestedRawMarkerDoesNotTriggerRawOrLeakStdout(t *testing.T) {
	var stdout bytes.Buffer
	ring := NewRing(20)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	logger.Info("msg-1", "k", "v", slog.Group("grp", "_svclog_raw", true, "nested", "x"))
	logger.With("_svclog_raw", true).Info("msg-2", "k2", "v2")
	logger.WithGroup("g2").With("_svclog_raw", true).Info("msg-3", "k3", "v3")

	entries, _, _ := ring.Since(0, 20)
	if len(entries) != 3 {
		t.Fatalf("entries = %d", len(entries))
	}
	if entries[0].Message != "msg-1 grp.nested=x k=v" || entries[0].Attrs["k"] != "v" {
		t.Fatalf("nested marker caused raw mode or attr loss: %+v", entries[0])
	}
	grp, ok := entries[0].Attrs["grp"].(map[string]any)
	if !ok || grp["nested"] != "x" {
		t.Fatalf("grp attrs = %#v", entries[0].Attrs["grp"])
	}
	for _, e := range entries {
		if e.Message == "msg-2" || e.Message == "msg-3" {
			t.Fatalf("With _svclog_raw wrongly triggered raw mode: %+v", e)
		}
		if _, ok := e.Attrs["_svclog_raw"]; ok {
			t.Fatalf("marker leaked into top Attrs: %#v", e.Attrs)
		}
	}
	if !strings.Contains(entries[1].Message, "k2=v2") || !strings.Contains(entries[2].Message, "k3=v3") {
		t.Fatalf("k=v lost in With marker cases: %q / %q", entries[1].Message, entries[2].Message)
	}
	if strings.Contains(stdout.String(), "_svclog_raw") {
		t.Fatalf("marker leaked to stdout: %s", stdout.String())
	}
}

func TestTeeThreeWayRedactionEightFormsAndRawMarker(t *testing.T) {
	type tc struct {
		name    string
		secrets []string
		emit    func(l *slog.Logger)
		rawMode bool
	}
	cases := []tc{
		{
			name:    "map_and_slice_nested_api_key_token",
			secrets: []string{"map-sec-1", "slice-sec-2"},
			emit: func(l *slog.Logger) {
				l.Info("m_map", slog.Any("cfg", map[string]any{
					"api_key": "map-sec-1",
					"list":    []any{map[string]any{"token": "slice-sec-2"}},
				}))
			},
		},
		{
			name:    "slog_group_http_api_key",
			secrets: []string{"grp-leaf-sec-3"},
			emit:    func(l *slog.Logger) { l.Info("m_grp", slog.Group("http", slog.String("api_key", "grp-leaf-sec-3"))) },
		},
		{
			name:    "slog_group_password_parent_v",
			secrets: []string{"grp-parent-sec-4"},
			emit: func(l *slog.Logger) {
				l.Info("m_grp_parent", slog.Group("password", slog.String("v", "grp-parent-sec-4")))
			},
		},
		{
			name:    "with_group_credentials_v",
			secrets: []string{"grp-with-sec-5"},
			emit:    func(l *slog.Logger) { l.WithGroup("credentials").Info("m_with_grp", "v", "grp-with-sec-5") },
		},
		{
			name:    "dot_key_auth_token",
			secrets: []string{"dot-sec-6"},
			emit:    func(l *slog.Logger) { l.Info("m_dot", slog.String("auth.token", "dot-sec-6")) },
		},
		{
			name:    "with_dot_key_auth_token",
			secrets: []string{"with-dot-sec-7"},
			emit:    func(l *slog.Logger) { l.With("auth.token", "with-dot-sec-7").Info("m_with_dot") },
		},
		{
			name:    "with_group_password_leaf_v",
			secrets: []string{"wg-secret-8"},
			emit:    func(l *slog.Logger) { l.WithGroup("password").Info("m", "v", "wg-secret-8") },
		},
		{
			name:    "map_string_string_api_key",
			secrets: []string{"mss-sec-9"},
			emit: func(l *slog.Logger) {
				l.Info("m_mss", slog.Any("mss", map[string]string{"api_key": "mss-sec-9", "k": "keep"}))
			},
		},
		{
			name:    "with_raw_marker_consistency",
			rawMode: true,
			emit:    func(l *slog.Logger) { l.With("_svclog_raw", true).Info("raw-with-msg", "k", "v-val-8") },
		},
	}

	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			var textBuf, jsonBuf bytes.Buffer
			ringText := NewRing(50)
			ringJSON := NewRing(50)
			c.emit(slog.New(Tee(slog.NewTextHandler(&textBuf, nil), ringText)))
			c.emit(slog.New(Tee(slog.NewJSONHandler(&jsonBuf, nil), ringJSON)))

			entriesText, _, _ := ringText.Since(0, 50)
			entriesJSON, _, _ := ringJSON.Since(0, 50)
			if len(entriesText) != 1 || len(entriesJSON) != 1 {
				t.Fatalf("ring entries text=%d json=%d want 1", len(entriesText), len(entriesJSON))
			}
			e, ej := entriesText[0], entriesJSON[0]
			attrsJSON, _ := json.Marshal(e.Attrs)
			attrsJSON2, _ := json.Marshal(ej.Attrs)
			nextText, nextJSON := textBuf.String(), jsonBuf.String()
			positions := map[string]string{
				"next_text":  nextText,
				"next_json":  nextJSON,
				"ring_attrs": string(attrsJSON),
				"ring_msg":   e.Message,
			}
			for place, content := range positions {
				if strings.Count(content, "_svclog_raw") != 0 {
					t.Fatalf("%s leaked _svclog_raw marker: %s", place, content)
				}
				for _, sec := range c.secrets {
					if n := strings.Count(content, sec); n != 0 {
						t.Fatalf("secret %q leaked %d times in %s: %s", sec, n, place, content)
					}
				}
			}
			if string(attrsJSON) != string(attrsJSON2) || e.Message != ej.Message {
				t.Fatalf("ring inconsistent between TextHandler and JSONHandler next: %s vs %s", attrsJSON, attrsJSON2)
			}
			if c.rawMode {
				if e.Attrs["k"] != "v-val-8" || !strings.Contains(e.Message, "v-val-8") || !strings.Contains(e.Message, "raw-with-msg") {
					t.Fatalf("raw marker case lost ring fields: %+v", e)
				}
				for _, content := range []string{nextText, nextJSON} {
					if !strings.Contains(content, "v-val-8") {
						t.Fatalf("raw marker case lost k=v in next: %s", content)
					}
				}
			}
			if c.name == "map_string_string_api_key" {
				if !strings.Contains(nextJSON, `"k":"keep"`) || !strings.Contains(e.Message, "keep") {
					t.Fatalf("non-sensitive map value keep should remain: nextJSON=%s msg=%s", nextJSON, e.Message)
				}
			}
		})
	}
}

func TestTeeNextPreservesNonSensitiveTypesGroupsAndMessage(t *testing.T) {
	var jsonBuf, textBuf bytes.Buffer
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&jsonBuf, nil), ring)).With("req_id", "r-100")
	logger.Info("ok-msg",
		"status", 200,
		"stream", true,
		"ratio", 1.5,
		"when_ms", 12,
		slog.Group("http", slog.Int("port", 8080), slog.String("method", "POST"), slog.String("prompt_cache_key", "pc-keep")),
		slog.Any("meta", map[string]any{"region": "us-west", "nested": map[string]any{"code": 42}}),
	)
	slog.New(Tee(slog.NewTextHandler(&textBuf, nil), nil)).Info("ok-msg", "status", 200, "stream", true)

	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(jsonBuf.String())), &m); err != nil {
		t.Fatalf("decode next JSON: %v raw=%s", err, jsonBuf.String())
	}
	if m["msg"] != "ok-msg" {
		t.Fatalf("next JSON msg changed: %#v", m["msg"])
	}
	if v, ok := m["status"].(float64); !ok || v != 200 {
		t.Fatalf("next JSON status must stay number 200: %#v (%T)", m["status"], m["status"])
	}
	if v, ok := m["stream"].(bool); !ok || !v {
		t.Fatalf("next JSON stream must stay bool true: %#v (%T)", m["stream"], m["stream"])
	}
	if v, ok := m["ratio"].(float64); !ok || v != 1.5 {
		t.Fatalf("next JSON ratio must stay float64: %#v", m["ratio"])
	}
	if m["req_id"] != "r-100" {
		t.Fatalf("next JSON With attr lost: %#v", m["req_id"])
	}
	httpGroup, ok := m["http"].(map[string]any)
	if !ok || httpGroup["port"] != float64(8080) || httpGroup["method"] != "POST" || httpGroup["prompt_cache_key"] != "pc-keep" {
		t.Fatalf("next JSON non-sensitive group structure changed: %#v", m["http"])
	}
	meta, ok := m["meta"].(map[string]any)
	if !ok || meta["region"] != "us-west" || meta["nested"].(map[string]any)["code"] != float64(42) {
		t.Fatalf("next JSON non-sensitive map structure changed: %#v", m["meta"])
	}
	if !strings.Contains(textBuf.String(), `msg=ok-msg`) || !strings.Contains(textBuf.String(), `status=200`) || !strings.Contains(textBuf.String(), `stream=true`) {
		t.Fatalf("next TextHandler lost plain fields: %s", textBuf.String())
	}
	entries, _, _ := ring.Since(0, 10)
	if len(entries) != 1 || entries[0].Attrs["status"] != int64(200) || entries[0].Attrs["stream"] != true {
		t.Fatalf("ring non-sensitive attrs changed: %+v", entries)
	}
}
