package protocol

import (
	"reflect"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestNonStreamUsage(t *testing.T) {
	tests := []struct {
		protocol domain.Protocol
		body     string
		want     domain.Usage
	}{
		{domain.OpenAIChat, `{"usage":{"prompt_tokens":11,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":3}},"extra":true}`, domain.Usage{InputTokens: 11, OutputTokens: 7, CacheReadTokens: 3}},
		{domain.OpenAIResponses, `{"usage":{"input_tokens":12,"output_tokens":8,"input_tokens_details":{"cached_tokens":4}}}`, domain.Usage{InputTokens: 12, OutputTokens: 8, CacheReadTokens: 4}},
		{domain.Anthropic, `{"usage":{"input_tokens":13,"output_tokens":9,"cache_read_input_tokens":5}}`, domain.Usage{InputTokens: 13, OutputTokens: 9, CacheReadTokens: 5}},
		{domain.OpenAIChat, `{"usage":null}`, domain.Usage{}},
		{domain.OpenAIChat, `not-json`, domain.Usage{}},
	}
	for _, test := range tests {
		if got := For(test.protocol).UsageFromJSON([]byte(test.body)); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s usage = %+v, want %+v", test.protocol, got, test.want)
		}
	}
}

func TestStreamUsageAcrossChunks(t *testing.T) {
	tests := []struct {
		protocol domain.Protocol
		chunks   []string
		want     domain.Usage
	}{
		{domain.OpenAIChat, []string{"data: {\"choices\":[],\"usage\":null}\n\n", "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":6,\"prompt_tokens_details\":{\"cached_tokens\":2}}}\n\n", "data: [DONE]\n\n"}, domain.Usage{InputTokens: 10, OutputTokens: 6, CacheReadTokens: 2}},
		{domain.OpenAIResponses, []string{"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":", "{\"usage\":{\"input_tokens\":20,\"output_tokens\":7,\"input_tokens_details\":{\"cached_tokens\":3}}}}\n\n"}, domain.Usage{InputTokens: 20, OutputTokens: 7, CacheReadTokens: 3}},
		{domain.Anthropic, []string{"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":30,\"output_tokens\":1,\"cache_read_input_tokens\":4}}}\n\n", "event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":9}}\n\n"}, domain.Usage{InputTokens: 30, OutputTokens: 9, CacheReadTokens: 4}},
	}
	for _, test := range tests {
		t.Run(string(test.protocol), func(t *testing.T) {
			observer := For(test.protocol).NewStreamObserver()
			for _, chunk := range test.chunks {
				// Tiny splits exercise arbitrary network read boundaries.
				for i := 0; i < len(chunk); i += 3 {
					end := i + 3
					if end > len(chunk) {
						end = len(chunk)
					}
					observer.Observe([]byte(chunk[i:end]))
				}
			}
			observer.Finish()
			if got := observer.Usage(); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("usage = %+v, want %+v", got, test.want)
			}
		})
	}
}
