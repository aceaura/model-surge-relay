package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/ratelimit"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

type dbgEventCaptureLogger struct {
	entries []LogEntry
}

func (c *dbgEventCaptureLogger) GatewayRequest(e LogEntry) {
	c.entries = append(c.entries, e)
}

func countPrefixMessages(entries []svclog.Entry, prefix string) int {
	n := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Message, prefix) {
			n++
		}
	}
	return n
}

func TestGatewayDebugHappyPathSingleStreamSequence(t *testing.T) {
	f := newFixture(t, 3)
	ring := svclog.NewRing(200)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chat","usage":{"prompt_tokens":11,"completion_tokens":5},"note":"member-secret"}`+"\n")
	}))
	defer up.Close()
	f.routeWithPolicy(t, domain.OrderRoundRobin, nil, draft("up-a", up.URL, domain.OpenAIChat))
	capLog := &dbgEventCaptureLogger{}
	srv := &Server{
		Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second),
		Settings: f.settingsService, Logger: capLog, DebugSink: ring,
	}
	f.handler = srv.Handler()

	res := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","messages":[{"role":"user","content":"hi"}]}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
	}
	entries, _, _ := ring.Since(0, 200)
	if len(entries) != 4 {
		t.Fatalf("expected 4 channel-P debug entries, got %d: %#v", len(entries), entries)
	}
	wantSrc := []string{"resolve", "policy", "proxy", "proxy"}
	for i, src := range wantSrc {
		if entries[i].Source != src || entries[i].Level != "info" {
			t.Fatalf("entry %d source/level = %s/%s, want %s/info", i, entries[i].Source, entries[i].Level, src)
		}
	}
	if !strings.HasPrefix(entries[0].Message, "model=public → policy=internal mode=round_robin protocol=chat_completions stream=false upstreams=1 request_id=") {
		t.Fatalf("resolve message = %q", entries[0].Message)
	}
	if !strings.HasPrefix(entries[1].Message, "model=public upstream=up-a native=native-up-a policy=internal mode=round_robin attempt=1 candidates=1 excluded=0 request_id=") {
		t.Fatalf("policy message = %q", entries[1].Message)
	}
	if !strings.HasPrefix(entries[2].Message, "→ POST ") || !strings.Contains(entries[2].Message, "model=public upstream=up-a native=native-up-a") || !strings.Contains(entries[2].Message, "attempt=1") {
		t.Fatalf("request arrow message = %q", entries[2].Message)
	}
	if !strings.HasPrefix(entries[3].Message, "← 200 application/json model=public upstream=up-a native=native-up-a attempt=1") ||
		!strings.Contains(entries[3].Message, `"note":"***"`) {
		t.Fatalf("response arrow message = %q", entries[3].Message)
	}
	rid := strings.TrimPrefix(entries[0].Message[strings.Index(entries[0].Message, "request_id="):], "request_id=")
	for i, e := range entries {
		if !strings.Contains(e.Message, "request_id="+rid) {
			t.Errorf("entry %d request_id differs: %s", i, e.Message)
		}
		for _, leak := range []string{"member-secret", "gateway-secret", "%!"} {
			if strings.Contains(e.Message, leak) {
				t.Errorf("entry %d leaked %q: %s", i, leak, e.Message)
			}
		}
	}
	if len(capLog.entries) != 1 || capLog.entries[0].Status != 200 || capLog.entries[0].Attempts != 1 || capLog.entries[0].Error != "" {
		t.Fatalf("terminal LogEntry = %+v", capLog.entries)
	}
}

func TestGatewayDebugFailoverEmitsEachAttemptAndRetryLine(t *testing.T) {
	f := newFixture(t, 3)
	ring := svclog.NewRing(300)
	upBad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":{"message":"bad gateway member-secret"}}`)
	}))
	defer upBad.Close()
	upGood := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer upGood.Close()
	f.routeWithPolicy(t, domain.OrderFailover, nil, draft("up-bad", upBad.URL, domain.OpenAIChat), draft("up-good", upGood.URL, domain.OpenAIChat))
	capLog := &dbgEventCaptureLogger{}
	srv := &Server{
		Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second),
		Settings: f.settingsService, Logger: capLog, DebugSink: ring,
	}
	f.handler = srv.Handler()

	res := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","messages":[{"role":"user","content":"hi"}]}`)
	if res.Code != http.StatusOK {
		t.Fatalf("failover status = %d body=%s", res.Code, res.Body.String())
	}
	entries, _, _ := ring.Since(0, 300)
	// Expected sequence of source + kind markers.
	type wantStep struct {
		src    string
		prefix string
		level  string
	}
	want := []wantStep{
		{"resolve", "model=public → policy=internal", "info"},
		{"policy", "model=public upstream=up-bad", "info"},
		{"proxy", "→ POST ", "info"},
		{"proxy", "← 503 ", "warn"},
		{"proxy", "↻ retry model=public upstream=up-bad policy=internal attempt=2/", "warn"},
		{"policy", "model=public upstream=up-good", "info"},
		{"proxy", "→ POST ", "info"},
		{"proxy", "← 200 ", "info"},
	}
	if len(entries) != len(want) {
		t.Fatalf("ring entries = %d, want %d:\n%s", len(entries), len(want), debugMessagesDump(entries))
	}
	for i, w := range want {
		e := entries[i]
		if e.Source != w.src || e.Level != w.level || !strings.HasPrefix(e.Message, w.prefix) {
			t.Fatalf("step %d got (%s, %s, %q), want (%s, %s, %q)", i, e.Source, e.Level, e.Message, w.src, w.level, w.prefix)
		}
	}
	if !strings.Contains(entries[3].Message, "body=(not captured)") || strings.Contains(entries[3].Message, "bad gateway") {
		t.Fatalf("503 attempt must use zero-drain body placeholder: %q", entries[3].Message)
	}
	for i, e := range entries {
		if strings.Contains(e.Message, "member-secret") {
			t.Fatalf("entry %d leaked 503 secret %s", i, e.Message)
		}
	}
	if !strings.Contains(entries[4].Message, " status=503 reason=status_5xx request_id=") {
		t.Fatalf("retry reason = %q", entries[4].Message)
	}
	if len(capLog.entries) != 1 || capLog.entries[0].Status != 200 || capLog.entries[0].Attempts != 2 {
		t.Fatalf("terminal entry = %+v", capLog.entries)
	}
}

func debugMessagesDump(entries []svclog.Entry) string {
	var b strings.Builder
	for i, e := range entries {
		b.WriteString(strings.TrimSpace(e.Message[:minInt(len(e.Message), 90)]))
		if i < len(entries)-1 {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestGatewayDebugRejectSourcesMatrix(t *testing.T) {
	t.Run("unauthorized wrong key is proxy and emits no debug attempts", func(t *testing.T) {
		f := newFixture(t, 3)
		ring := svclog.NewRing(100)
		capLog := &dbgEventCaptureLogger{}
		srv := &Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService, Logger: capLog, DebugSink: ring}
		f.handler = srv.Handler()
		req := httptest.NewRequest(http.MethodPost, domain.OpenAIChat.Path(), strings.NewReader(`{"model":"public"}`))
		req.Header.Set("Authorization", "Bearer wrong-key")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || len(capLog.entries) != 1 {
			t.Fatalf("401 code/entries = %d/%d", rec.Code, len(capLog.entries))
		}
		e := capLog.entries[0]
		if e.RejectSource != "proxy" || e.Error != "unauthorized" || e.Attempts != 0 {
			t.Fatalf("reject entry = %+v", e)
		}
		ringEntries, _, _ := ring.Since(0, 100)
		if len(ringEntries) != 0 {
			t.Fatalf("DebugSink must be empty on unauthorized, got %d", len(ringEntries))
		}
	})

	t.Run("unknown model is resolve reject with model empty and secret free", func(t *testing.T) {
		f := newFixture(t, 3)
		ring := svclog.NewRing(100)
		capLog := &dbgEventCaptureLogger{}
		srv := &Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService, Logger: capLog, DebugSink: ring}
		f.handler = srv.Handler()
		res := f.call(t, domain.OpenAIChat.Path(), `{"model":"no-such-model-please"}`)
		if res.Code != http.StatusNotFound || len(capLog.entries) != 1 {
			t.Fatalf("404 code/entries = %d/%d", res.Code, len(capLog.entries))
		}
		e := capLog.entries[0]
		if e.RejectSource != "resolve" || e.Error != "not_found" || e.Model != "" || e.Attempts != 0 {
			t.Fatalf("reject entry = %+v", e)
		}
		ringEntries, _, _ := ring.Since(0, 100)
		if len(ringEntries) != 0 {
			t.Fatalf("DebugSink must be empty on not_found route reject, got %d", len(ringEntries))
		}
	})

	t.Run("disabled downstream is policy reject", func(t *testing.T) {
		f := newFixture(t, 3)
		ring := svclog.NewRing(100)
		downstream, _ := f.routeWithPolicy(t, domain.OrderFailover, nil, draft("up-a", "http://127.0.0.1:1", domain.OpenAIChat))
		if _, err := f.store.UpdateDownstream(t.Context(), downstream.ID, downstream.Name, downstream.Note, false, downstream.PolicyID); err != nil {
			t.Fatal(err)
		}
		capLog := &dbgEventCaptureLogger{}
		srv := &Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService, Logger: capLog, DebugSink: ring}
		f.handler = srv.Handler()
		res := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if res.Code != http.StatusForbidden || len(capLog.entries) != 1 {
			t.Fatalf("403 code/entries = %d/%d body=%s", res.Code, len(capLog.entries), res.Body.String())
		}
		e := capLog.entries[0]
		if e.RejectSource != "policy" || e.Error != "disabled" || e.Attempts != 0 {
			t.Fatalf("reject entry = %+v", e)
		}
		if countPrefixMessages(mustRing(ring), "→") != 0 {
			t.Fatal("no request arrow expected for disabled downstream")
		}
	})

	t.Run("rpm rate limit is policy reject and emits no attempt lines", func(t *testing.T) {
		f := newFixture(t, 3)
		ring := svclog.NewRing(100)
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer up.Close()
		_, _ = f.routeWithPolicy(t, domain.OrderRoundRobin, nil, draft("rr-member", up.URL, domain.OpenAIChat))
		policyID := mustRoutePolicyID(t, f.store, "public")
		downstream, err := f.store.CreateDownstreamWithLimits(t.Context(), domain.DownstreamInput{
			Name: "rl-dbg", Enabled: true, PolicyID: policyID, RPM: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		_ = downstream
		capLog := &dbgEventCaptureLogger{}
		srv := &Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService, Logger: capLog, DebugSink: ring, RateLimiter: ratelimit.New(nil)}
		f.handler = srv.Handler()
		r1 := f.call(t, domain.OpenAIChat.Path(), `{"model":"rl-dbg"}`)
		r2 := f.call(t, domain.OpenAIChat.Path(), `{"model":"rl-dbg"}`)
		if r1.Code != http.StatusOK || r2.Code != http.StatusTooManyRequests {
			t.Fatalf("rpm statuses = %d/%d", r1.Code, r2.Code)
		}
		last := capLog.entries[len(capLog.entries)-1]
		if last.RejectSource != "policy" || last.Error != "rate_limit_exceeded" || last.Attempts != 0 {
			t.Fatalf("rpm reject entry = %+v", last)
		}
		// Only the 1st (allowed) request produced →/← lines; the rejected 2nd request produced 0 DebugSink lines.
		if got := countPrefixMessages(mustRing(ring), "→"); got != 1 {
			t.Fatalf("request arrow count = %d, want 1", got)
		}
	})

	t.Run("capability unsupported is policy reject", func(t *testing.T) {
		f := newFixture(t, 3)
		ring := svclog.NewRing(100)
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer up.Close()
		input := draft("text-only", up.URL, domain.OpenAIChat)
		input.Capabilities.Vision = domain.TriUnsupported
		_, _ = f.routeWithPolicy(t, domain.OrderRoundRobin, nil, input)
		capLog := &dbgEventCaptureLogger{}
		srv := &Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService, Logger: capLog, DebugSink: ring}
		f.handler = srv.Handler()
		res := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://img.invalid/a.png"}}]}]}`)
		if res.Code != http.StatusBadRequest || len(capLog.entries) != 1 {
			t.Fatalf("capability status = %d body=%s", res.Code, res.Body.String())
		}
		e := capLog.entries[0]
		if e.RejectSource != "policy" || e.Error != "capability_unsupported" || e.Attempts != 0 {
			t.Fatalf("capability reject entry = %+v", e)
		}
		if got := countPrefixMessages(mustRing(ring), "→"); got != 0 {
			t.Fatalf("capability reject emitted %d request arrows", got)
		}
	})
}

func mustRing(r *svclog.Ring) []svclog.Entry {
	entries, _, _ := r.Since(0, 1000)
	return entries
}
