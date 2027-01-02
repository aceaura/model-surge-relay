package proxy

import (
	"strings"
	"testing"
)

func TestStreamRequestUpstreamReturnsJSONBodyIsCompleteAndCountsUsage(t *testing.T) {
	rp := DefaultRetryPolicy()
	body := `{"id":"chat","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":2}}}`
	res, w := runPayloadCase(t, rp, 200, "application/json", body, nil, true)
	if !res.Committed || !res.Complete || res.FailureKind != "" {
		t.Fatalf("non-SSE JSON 2xx response must complete cleanly without SSE terminator requirement: %+v", res)
	}
	if res.Usage.InputTokens != 11 || res.Usage.OutputTokens != 5 {
		t.Fatalf("usage must be parsed from JSON body for JSON response to stream request: %+v", res)
	}
	if w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("content-type must stay application/json, got %q", w.Header().Get("Content-Type"))
	}
	if !strings.Contains(w.Body.String(), `"id":"chat"`) {
		t.Fatalf("full JSON body must reach client verbatim, got %q", w.Body.String())
	}
}
