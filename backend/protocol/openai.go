package protocol

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

type openAIAdapter struct{ adapter }

func (a *openAIAdapter) ApplyAuth(header http.Header, upstream domain.Upstream) error {
	clearInboundAuth(header)
	if upstream.APIKey != "" {
		header.Set("Authorization", "Bearer "+upstream.APIKey)
	}
	return nil
}

func (a *openAIAdapter) WriteError(w http.ResponseWriter, status int, code, message string, param ...string) {
	writeOpenAIError(w, status, code, message, param...)
}

type openAIUsage struct {
	PromptTokens     *int64 `json:"prompt_tokens"`
	CompletionTokens *int64 `json:"completion_tokens"`
	InputTokens      *int64 `json:"input_tokens"`
	OutputTokens     *int64 `json:"output_tokens"`
	PromptDetails    *struct {
		CachedTokens *int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	InputDetails *struct {
		CachedTokens *int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

func (u openAIUsage) usage(protocol domain.Protocol) domain.Usage {
	var out domain.Usage
	if protocol == domain.OpenAIResponses {
		out.InputTokens = nonNegative(u.InputTokens)
		out.OutputTokens = nonNegative(u.OutputTokens)
		if u.InputDetails != nil {
			out.CacheReadTokens = nonNegative(u.InputDetails.CachedTokens)
		}
	} else {
		out.InputTokens = nonNegative(u.PromptTokens)
		out.OutputTokens = nonNegative(u.CompletionTokens)
		if u.PromptDetails != nil {
			out.CacheReadTokens = nonNegative(u.PromptDetails.CachedTokens)
		}
	}
	return out
}

func nonNegative(value *int64) int64 {
	if value == nil || *value < 0 {
		return 0
	}
	return *value
}

func (a *openAIAdapter) UsageFromJSON(raw []byte) domain.Usage {
	var body struct {
		Usage *openAIUsage `json:"usage"`
	}
	if json.Unmarshal(raw, &body) != nil || body.Usage == nil {
		return domain.Usage{}
	}
	return body.Usage.usage(a.protocol)
}

func (a *openAIAdapter) NewStreamObserver() StreamObserver {
	return newSSEObserver(func(data []byte, current domain.Usage) domain.Usage {
		if a.protocol == domain.OpenAIResponses {
			var event struct {
				Usage    *openAIUsage    `json:"usage"`
				Response json.RawMessage `json:"response"`
			}
			if json.Unmarshal(data, &event) != nil {
				return current
			}
			if event.Usage != nil {
				return event.Usage.usage(a.protocol)
			}
			if len(event.Response) != 0 {
				var response struct {
					Usage *openAIUsage `json:"usage"`
				}
				if json.Unmarshal(event.Response, &response) == nil && response.Usage != nil {
					return response.Usage.usage(a.protocol)
				}
			}
			return current
		}
		var event struct {
			Usage *openAIUsage `json:"usage"`
		}
		if json.Unmarshal(data, &event) == nil && event.Usage != nil {
			return event.Usage.usage(a.protocol)
		}
		return current
	})
}

func (a *openAIAdapter) RetryAfter(header http.Header, now time.Time) *time.Time {
	return retryAfter(header, now)
}
