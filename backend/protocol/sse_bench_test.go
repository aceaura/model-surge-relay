package protocol

import (
	"fmt"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"testing"
)

func BenchmarkSSEObserverChatDelta(b *testing.B) {
	obs := For(domain.OpenAIChat).NewStreamObserver()
	frame := []byte(fmt.Sprintf("data: %s\n\n", `{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-test","choices":[{"index":0,"delta":{"content":"hello world token"}}]}`))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		obs.Observe(frame)
	}
}

func BenchmarkSSEObserverAnthropicDelta(b *testing.B) {
	obs := For(domain.Anthropic).NewStreamObserver()
	frame := []byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello world token\"}}\n\n")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		obs.Observe(frame)
	}
}
