package chat

import (
	"errors"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestParseAssistantResponseRejectsEmptyText(t *testing.T) {
	cases := []struct {
		proto domain.Protocol
		raw   string
	}{
		{domain.Anthropic, `{"content":[{"type":"thinking","thinking":"pondering only"}]}`},
		{domain.Anthropic, `{"content":[{"type":"text","text":"   "}]}`},
		{domain.OpenAIChat, `{"choices":[{"message":{"role":"assistant","content":""}}]}`},
		{domain.OpenAIChat, `{"choices":[{"message":{"content":[{"type":"text","text":""}]}}]}`},
		{domain.OpenAIResponses, `{"object":"response","output":[{"type":"reasoning","summary":[]}]}`},
	}
	for _, tc := range cases {
		if text, _, err := parseAssistantResponse(tc.proto, []byte(tc.raw)); !errors.Is(err, errUnparseableResponse) {
			t.Fatalf("%s payload %s returned text=%q err=%v, want errUnparseableResponse", tc.proto, tc.raw, text, err)
		}
	}
}
