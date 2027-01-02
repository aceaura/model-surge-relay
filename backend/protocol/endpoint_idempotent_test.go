package protocol

import (
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestEndpointIsIdempotentForFullV1EndpointURLs(t *testing.T) {
	cases := []struct {
		proto domain.Protocol
		base  string
		want  string
	}{
		{domain.OpenAIChat, "https://example.test/v1/chat/completions", "https://example.test/v1/chat/completions"},
		{domain.OpenAIChat, "https://example.test/v1/chat/completions/", "https://example.test/v1/chat/completions"},
		{domain.Anthropic, "https://example.test/v1/messages", "https://example.test/v1/messages"},
		{domain.OpenAIResponses, "https://example.test/sub/v1/responses", "https://example.test/sub/v1/responses"},
	}
	for _, tc := range cases {
		got, err := For(tc.proto).Endpoint(tc.base)
		if err != nil || got != tc.want {
			t.Fatalf("Endpoint(%q) for %s = %q, %v; want %q", tc.base, tc.proto, got, err, tc.want)
		}
	}
	// Non-endpoint path prefixes keep existing behavior.
	if got, _ := For(domain.OpenAIChat).Endpoint("https://example.test/proxy/openai"); got != "https://example.test/proxy/openai/v1/chat/completions" {
		t.Fatalf("path prefix behavior changed: %s", got)
	}
}
