package protocol

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestAdaptersParseRewriteAndEndpoint(t *testing.T) {
	for _, p := range domain.Protocols() {
		t.Run(string(p), func(t *testing.T) {
			a := For(p)
			raw := []byte(`{"model":"public","stream":true,"unknown":{"n":1234567890123456789},"messages":[]}`)
			model, stream, err := a.ParseRequest(raw)
			if err != nil || model != "public" || !stream {
				t.Fatalf("parse = %q %v %v", model, stream, err)
			}
			rewritten, err := a.RewriteModel(raw, "native-private")
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(rewritten, &fields); err != nil {
				t.Fatal(err)
			}
			if string(fields["model"]) != `"native-private"` || string(fields["unknown"]) != `{"n":1234567890123456789}` || string(fields["messages"]) != `[]` {
				t.Fatalf("request fields changed: %s", rewritten)
			}
			resource := strings.TrimPrefix(a.Path(), "/v1")
			if got, _ := a.Endpoint("https://example.test/prefix/"); got != "https://example.test/prefix/v1"+resource {
				t.Errorf("endpoint = %s", got)
			}
			if got, _ := a.Endpoint("https://example.test/v1/"); got != "https://example.test/v1"+resource {
				t.Errorf("v1 endpoint = %s", got)
			}
		})
	}
}

func TestParseRejectsInvalidModelAndStreamWithoutEchoingBody(t *testing.T) {
	for _, raw := range []string{`[]`, `{}`, `{"model":""}`, `{"model":"x","stream":null}`, `{"model":"x","stream":"yes"}`} {
		_, _, err := For(domain.OpenAIChat).ParseRequest([]byte(raw))
		if err == nil {
			t.Fatalf("accepted %s", raw)
		}
		if strings.Contains(err.Error(), "yes") {
			t.Fatalf("error echoes body: %v", err)
		}
	}
}

func TestAuthenticationIsProtocolNativeAndProtected(t *testing.T) {
	upstream := domain.Upstream{APIKey: "upstream-secret", Headers: map[string]string{"Authorization": "attacker", "X-Api-Key": "attacker"}}
	for _, p := range domain.Protocols() {
		h := http.Header{"Authorization": {"Bearer client-secret"}, "X-Api-Key": {"client-secret"}}
		if p == domain.Anthropic {
			h.Set("anthropic-version", "custom-version")
		}
		if err := For(p).ApplyAuth(h, upstream); err != nil {
			t.Fatal(err)
		}
		if p == domain.Anthropic {
			if h.Get("x-api-key") != "upstream-secret" || h.Get("Authorization") != "" || h.Get("anthropic-version") != "custom-version" {
				t.Fatalf("anthropic headers = %v", h)
			}
		} else if h.Get("Authorization") != "Bearer upstream-secret" || h.Get("x-api-key") != "" {
			t.Fatalf("OpenAI headers = %v", h)
		}
	}
	h := http.Header{}
	_ = For(domain.Anthropic).ApplyAuth(h, domain.Upstream{})
	if h.Get("x-api-key") != "" || h.Get("anthropic-version") == "" {
		t.Fatalf("unauthenticated Anthropic defaults missing: %v", h)
	}
}

func TestNativeErrorEnvelopes(t *testing.T) {
	for _, p := range domain.Protocols() {
		recorder := httptest.NewRecorder()
		For(p).WriteError(recorder, http.StatusNotFound, "not_found", "missing")
		var body map[string]any
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if p == domain.Anthropic {
			if body["type"] != "error" || body["error"].(map[string]any)["type"] != "not_found" {
				t.Fatalf("Anthropic envelope = %v", body)
			}
		} else if body["error"].(map[string]any)["code"] != "not_found" || body["error"].(map[string]any)["type"] != "not_found_error" {
			t.Fatalf("OpenAI envelope = %v", body)
		}
	}
}

func TestRetryAfterForms(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	h := http.Header{"Retry-After": {"12"}}
	if got := For(domain.OpenAIChat).RetryAfter(h, now); got == nil || !got.Equal(now.Add(12*time.Second)) {
		t.Fatalf("seconds retry after = %v", got)
	}
	h = http.Header{"Retry-After": {now.Add(time.Minute).Format(http.TimeFormat)}}
	if got := For(domain.OpenAIChat).RetryAfter(h, now); got == nil || !got.Equal(now.Add(time.Minute)) {
		t.Fatalf("date retry after = %v", got)
	}
	h = http.Header{"Anthropic-Ratelimit-Unified-Reset": {now.Add(2 * time.Minute).Format(time.RFC3339)}}
	if got := For(domain.Anthropic).RetryAfter(h, now); got == nil || !got.Equal(now.Add(2*time.Minute)) {
		t.Fatalf("native reset = %v", got)
	}
}
