package proxy

import (
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestResponsesIncompleteEventIsValidCompletionNotInterrupted(t *testing.T) {
	body := "event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\",\"usage\":{\"input_tokens\":10,\"output_tokens\":32}}}\n\n"
	res := runStreamProto(t, domain.OpenAIResponses, body)
	if !res.Complete || res.FailureKind != "" {
		t.Fatalf("response.incomplete is a terminal event (max_output_tokens), must mark stream complete: %+v", res)
	}
	if res.Usage.InputTokens != 10 || res.Usage.OutputTokens != 32 {
		t.Fatalf("usage from response.incomplete must be recorded, got %+v", res)
	}
}
