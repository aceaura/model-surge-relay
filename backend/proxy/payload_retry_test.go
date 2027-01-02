package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
)

func runPayloadCase(t *testing.T, rp RetryPolicy, status int, contentType, body string, hdr map[string]string, stream bool) (Result, *httptest.ResponseRecorder) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k, vals := range hdr {
			w.Header().Set(k, vals)
		}
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	a := Attempt{
		Client: srv.Client(), Adapter: protocol.For(domain.OpenAIChat), RetryPolicy: rp,
	}
	up := domain.Upstream{ID: "u1", BaseURL: srv.URL, Protocol: domain.OpenAIChat, NativeModel: "native-x", APIKey: "sk-test", Enabled: true}
	w := httptest.NewRecorder()
	res := a.Execute(context.Background(), w, httptest.NewRequest("POST", "/v1/chat/completions", nil), up, []byte(`{"model":"pub"}`), stream)
	return res, w
}

func TestXShouldRetryHeaderOverridesRetryPolicy(t *testing.T) {
	rp := DefaultRetryPolicy()
	// 400 is normally not retried, but x-should-retry: true forces withholding.
	res, w := runPayloadCase(t, rp, 400, "application/json", `{"error":{"message":"try me"}}`, map[string]string{"x-should-retry": "true"}, false)
	if res.Committed || res.ForceRetry == nil || !*res.ForceRetry {
		t.Fatalf("x-should-retry: true must withhold 400 for retry: %+v", res)
	}
	// 429 is normally retried, but x-should-retry: false passes it through to the client.
	res, w = runPayloadCase(t, rp, 429, "application/json", `{"error":{"message":"no"}}`, map[string]string{"x-should-retry": "false"}, false)
	if !res.Committed || w.Body.String() != `{"error":{"message":"no"}}` {
		t.Fatalf("x-should-retry: false must pass 429 through: %+v body=%q", res, w.Body.String())
	}
}

func TestRetryStatusRangesAndNewCodes(t *testing.T) {
	rp := DefaultRetryPolicy()
	rp.Statuses[http.StatusPaymentRequired] = true
	rp.Statuses[http.StatusConflict] = true
	rp.Statuses[http.StatusNotFound] = true
	rp.StatusRanges = []domain.StatusCodeRange{{Start: 520, End: 520}}
	for _, code := range []int{402, 409, 404, 520} {
		res, _ := runPayloadCase(t, rp, code, "application/json", `{}`, nil, false)
		if res.Committed || res.Status != code {
			t.Fatalf("status %d must be withheld for retry: %+v", code, res)
		}
	}
}

func TestNonStreamBodyValidationBeforeCommit(t *testing.T) {
	rp := DefaultRetryPolicy()
	cases := []struct {
		name    string
		body    string
		ct      string
		badBody bool
		billing bool
	}{
		{"valid_chat_json", `{"id":"c1","choices":[{"index":0,"message":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`, "application/json", false, false},
		{"error_embedded_in_200_billing", `{"error":{"code":"insufficient_quota","message":"You exceeded your current quota"}}`, "application/json", true, true},
		{"malformed_json_truncated", `{"id":"c1","choices":[`, "application/json", true, false},
		{"empty_200_body", ``, "application/json", true, false},
		{"plain_text_non_json_passthrough", "plain upstream text ok", "text/plain", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, w := runPayloadCase(t, rp, 200, tc.ct, tc.body, nil, false)
			if res.BadBody != tc.badBody || res.Billing != tc.billing {
				t.Fatalf("BadBody/Billing = %v/%v, want %v/%v (%+v)", res.BadBody, res.Billing, tc.badBody, tc.billing, res)
			}
			if tc.badBody {
				if res.Committed {
					t.Fatalf("bad body must NOT be committed so gateway can switch upstream: %+v", res)
				}
			} else {
				if !res.Committed || !res.Complete || w.Body.String() != tc.body {
					t.Fatalf("valid body must commit and match: %+v body=%q", res, w.Body.String())
				}
			}
		})
	}
}

func TestStreamingFirstFrameErrorDeliveredButMarkedFailed(t *testing.T) {
	// Streaming headers must commit immediately so clients can start reading/cancel;
	// once committed, an in-band error event is passed through transparently but
	// never recorded as a success or allowed to advance pins.
	rp := DefaultRetryPolicy()
	errSSE := "data: {\"type\":\"error\",\"error\":{\"type\":\"rate_limit_error\",\"message\":\"Rate limit exceeded\"}}\n\ndata: [DONE]\n\n"
	res, w := runPayloadCase(t, rp, 200, "text/event-stream", errSSE, nil, true)
	if !res.Committed || res.Complete || res.FailureKind != FailureResponseInterrupted || res.StreamErrorStatus != 429 {
		t.Fatalf("committed SSE stream containing error event must be marked failed (not complete), semantic status 429: %+v", res)
	}
	if !strings.Contains(w.Body.String(), "Rate limit exceeded") {
		t.Fatalf("committed stream body must be passed through transparently, got %q", w.Body.String())
	}
}

func TestStreamingMidErrorIsNeverMarkedComplete(t *testing.T) {
	rp := DefaultRetryPolicy()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fl := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"id\":\"1\",\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
		fl.Flush()
		time.Sleep(60 * time.Millisecond)
		_, _ = io.WriteString(w, "data: {\"type\":\"error\",\"error\":{\"type\":\"server_error\",\"message\":\"upstream exploded\"}}\n\ndata: [DONE]\n\n")
		fl.Flush()
	}))
	defer srv.Close()
	a := Attempt{Client: srv.Client(), Adapter: protocol.For(domain.OpenAIChat), RetryPolicy: rp}
	up := domain.Upstream{ID: "u1", BaseURL: srv.URL, Protocol: domain.OpenAIChat, NativeModel: "native-x", APIKey: "sk-test", Enabled: true}
	w := httptest.NewRecorder()
	res := a.Execute(context.Background(), w, httptest.NewRequest("POST", "/v1/chat/completions", nil), up, []byte(`{"model":"pub"}`), true)
	if !res.Committed {
		t.Fatalf("after sending normal content upstream response is committed: %+v", res)
	}
	if res.Complete || res.FailureKind != FailureResponseInterrupted || res.StreamErrorStatus != 503 {
		t.Fatalf("in-band error must never be marked complete (avoid false success/pin): %+v", res)
	}
	if !strings.Contains(w.Body.String(), "hello") {
		t.Fatalf("already streamed content must still be delivered: %q", w.Body.String())
	}
}
