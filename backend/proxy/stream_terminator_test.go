package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
)

func runStreamProto(t *testing.T, proto domain.Protocol, sseBody string) Result {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sseBody)
	}))
	defer srv.Close()
	a := Attempt{Client: srv.Client(), Adapter: protocol.For(proto), RetryPolicy: DefaultRetryPolicy()}
	up := domain.Upstream{ID: "u1", BaseURL: srv.URL, Protocol: proto, NativeModel: "native-x", APIKey: "sk-test", Enabled: true}
	w := httptest.NewRecorder()
	return a.Execute(context.Background(), w, httptest.NewRequest("POST", "/", nil), up, []byte(`{"model":"pub","stream":true}`), true)
}

func TestTerminatorTextInsideModelContentIsNotCompletion(t *testing.T) {
	// OpenAI Chat: model writes about "[DONE]" in delta content, upstream closes TCP without real terminator.
	body := "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Use [DONE] to stop\"}}]}\n\n"
	if res := runStreamProto(t, domain.OpenAIChat, body); res.Complete || res.FailureKind != FailureResponseInterrupted {
		t.Fatalf("literal [DONE] inside content text must NOT mark stream complete: %+v", res)
	}
	// Anthropic: text contains 'event: message_stop' wording, no real message_stop event.
	anth := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"send event: message_stop now\"}}\n\n"
	if res := runStreamProto(t, domain.Anthropic, anth); res.Complete || res.FailureKind != FailureResponseInterrupted {
		t.Fatalf("substring 'event: message_stop' inside text delta must NOT mark stream complete: %+v", res)
	}
	// Responses: text delta mentioning 'event: response.completed'.
	resp := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"example: event: response.completed\"}\n\n"
	if res := runStreamProto(t, domain.OpenAIResponses, resp); res.Complete || res.FailureKind != FailureResponseInterrupted {
		t.Fatalf("text mentioning 'event: response.completed' must NOT mark stream complete: %+v", res)
	}
}

func TestStructuredTerminatorAcceptsJSONWhitespaceAndDataOnlyFrames(t *testing.T) {
	// Whitespace around JSON colon is valid RFC 8259 and must still terminate Responses.
	resp := "data: {\"type\" : \"response.completed\", \"response\": {\"usage\": {\"input_tokens\": 3, \"output_tokens\": 1}}}\n\n"
	res := runStreamProto(t, domain.OpenAIResponses, resp)
	if !res.Complete || res.Usage.OutputTokens != 1 {
		t.Fatalf("valid response.completed with non-canonical JSON whitespace must mark stream complete: %+v", res)
	}
	// Anthropic event: header without space after colon + real message_stop JSON.
	anth := "event:message_stop\ndata: {\"type\": \"message_stop\"}\n\n"
	if res := runStreamProto(t, domain.Anthropic, anth); !res.Complete {
		t.Fatalf("event:message_stop without space must mark Anthropic stream complete: %+v", res)
	}
	// Real Chat [DONE] still completes.
	if res := runStreamProto(t, domain.OpenAIChat, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"); !res.Complete {
		t.Fatalf("real [DONE] frame must mark Chat stream complete: %+v", res)
	}
}
