package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

type dbgAuthFailAdapter struct {
	protocol.Adapter
}

func (dbgAuthFailAdapter) ApplyAuth(http.Header, domain.Upstream) error {
	return errors.New("auth signer failure with secret-token")
}

func dbgNewAttempt(sink EventSink) Attempt {
	return Attempt{
		Client:      NewClient(2 * time.Second),
		Adapter:     protocol.For(domain.OpenAIChat),
		RetryPolicy: DefaultRetryPolicy(),
		DebugSink:   sink,
		Model:       "chat-main",
		Policy:      "主力分组",
		RequestID:   "req-123",
		AttemptNum:  1,
	}
}

func TestDebugBodyExamplesAndRedaction(t *testing.T) {
	inA := `{"model":"k3.2-flash","messages":[{"role":"user","content":"hi"},{"role":"user","content":"hi2"}],"system":"You are helpful","tools":[{"type":"function","function":{"name":"get_weather","description":"..."}},{"name":"search"}],"apiKey":"sk-live-abcdef123456","prompt_cache_key":"pc-123","nested":{"password":"p@ss","timeout_ms":30},"image_url":"data:image/png;base64,iVBORw0KGgoAAA"}`
	wantA := `{"apiKey":"***","image_url":"[image data]","messages":"(2 items omitted)","model":"k3.2-flash","nested":{"password":"***","timeout_ms":30},"prompt_cache_key":"pc-123","system":"(15 chars omitted)","tools":"(2 tools: get_weather, search)"}`
	if got := requestDebugBody([]byte(inA)); got != wantA {
		t.Fatalf("example A mismatch:\n got %s\nwant %s", got, wantA)
	}

	inB := `{"id":"chatcmpl_1","choices":[{"message":{"role":"assistant","content":"你的密钥 sk-upstream-999 和 api_key=abc123 都不应外泄"}}],"token":"tok-secret-value","usage":{"prompt_tokens":10}}`
	wantB := `{"choices":[{"message":{"content":"你的密钥 *** 和 api_key=abc123 都不应外泄","role":"assistant"}}],"id":"chatcmpl_1","token":"***","usage":{"prompt_tokens":10}}`
	if got := responseDebugBody([]byte(inB), int64(len(inB)), "sk-upstream-999"); got != wantB {
		t.Fatalf("example B mismatch:\n got %s\nwant %s", got, wantB)
	}

	inC := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"收到 key=sk-ant-api03-REALKEY\"}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}"
	wantC := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"收到 key=***\"}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}"
	if got := responseDebugBody([]byte(inC), int64(len(inC)), "sk-ant-api03-REALKEY"); got != wantC {
		t.Fatalf("example C mismatch:\n got %q\nwant %q", got, wantC)
	}

	longRaw := strings.Repeat("x", 65536)
	gotD := responseDebugBody([]byte(longRaw), 150000)
	wantD := strings.Repeat("x", 2000) + "…(65536 chars total) …(150000 bytes total)"
	if gotD != wantD {
		t.Fatalf("example D mismatch: got len=%d tail=%q", len(gotD), gotD[len(gotD)-80:])
	}

	if got := responseDebugBody(nil, 0); got != "(empty)" {
		t.Fatalf("example E empty = %q", got)
	}
	if got := requestDebugBody([]byte("   ")); got != "(empty)" {
		t.Fatalf("blank request body = %q", got)
	}

	// Non-JSON request bodies run plainSecretRe; JSON bodies preserve in-text key=value by key-name rule only.
	plain := requestDebugBody([]byte("token=abc123 password=xyz789 api_key=sk-xyz"))
	if strings.Contains(plain, "abc123") || strings.Contains(plain, "xyz789") || strings.Contains(plain, "sk-xyz") {
		t.Fatalf("plain secret leak: %s", plain)
	}
	// Bearer 凭据先被 bearerTokenRe 掩码为 ***，随后通用 key[:=]value 也不会把 Bearer 后留成原文。
	respBearer := responseDebugBody([]byte("Authorization: Bearer upstream-secret"), int64(len("Authorization: Bearer upstream-secret")), "upstream-secret")
	if strings.Contains(respBearer, "upstream-secret") || !strings.Contains(respBearer, "***") {
		t.Fatalf("response bearer known-secret masking failed: %q", respBearer)
	}
	unknownBearer := responseDebugBody([]byte("Authorization: Bearer sk-live-abcdef123"), int64(len("Authorization: Bearer sk-live-abcdef123")))
	if strings.Contains(unknownBearer, "sk-live-abcdef123") || strings.Contains(unknownBearer, "Bearer sk-") || !strings.Contains(unknownBearer, "***") {
		t.Fatalf("unknown bearer token leaked or left after Bearer: %q", unknownBearer)
	}
	if strings.Contains(plain, "\\n") {
		t.Fatalf("escaped newline leaked: %s", plain)
	}

	// Remaining long-text keys, case sensitivity, non-secret lookalike keys, and image prefix trimming/casing.
	extra := requestDebugBody([]byte(`{"instructions":"hello world","system_instruction":"abc","prompt":"p","contents":[1,2],"input":"in","Messages":"kept-case","key":"keep-key","monkey":"keep-monkey","img":"  DATA:IMAGE/png;base64,xyz"}`))
	for _, want := range []string{
		`"instructions":"(11 chars omitted)"`, `"system_instruction":"(3 chars omitted)"`,
		`"prompt":"(1 chars omitted)"`, `"contents":"(2 items omitted)"`, `"input":"(2 chars omitted)"`,
		`"Messages":"kept-case"`, `"key":"keep-key"`, `"monkey":"keep-monkey"`, `"img":"[image data]"`,
	} {
		if !strings.Contains(extra, want) {
			t.Errorf("extra request missing %s in %s", want, extra)
		}
	}

	respSecrets := responseDebugBody([]byte(`{"api_key":"a","api-key":"b","client_secret":"c","password":"d","authorization":"e","access_token":"f"}`), 100)
	for _, leaked := range []string{`"a"`, `"b"`, `"c"`, `"d"`, `"e"`, `"f"`} {
		if strings.Contains(respSecrets, leaked) {
			t.Errorf("response secret leaked %s: %s", leaked, respSecrets)
		}
	}
}

func TestDebugQuoteTokenMediaTypeAndSafeEndpoint(t *testing.T) {
	cases := map[string]string{
		"":        "-",
		"  ":      "-",
		"-":       "-",
		"plain":   "plain",
		"主力分组":    "主力分组",
		"Kimi 01": `"Kimi 01"`,
		`up "a"`:  `"up \"a\""`,
		"has\nnl": `"has\nnl"`,
	}
	for in, want := range cases {
		if got := svclog.QuoteToken(in); got != want {
			t.Errorf("QuoteToken(%q) = %q, want %q", in, got, want)
		}
	}
	if got := safeEndpoint("https://api.example.com/v1/chat?api_key=supersecret#frag"); got != "https://api.example.com/v1/chat" {
		t.Fatalf("safeEndpoint query strip = %q", got)
	}
	if got := safeEndpoint("https://api.example.com/v1?x=1\r\nInjected: yes"); strings.ContainsAny(got, "\r\n") || strings.Contains(got, "x=1") {
		t.Fatalf("safeEndpoint crlf/query = %q", got)
	}
	if got := mediaTypeOf(""); got != "-" {
		t.Fatalf("mediaTypeOf empty = %q", got)
	}
	if got := mediaTypeOf("Application/JSON; charset=utf-8"); got != "application/json" {
		t.Fatalf("mediaTypeOf json = %q", got)
	}
}

func TestAttemptDebugJSONSuccessExactLinesAndSecretFree(t *testing.T) {
	ring := svclog.NewRing(100)
	a := dbgNewAttempt(ring)
	respBody := `{"id":"c1","choices":[{"message":{"role":"assistant","content":"echo upstream-secret"}}]}`
	a.Client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer upstream-secret" {
			t.Errorf("upstream auth header = %q", r.Header.Get("Authorization"))
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json; charset=utf-8"}},
			Body:       io.NopCloser(strings.NewReader(respBody)),
		}, nil
	})}
	up := testUpstream("http://upstream.test")
	w := httptest.NewRecorder()
	res := a.Execute(context.Background(), w, inbound(`{"model":"chat-main","messages":[{"role":"user","content":"ping"}]}`),
		up, []byte(`{"model":"chat-main","messages":[{"role":"user","content":"ping"}]}`), false)
	if res.Status != 200 || res.Err != nil || res.Metrics.ResponseBytes != int64(len(respBody)) {
		t.Fatalf("result = %+v", res)
	}
	if w.Body.String() != respBody {
		t.Fatalf("client body changed by debug capture: %q", w.Body.String())
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 2 {
		t.Fatalf("ring len = %d, want 2: %#v", len(entries), entries)
	}
	e0, e1 := entries[0], entries[1]
	endpoint, _ := a.Adapter.Endpoint(up.BaseURL)
	wantPrefix0 := "→ POST " + endpoint + " model=chat-main upstream=upstream native=native protocol=chat_completions policy=主力分组 attempt=1 request_id=req-123 body="
	if e0.Level != "info" || e0.Source != "proxy" || !strings.HasPrefix(e0.Message, wantPrefix0) ||
		!strings.HasSuffix(e0.Message, `body={"messages":"(1 items omitted)","model":"native"}`) {
		t.Fatalf("e0 mismatch: level=%s src=%s msg=%s", e0.Level, e0.Source, e0.Message)
	}
	if e1.Level != "info" || e1.Source != "proxy" ||
		!strings.HasPrefix(e1.Message, "← 200 application/json model=chat-main upstream=upstream native=native attempt=1 duration_ms=") ||
		!strings.Contains(e1.Message, " ttfb_ms=") || !strings.HasSuffix(e1.Message, `request_id=req-123 (`+strconv.Itoa(len(respBody))+` bytes) body={"choices":[{"message":{"content":"echo ***","role":"assistant"}}],"id":"c1"}`) {
		t.Fatalf("e1 mismatch: level=%s src=%s msg=%s", e1.Level, e1.Source, e1.Message)
	}
	for _, e := range entries {
		for _, secret := range []string{"upstream-secret", "client-secret", "Bearer ", "%!"} {
			if strings.Contains(e.Message, secret) {
				t.Fatalf("secret/format leak %q in %s", secret, e.Message)
			}
		}
	}
	if e1.Seq <= e0.Seq {
		t.Fatalf("seq order wrong: %d then %d", e0.Seq, e1.Seq)
	}
}

func TestAttemptDebugSSEMultilineSingleEntryAndPassthrough(t *testing.T) {
	ring := svclog.NewRing(100)
	a := dbgNewAttempt(ring)
	sseBody := "data: {\"id\":\"c\",\"choices\":[{\"delta\":{\"content\":\"hi upstream-secret\"}}]}\n\n" +
		"data: {\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n"
	a.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream; charset=utf-8"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}, nil
	})}
	w := httptest.NewRecorder()
	res := a.Execute(context.Background(), w, inbound(`{"model":"chat-main","stream":true}`),
		testUpstream("http://upstream.test"), []byte(`{"model":"chat-main","stream":true}`), true)
	if res.Err != nil || !res.Complete || !res.Metrics.FirstByte {
		t.Fatalf("SSE result = %+v", res)
	}
	// 客户端没要求 include_usage：上游自愿补的 usage-only 帧同样对客户端隐藏，
	// 调试日志仍记录上游原始字节（含该帧）。
	clientVisible := "data: {\"id\":\"c\",\"choices\":[{\"delta\":{\"content\":\"hi upstream-secret\"}}]}\n\n" +
		"data: [DONE]\n\n"
	if w.Body.String() != clientVisible {
		t.Fatalf("SSE client passthrough changed: %q", w.Body.String())
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 2 {
		t.Fatalf("SSE must produce exactly 1 request + 1 response entry, got %d", len(entries))
	}
	e1 := entries[1]
	if e1.Level != "info" || e1.Source != "proxy" || !strings.HasPrefix(e1.Message, "← 200 text/event-stream ") {
		t.Fatalf("SSE e1 meta wrong: %+v", e1)
	}
	if !strings.Contains(e1.Message, "body=data: {\"id\":\"c\"") || !strings.Contains(e1.Message, "\n\ndata:") {
		t.Fatalf("SSE multiline body not preserved: %q", e1.Message)
	}
	if strings.Contains(e1.Message, "upstream-secret") || !strings.Contains(e1.Message, "hi ***") {
		t.Fatalf("SSE secret redaction failed: %q", e1.Message)
	}
}

func TestAttemptDebugRetryStatusSkipsBodyWithPlaceholder(t *testing.T) {
	ring := svclog.NewRing(100)
	a := dbgNewAttempt(ring)
	body429 := `{"error":"quota for upstream-secret exceeded"}`
	a.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body429)),
		}, nil
	})}
	w := httptest.NewRecorder()
	res := a.Execute(context.Background(), w, inbound(`{"model":"chat-main"}`),
		testUpstream("http://upstream.test"), []byte(`{"model":"chat-main"}`), false)
	if res.Status != 429 || res.Committed || res.Metrics.ResponseBytes != 0 || res.Metrics.FirstByte || res.Metrics.TTFT != 0 {
		t.Fatalf("RetryStatus invariants broken: %+v", res)
	}
	if w.Body.Len() != 0 {
		t.Fatalf("retry status leaked body to client: %q", w.Body.String())
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 2 {
		t.Fatalf("ring len = %d, want 2", len(entries))
	}
	e1 := entries[1]
	wantSuffix := "ttfb_ms=- request_id=req-123 body=(not captured)"
	if e1.Level != "warn" || e1.Source != "proxy" || !strings.HasPrefix(e1.Message, "← 429 application/json ") || !strings.HasSuffix(e1.Message, wantSuffix) {
		t.Fatalf("429 exit line mismatch:\n%s\nwant suffix: %s", e1.Message, wantSuffix)
	}
	for _, wrong := range []string{"(empty)", "(0 bytes)", "quota for", "upstream-secret"} {
		if strings.Contains(e1.Message, wrong) {
			t.Fatalf("429 exit line must not report %q: %s", wrong, e1.Message)
		}
	}
}

func TestAttemptDebugStageErrorsAndTransportAndCancel(t *testing.T) {
	t.Run("local stages single error line no request arrow", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*Attempt, *domain.Upstream, *[]byte)
			ctxNil bool
			stage  string
		}{
			{"rewrite_model", func(_ *Attempt, _ *domain.Upstream, raw *[]byte) { *raw = []byte("not-json") }, false, "rewrite_model"},
			{"apply_body", func(_ *Attempt, u *domain.Upstream, _ *[]byte) { u.Strip = []string{"a..b"} }, false, "apply_body"},
			{"endpoint", func(_ *Attempt, u *domain.Upstream, _ *[]byte) {
				u.BaseURL = "http://user:pass@127.0.0.1:1/v1?token=querysecret"
			}, false, "endpoint"},
			{"new_request", func(_ *Attempt, _ *domain.Upstream, _ *[]byte) {}, true, "new_request"},
			{"apply_auth", func(a *Attempt, _ *domain.Upstream, _ *[]byte) { a.Adapter = dbgAuthFailAdapter{a.Adapter} }, false, "apply_auth"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ring := svclog.NewRing(100)
				a := dbgNewAttempt(ring)
				up := testUpstream("http://upstream.test")
				raw := []byte(`{"model":"chat-main"}`)
				tc.mutate(&a, &up, &raw)
				ctx := context.Background()
				if tc.ctxNil {
					ctx = nil
				}
				res := a.Execute(ctx, httptest.NewRecorder(), inbound(`{"model":"chat-main"}`), up, raw, false)
				if res.Status != 0 || res.Err == nil {
					t.Fatalf("expected local failure, got %+v", res)
				}
				entries, _, _ := ring.Since(0, 100)
				if len(entries) != 1 {
					t.Fatalf("expected 1 ring entry (no → line), got %d", len(entries))
				}
				e := entries[0]
				if e.Level != "warn" || e.Source != "proxy" ||
					!strings.HasPrefix(e.Message, "← error model=chat-main upstream=upstream native=native attempt=1 duration_ms=") ||
					!strings.HasSuffix(e.Message, "request_id=req-123 error="+tc.stage) {
					t.Fatalf("error line = %q (level=%s)", e.Message, e.Level)
				}
				for _, forbidden := range []string{"querysecret", "user:pass", "auth signer failure", "secret-token", "\n"} {
					if strings.Contains(e.Message, forbidden) {
						t.Fatalf("sensitive detail %q leaked in %s", forbidden, e.Message)
					}
				}
			})
		}
	})

	t.Run("transport failure after request arrow", func(t *testing.T) {
		ring := svclog.NewRing(100)
		a := dbgNewAttempt(ring)
		a.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial tcp https://user:pw@host/v1?api_key=supersecret: connectex refused")
		})}
		res := a.Execute(context.Background(), httptest.NewRecorder(), inbound(`{"model":"chat-main"}`),
			testUpstream("http://upstream.test"), []byte(`{"model":"chat-main"}`), false)
		if !res.Transport || res.Status != 0 {
			t.Fatalf("transport result = %+v", res)
		}
		entries, _, _ := ring.Since(0, 100)
		if len(entries) != 2 || !strings.HasPrefix(entries[0].Message, "→ POST ") {
			t.Fatalf("expected → then ← error, got %d", len(entries))
		}
		e1 := entries[1]
		if e1.Level != "warn" || !strings.HasSuffix(e1.Message, "error=transport_failure") {
			t.Fatalf("transport exit line = %q level=%s", e1.Message, e1.Level)
		}
		if strings.Contains(e1.Message, "supersecret") || strings.Contains(e1.Message, "dial tcp") {
			t.Fatalf("transport underlying error leaked: %q", e1.Message)
		}
	})

	t.Run("client canceled is info with fixed code", func(t *testing.T) {
		ring := svclog.NewRing(100)
		a := dbgNewAttempt(ring)
		a.Client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if err := r.Context().Err(); err != nil {
				return nil, err
			}
			return nil, context.Canceled
		})}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		res := a.Execute(ctx, httptest.NewRecorder(), inbound(`{"model":"chat-main"}`),
			testUpstream("http://upstream.test"), []byte(`{"model":"chat-main"}`), false)
		if res.FailureKind != FailureClientCanceled {
			t.Fatalf("failure kind = %q, want client_canceled (%+v)", res.FailureKind, res)
		}
		entries, _, _ := ring.Since(0, 100)
		if len(entries) != 2 {
			t.Fatalf("ring len = %d", len(entries))
		}
		e1 := entries[1]
		if e1.Level != "info" || e1.Source != "proxy" || !strings.HasSuffix(e1.Message, "error=client_canceled") {
			t.Fatalf("cancel exit line = %q level=%s", e1.Message, e1.Level)
		}
	})
}

func TestAttemptDebugLargeBodyCappedAndNilSinkSilent(t *testing.T) {
	ring := svclog.NewRing(100)
	a := dbgNewAttempt(ring)
	big := strings.Repeat("y", 70000)
	a.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(strings.NewReader(big)),
		}, nil
	})}
	w := httptest.NewRecorder()
	res := a.Execute(context.Background(), w, inbound(`{"model":"chat-main"}`),
		testUpstream("http://upstream.test"), []byte(`{"model":"chat-main"}`), false)
	if res.Err != nil || w.Body.String() != big {
		t.Fatalf("large body passthrough broken: err=%v len=%d", res.Err, w.Body.Len())
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 2 {
		t.Fatalf("ring len = %d", len(entries))
	}
	msg := entries[1].Message
	if !strings.Contains(msg, "…(65536 chars total) …(70000 bytes total)") || len(msg) > 10000 {
		t.Fatalf("large body cap marker wrong: len(msg)=%d tail=%q", len(msg), msg[len(msg)-120:])
	}

	nilSink := dbgNewAttempt(nil)
	nilSink.Client = a.Client
	w2 := httptest.NewRecorder()
	res2 := nilSink.Execute(context.Background(), w2, inbound(`{"model":"chat-main"}`),
		testUpstream("http://upstream.test"), []byte(`{"model":"chat-main"}`), false)
	if res2.Err != nil || w2.Body.String() != big {
		t.Fatalf("nil DebugSink changed execution: %+v", res2)
	}
}

type slowDripBody struct {
	mu        sync.Mutex
	readCalls int
	closeCall int
	closed    bool
	closedCh  chan struct{}
}

func newSlowDripBody() *slowDripBody {
	return &slowDripBody{closedCh: make(chan struct{})}
}

func (b *slowDripBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	b.readCalls++
	b.mu.Unlock()
	// 若旧逻辑同步 drain，每次 Read 都会人为睡 500ms，导致 Execute 阻塞秒级。
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
		p[0] = 'x'
		return 1, nil
	case <-b.closedCh:
		return 0, io.ErrClosedPipe
	}
}

func (b *slowDripBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closeCall++
	if !b.closed {
		b.closed = true
		close(b.closedCh)
	}
	return nil
}

func (b *slowDripBody) stats() (int, bool, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.readCalls, b.closed, b.closeCall
}

func TestRetryStatusSlowDripBodyZeroDrainAndCleanDuration(t *testing.T) {
	ring := svclog.NewRing(100)
	a := dbgNewAttempt(ring)
	drip := newSlowDripBody()
	a.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       drip,
		}, nil
	})}
	start := time.Now()
	res := a.Execute(context.Background(), httptest.NewRecorder(), inbound(`{"model":"chat-main"}`),
		testUpstream("http://upstream.test"), []byte(`{"model":"chat-main"}`), false)
	elapsed := time.Since(start)

	if res.Status != 503 || res.Committed || res.Err == nil {
		t.Fatalf("retry status result = %+v", res)
	}
	if elapsed >= 200*time.Millisecond {
		t.Fatalf("RetryStatus blocked for %v, want <200ms (no drain wait)", elapsed)
	}
	if res.Duration < 0 || res.Duration >= 200*time.Millisecond {
		t.Fatalf("result.Duration = %v, want non-negative and <200ms", res.Duration)
	}
	reads, closed, closeCall := drip.stats()
	if reads != 0 {
		t.Fatalf("RetryStatus performed %d body Read calls, want 0 (no drain)", reads)
	}
	if !closed || closeCall != 1 {
		t.Fatalf("RetryStatus must close body immediately exactly once: closed=%v closeCalls=%d", closed, closeCall)
	}

	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 2 {
		t.Fatalf("ring len = %d, want 2", len(entries))
	}
	exitMsg := entries[1].Message
	if !strings.Contains(exitMsg, "body=(not captured)") || strings.Contains(exitMsg, "body=(empty)") {
		t.Fatalf("expected fixed placeholder body=(not captured), got: %s", exitMsg)
	}
	m := regexp.MustCompile(`duration_ms=(\d+)`).FindStringSubmatch(exitMsg)
	if len(m) != 2 {
		t.Fatalf("duration_ms missing in exit line: %s", exitMsg)
	}
	durMS, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("parse duration_ms: %v", err)
	}
	if durMS != int(res.Duration.Milliseconds()) {
		t.Fatalf("exit duration_ms=%d differs from result.Duration ms=%d", durMS, res.Duration.Milliseconds())
	}
	if durMS >= 200 {
		t.Fatalf("duration_ms=%d contains artificial wait delay", durMS)
	}
}

func TestDebugSanitizationDottedKeysBearerBasicFamiliesAndHeaderSecrets(t *testing.T) {
	// 1) 点分敏感键在 JSON 请求/响应视图与 debugRedactAndClamp 中都掩码，prompt_cache_key 不误伤。
	dottedJSON := `{"auth.token":"dot-at-111","http.api_key":"dot-hk-222","config.api_key":"dot-ck-333","proxy.authorization":"dot-pa-444","prompt_cache_key":"pc-keep-123"}`
	for _, out := range []string{requestDebugBody([]byte(dottedJSON)), responseDebugBody([]byte(dottedJSON), int64(len(dottedJSON)))} {
		for _, sec := range []string{"dot-at-111", "dot-hk-222", "dot-ck-333", "dot-pa-444"} {
			if strings.Contains(out, sec) {
				t.Fatalf("dotted key secret %s leaked in %s", sec, out)
			}
		}
		for _, want := range []string{`"auth.token":"***"`, `"http.api_key":"***"`, `"config.api_key":"***"`, `"proxy.authorization":"***"`, `"prompt_cache_key":"pc-keep-123"`} {
			if !strings.Contains(out, want) {
				t.Fatalf("expected %s in %s", want, out)
			}
		}
	}

	// 2) 非 JSON / SSE 文本中 20 键族（含 -/_/. 分隔）+ Bearer/Basic + Headers 自定义敏感值全部掩码。
	up := testUpstream("http://upstream.test")
	up.APIKey = "up-api-key-abcdef123"
	up.Headers = map[string]string{
		"X-Auth-Token": "hdr-auth-tok-xyz987",
		"Cookie":       "hdr-cookie-val-456",
		"X-Api-Key":    "ab", // 真敏感键名，确保 "ab" 确实进入 extraSecrets，使阈值测试非恒真
	}
	extra := upstreamExtraSecrets(up)
	foundShort := false
	for _, s := range extra {
		if s == "ab" {
			foundShort = true
		}
	}
	if !foundShort {
		t.Fatalf("expected short sensitive header value ab in extraSecrets, got %v", extra)
	}
	textBody := strings.Join([]string{
		"gateway_key=gw-sec-9012",
		"admin_key: admin-sec-3456",
		"private.key=pk-sec-7890",
		"cookie: cookie-sec-5678",
		"proxy.authorization=pa-sec-1122",
		"Authorization: Bearer sk-live-abcdef123",
		"Authorization: Basic dXNlcjpwYXNzd29yZA==",
		"custom header value hdr-auth-tok-xyz987 and hdr-cookie-val-456 and up-api-key-abcdef123",
		"short header ab must stay literal",
	}, "\n")
	sseOut := responseDebugBody([]byte(textBody), int64(len(textBody)), extra...)
	reqPlainOut := requestDebugBody([]byte(textBody), extra...)
	for _, out := range []string{sseOut, reqPlainOut} {
		for _, sec := range []string{
			"gw-sec-9012", "admin-sec-3456", "pk-sec-7890", "cookie-sec-5678", "pa-sec-1122",
			"sk-live-abcdef123", "dXNlcjpwYXNzd29yZA==", "hdr-auth-tok-xyz987", "hdr-cookie-val-456", "up-api-key-abcdef123",
		} {
			if strings.Contains(out, sec) {
				t.Fatalf("secret %q leaked in sanitized text:\n%s", sec, out)
			}
		}
		if !strings.Contains(out, "short header ab must stay literal") {
			t.Fatalf("2-char short header value caused false replacement: %s", out)
		}
	}
	// 额外覆盖经 Execute 完整链路时 upstream.Headers 自定义敏感头值进入响应替换。
	ring := svclog.NewRing(10)
	a := dbgNewAttempt(ring)
	echoBody := "echo hdr-auth-tok-xyz987 and hdr-cookie-val-456"
	a.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(strings.NewReader(echoBody)),
		}, nil
	})}
	res := a.Execute(context.Background(), httptest.NewRecorder(), inbound(`{"model":"chat-main"}`),
		up, []byte(`{"model":"chat-main"}`), false)
	if res.Err != nil {
		t.Fatalf("execute failed: %v", res.Err)
	}
	entries, _, _ := ring.Since(0, 10)
	for _, e := range entries {
		if strings.Contains(e.Message, "hdr-auth-tok-xyz987") || strings.Contains(e.Message, "hdr-cookie-val-456") || strings.Contains(e.Message, "up-api-key-abcdef123") {
			t.Fatalf("Execute debug line leaked header/api secret: %s", e.Message)
		}
	}
}

type nonIdempotentCountBody struct {
	reads  int
	closes int
}

func (b *nonIdempotentCountBody) Read(p []byte) (int, error) {
	b.reads++
	return copy(p, "x"), nil
}

func (b *nonIdempotentCountBody) Close() error {
	b.closes++
	return nil
}

func TestRetryStatusClosesBodyExactlyOnceWithoutRead(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusInternalServerError} {
		ring := svclog.NewRing(10)
		a := dbgNewAttempt(ring)
		body := &nonIdempotentCountBody{}
		a.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       body,
			}, nil
		})}
		res := a.Execute(context.Background(), httptest.NewRecorder(), inbound(`{"model":"chat-main"}`),
			testUpstream("http://upstream.test"), []byte(`{"model":"chat-main"}`), false)
		if res.Status != status || body.reads != 0 || body.closes != 1 {
			t.Fatalf("status=%d reads=%d closes=%d, want reads=0 closes=1", status, body.reads, body.closes)
		}
	}
}

func TestReplaceKnownSecretsShortThresholdAndLiteralSkip(t *testing.T) {
	// 直接单测阈值分支：["ab", "ab"] 为 2 rune 短密钥，正文里的独立 ab 必须原样保留。
	if got := replaceKnownSecrets("short ab stay ab", []string{"ab", "ab"}); got != "short ab stay ab" {
		t.Fatalf("2-rune secret ab must not be replaced: %q", got)
	}
	// ≥3 rune 真实密钥正常替换为 ***。
	if got := replaceKnownSecrets("value=abc123 keep", []string{"abc123"}); got != "value=*** keep" {
		t.Fatalf("3+ rune secret abc123 must be replaced: %q", got)
	}
	// 常见布尔/空字面量（含大小写变体）跳过，真实密钥仍替换。
	body := `{"ok":true,"ok2":"TRUE","other":false,"nilv":null,"none":"none","n":"nil","y":"yes","n2":"no","tok":"sk-real-secret-123"}`
	got := replaceKnownSecrets(body, []string{"true", "TRUE", "false", "null", "none", "nil", "yes", "no", "sk-real-secret-123"})
	for _, want := range []string{`"ok":true`, `"ok2":"TRUE"`, `"other":false`, `"nilv":null`, `"none":"none"`, `"n":"nil"`, `"y":"yes"`, `"n2":"no"`, `"tok":"***"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %s preserved in %s", want, got)
		}
	}
	if strings.Contains(got, "sk-real-secret-123") {
		t.Fatalf("real secret leaked: %s", got)
	}
	// 同时验证 JSON body 经 responseDebugBody 走 extraSecrets 后布尔值不被损毁。
	rawJSON := []byte(`{"ok":true,"tok":"sk-real-secret-123"}`)
	out := responseDebugBody(rawJSON, int64(len(rawJSON)), "true", "sk-real-secret-123")
	if !strings.Contains(out, `"ok":true`) || strings.Contains(out, "sk-real-secret-123") || !strings.Contains(out, `"tok":"***"`) {
		t.Fatalf("responseDebugBody literal skip failed: %s", out)
	}
}

func TestSanitizePlainSecretTextAuthorizationSchemeSingleMask(t *testing.T) {
	plain := "Authorization: Bearer sk-live-xyz123"
	if got := sanitizePlainSecretText(plain); got != "Authorization: ***" {
		t.Fatalf("sanitizePlainSecretText = %q, want Authorization: ***", got)
	}
	for _, out := range []string{
		responseDebugBody([]byte(plain), int64(len(plain))),
		requestDebugBody([]byte(plain)),
	} {
		if out != "Authorization: ***" || strings.Contains(out, "sk-live-xyz123") || strings.Contains(out, "*** ***") {
			t.Fatalf("Authorization header formatting mismatch: %q", out)
		}
	}
	basic := "Authorization: Basic dXNlcjpwYXNzd29yZA=="
	if got := sanitizePlainSecretText(basic); got != "Authorization: ***" {
		t.Fatalf("Basic Authorization = %q, want Authorization: ***", got)
	}
	// 裸 Bearer token（无敏感键名前缀）仍保留 Bearer scheme 前缀且不泄 token 原文。
	bare := sanitizePlainSecretText("token follows Bearer sk-live-xyz123 end")
	if strings.Contains(bare, "sk-live-xyz123") || !strings.Contains(bare, "Bearer ***") {
		t.Fatalf("bare Bearer scheme should stay masked with prefix: %q", bare)
	}
}
