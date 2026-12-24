package protocol

import (
	"net/http"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestRetryAfterExplicitPriorityAndMillisecondHeaders(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	reset10m := now.Add(10 * time.Minute).Format(time.RFC3339)

	t.Run("milliseconds header beats retry-after and reset hints", func(t *testing.T) {
		h := http.Header{
			"Retry-After-Ms":            {"1500"},
			"X-Ms-Retry-After-Ms":       {"3000"},
			"Retry-After":               {"20"},
			"X-Ratelimit-Reset-Tokens":  {"120"},
			"Anthropic-Ratelimit-Reset": {reset10m},
		}
		got := retryAfter(h, now)
		if got == nil || !got.Equal(now.Add(1500*time.Millisecond)) {
			t.Fatalf("retry-after-ms = %v, want %v", got, now.Add(1500*time.Millisecond))
		}
	})

	t.Run("fractional and x-ms-retry-after-ms supported", func(t *testing.T) {
		h := http.Header{"X-Ms-Retry-After-Ms": {"250.5"}}
		got := retryAfter(h, now)
		want := now.Add(250500 * time.Microsecond)
		if got == nil || !got.Equal(want) {
			t.Fatalf("x-ms-retry-after-ms = %v, want %v", got, want)
		}
	})

	t.Run("zero millisecond header honored", func(t *testing.T) {
		h := http.Header{"Retry-After-Ms": {"0"}, "Retry-After": {"10"}}
		got := retryAfter(h, now)
		if got == nil || !got.Equal(now) {
			t.Fatalf("zero retry-after-ms = %v, want %v", got, now)
		}
	})

	t.Run("explicit Retry-After not amplified by window reset hints", func(t *testing.T) {
		h := http.Header{
			"Retry-After":                       {"2"},
			"X-Ratelimit-Reset-Tokens":          {"300"},
			"Anthropic-Ratelimit-Reset":         {reset10m},
			"Anthropic-Ratelimit-Unified-Reset": {reset10m},
		}
		for _, proto := range []domain.Protocol{domain.OpenAIChat, domain.OpenAIResponses, domain.Anthropic} {
			got := For(proto).RetryAfter(h, now)
			if got == nil || !got.Equal(now.Add(2*time.Second)) {
				t.Fatalf("protocol %s Retry-After amplified: got %v, want %v", proto, got, now.Add(2*time.Second))
			}
		}
	})

	t.Run("fallback reset hints pick earliest future value", func(t *testing.T) {
		h := http.Header{
			"X-Ratelimit-Reset-Tokens":   {"120"},
			"X-Ratelimit-Reset-Requests": {"5"},
			"Anthropic-Ratelimit-Reset":  {now.Add(30 * time.Second).Format(time.RFC3339)},
			"X-Ratelimit-Reset":          {now.Add(60 * time.Second).Format(time.RFC3339)},
		}
		got := retryAfter(h, now)
		if got == nil || !got.Equal(now.Add(5*time.Second)) {
			t.Fatalf("earliest future reset = %v, want %v", got, now.Add(5*time.Second))
		}
	})

	t.Run("past-only reset hints return nil", func(t *testing.T) {
		h := http.Header{
			"X-Ratelimit-Reset":          {now.Add(-10 * time.Second).Format(time.RFC3339)},
			"X-Ratelimit-Reset-Requests": {"-5"},
			"Anthropic-Ratelimit-Reset":  {now.Add(-time.Minute).Format(time.RFC3339)},
		}
		if got := retryAfter(h, now); got != nil {
			t.Fatalf("past reset hints should return nil, got %v", got)
		}
	})

	t.Run("invalid explicit headers fall back cleanly", func(t *testing.T) {
		h := http.Header{
			"Retry-After-Ms":             {"not-a-number"},
			"X-Ms-Retry-After-Ms":        {"-20"},
			"Retry-After":                {"-1"},
			"X-Ratelimit-Reset-Requests": {"4"},
			"X-Ratelimit-Reset-Tokens":   {"90"},
		}
		got := retryAfter(h, now)
		if got == nil || !got.Equal(now.Add(4*time.Second)) {
			t.Fatalf("fallback after invalid explicit headers = %v, want %v", got, now.Add(4*time.Second))
		}
	})

	t.Run("all adapters share priority rules", func(t *testing.T) {
		h := http.Header{"Retry-After": {"3"}, "X-Ratelimit-Reset": {"300"}}
		for _, proto := range []domain.Protocol{domain.OpenAIChat, domain.OpenAIResponses, domain.Anthropic} {
			got := For(proto).RetryAfter(h, now)
			if got == nil || !got.Equal(now.Add(3*time.Second)) {
				t.Fatalf("%s RetryAfter = %v, want %v", proto, got, now.Add(3*time.Second))
			}
		}
	})
}
