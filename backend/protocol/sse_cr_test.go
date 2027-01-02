package protocol

import (
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestSSEObserverSupportsBareCRLineEndings(t *testing.T) {
	obs := For(domain.Anthropic).NewStreamObserver()
	chunks := []string{
		"event: message_start\r",
		"data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":7,",
		"\"output_tokens\":1}}}\r",
		"\r",
		"event: message_stop\rdata: {\"type\":\"message_stop\"}\r\r",
	}
	for _, c := range chunks {
		obs.Observe([]byte(c))
	}
	obs.Finish()
	if u := obs.Usage(); u.InputTokens != 7 {
		t.Fatalf("bare CR separated message_start must be parsed for usage, got %+v", u)
	}
	if !obs.Completed() {
		t.Fatalf("bare CR separated message_stop must mark stream completed")
	}
}

func TestSSEObserverDoesNotPrematurelyDispatchOnCRLFChunkBoundary(t *testing.T) {
	var dispatched []string
	obs := newSSEObserver(func(data []byte, u domain.Usage) domain.Usage {
		dispatched = append(dispatched, string(data))
		return u
	})
	// Trailing \r at end of chunk 1 might be followed by \n in chunk 2: must hold.
	obs.Observe([]byte("data: {\r"))
	if len(dispatched) != 0 {
		t.Fatalf("no event may be dispatched from a trailing \\r before seeing next byte, got %v", dispatched)
	}
	obs.Observe([]byte("\ndata: \"type\":\"message_stop\"}\r\n\r\n"))
	obs.Finish()
	if len(dispatched) != 1 || dispatched[0] != "{\n\"type\":\"message_stop\"}" {
		t.Fatalf("multi-line data split across CRLF chunk boundary must dispatch once with newline join, got %q", dispatched)
	}
}
