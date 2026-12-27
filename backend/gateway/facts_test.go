package gateway

import (
	"net/http"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestBuildRequestFactsChatTextOutputAndSession(t *testing.T) {
	raw := []byte(`{"model":"public","messages":[{"role":"user","content":"hello"},{"role":"user","content":[{"type":"text","text":"world"}]}],"max_tokens":128,"max_completion_tokens":256}`)
	headers := http.Header{"X-Session-ID": {" session-1 "}}
	facts := BuildRequestFacts(raw, domain.OpenAIChat, true, headers, nil)
	if facts.Protocol != string(domain.OpenAIChat) || !facts.Stream || facts.OutputTokens != 256 {
		t.Fatalf("chat facts = %+v", facts)
	}
	if facts.Text != "hello\nworld" || facts.SessionKey != "session-1" {
		t.Fatalf("chat text/session = %q %q", facts.Text, facts.SessionKey)
	}
	if facts.RawBytes != int64(len(raw)) || facts.Headers["x-session-id"] != " session-1 " {
		t.Fatalf("chat raw/header facts = %+v", facts)
	}
}

func TestBuildRequestFactsResponsesAndAnthropic(t *testing.T) {
	responses := BuildRequestFacts([]byte(`{"model":"public","input":"respond","max_output_tokens":1024,"metadata":{"session_id":"response-session"}}`), domain.OpenAIResponses, false, nil, nil)
	if responses.OutputTokens != 1024 || responses.Text != "respond" || responses.SessionKey != "response-session" {
		t.Fatalf("responses facts = %+v", responses)
	}

	anthropic := BuildRequestFacts([]byte(`{"model":"public","system":"system text","messages":[{"content":[{"type":"text","text":"message text"}]}],"max_tokens":512}`), domain.Anthropic, false, nil, nil)
	if anthropic.OutputTokens != 512 || anthropic.Text != "message text\nsystem text" || anthropic.SessionKey != "" {
		t.Fatalf("anthropic facts = %+v", anthropic)
	}
}

func TestBuildRequestFactsAffinityOverridesAndJSONPointer(t *testing.T) {
	raw := []byte(`{"model":"public","metadata":{"sessions":[{"id":"body-session"}]},"session_id":"default-session"}`)
	headers := http.Header{"X-Custom-Session": {"custom-header"}, "Authorization": {"Bearer secret"}}
	affinity := &selection.AffinityConfig{Headers: []string{"X-Custom-Session"}, BodyPaths: []string{"/metadata/sessions/0/id"}}
	facts := BuildRequestFacts(raw, domain.OpenAIChat, false, headers, affinity)
	if facts.SessionKey != "custom-header" {
		t.Fatalf("custom header did not take precedence: %q", facts.SessionKey)
	}
	facts.SessionKey = affinitySessionKey(facts, &selection.AffinityConfig{BodyPaths: []string{"/metadata/sessions/0/id"}})
	if facts.SessionKey != "body-session" {
		t.Fatalf("JSON Pointer session = %q", facts.SessionKey)
	}
	if BuildRequestFacts([]byte(`{"model":"public"}`), domain.OpenAIChat, false, http.Header{"Authorization": {"Bearer secret"}}, nil).SessionKey != "" {
		t.Fatal("Authorization must never become a session key")
	}
}

func TestBuildRequestFactsRejectsInvalidJSONAndOversizedSession(t *testing.T) {
	facts := BuildRequestFacts([]byte(`not-json`), domain.OpenAIChat, false, nil, nil)
	if facts.Body != nil || facts.OutputTokens != 0 || facts.Text != "" || facts.SessionKey != "" {
		t.Fatalf("invalid JSON facts = %+v", facts)
	}
	oversized := string(make([]byte, maxSessionKeyLen+1))
	if cleanSessionValue(oversized) != "" {
		t.Fatal("oversized session key accepted")
	}
}
