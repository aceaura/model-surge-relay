package protocol

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

type anthropicAdapter struct{ adapter }

func (a *anthropicAdapter) ApplyAuth(header http.Header, upstream domain.Upstream) error {
	clearInboundAuth(header)
	if upstream.APIKey != "" {
		header.Set("x-api-key", upstream.APIKey)
	}
	if header.Get("anthropic-version") == "" {
		header.Set("anthropic-version", "2023-06-01")
	}
	return nil
}

func (a *anthropicAdapter) WriteError(w http.ResponseWriter, status int, code, message string, param ...string) {
	body := map[string]any{"type": code, "message": message}
	if len(param) > 0 && param[0] != "" {
		body["type"] = openAIErrorType(status)
		body["code"] = code
		body["param"] = param[0]
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": body})
}

type anthropicUsage struct {
	InputTokens     *int64 `json:"input_tokens"`
	OutputTokens    *int64 `json:"output_tokens"`
	CacheReadTokens *int64 `json:"cache_read_input_tokens"`
}

func mergeAnthropicUsage(current domain.Usage, usage *anthropicUsage) domain.Usage {
	if usage == nil {
		return current
	}
	if usage.InputTokens != nil {
		current.InputTokens = nonNegative(usage.InputTokens)
	}
	if usage.OutputTokens != nil {
		current.OutputTokens = nonNegative(usage.OutputTokens)
	}
	if usage.CacheReadTokens != nil {
		current.CacheReadTokens = nonNegative(usage.CacheReadTokens)
	}
	return current
}

func (a *anthropicAdapter) UsageFromJSON(raw []byte) domain.Usage {
	var body struct {
		Usage *anthropicUsage `json:"usage"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return domain.Usage{}
	}
	return mergeAnthropicUsage(domain.Usage{}, body.Usage)
}

func (a *anthropicAdapter) NewStreamObserver() StreamObserver {
	return newSSEObserver(func(data []byte, current domain.Usage) domain.Usage {
		var event struct {
			Type    string          `json:"type"`
			Usage   *anthropicUsage `json:"usage"`
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(data, &event) != nil {
			return current
		}
		current = mergeAnthropicUsage(current, event.Usage)
		if event.Type == "message_start" && len(event.Message) != 0 {
			var message struct {
				Usage *anthropicUsage `json:"usage"`
			}
			if json.Unmarshal(event.Message, &message) == nil {
				current = mergeAnthropicUsage(current, message.Usage)
			}
		}
		return current
	})
}

func (a *anthropicAdapter) RetryAfter(header http.Header, now time.Time) *time.Time {
	return retryAfter(header, now)
}
