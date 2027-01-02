package compatcheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

// 1x1 transparent PNG used only for synthetic vision capability probes.
const onePixelPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

const probePromptText = "Reply OK"

func nativeProbeBody(p domain.Protocol, model string, vision bool, reasoningName string) ([]byte, error) {
	var body map[string]any
	switch p {
	case domain.OpenAIChat:
		var content any = probePromptText
		if vision {
			content = []any{
				map[string]any{"type": "text", "text": probePromptText},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + onePixelPNGBase64}},
			}
		}
		body = map[string]any{
			"model":    model,
			"stream":   false,
			"messages": []any{map[string]any{"role": "user", "content": content}},
		}
	case domain.OpenAIResponses:
		var input any = probePromptText
		if vision {
			input = []any{map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "input_text", "text": probePromptText},
					map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + onePixelPNGBase64},
				},
			}}
		}
		body = map[string]any{"model": model, "stream": false, "input": input}
	case domain.Anthropic:
		var content any = probePromptText
		if vision {
			content = []any{
				map[string]any{"type": "text", "text": probePromptText},
				map[string]any{"type": "image", "source": map[string]any{
					"type": "base64", "media_type": "image/png", "data": onePixelPNGBase64,
				}},
			}
		}
		body = map[string]any{
			"model":      model,
			"stream":     false,
			"max_tokens": 64,
			"messages":   []any{map[string]any{"role": "user", "content": content}},
		}
	default:
		return nil, errors.New("unsupported protocol for compatibility probe")
	}
	if reasoningName != "" {
		if p == domain.Anthropic {
			// Anthropic requires max_tokens > budget_tokens (budget >= 1024). Raise
			// reasoning-probe max_tokens above the budget floor so ClampBudget clamps
			// larger budgets below max_tokens instead of sending 64 vs 1024+.
			body["max_tokens"] = 4096
		}
		body["reasoning_name"] = reasoningName
	}
	return json.Marshal(body)
}

func isJSONArray(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) >= 2 && trimmed[0] == '['
}

func jsonStringField(obj map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := obj[key]
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

// nativeSchemaError returns "" when body is a valid non-streaming response of
// the exact native protocol; otherwise a short diagnostic reason.
func nativeSchemaError(p domain.Protocol, body []byte, contentType string) string {
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		return "unexpected SSE stream response for a non-streaming request"
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) > 0 && (trimmed[0] == '<') {
			return "response is HTML, not native protocol JSON"
		}
		return "response is not a native protocol JSON object"
	}
	switch p {
	case domain.OpenAIChat:
		if raw, ok := obj["choices"]; ok && isJSONArray(raw) {
			return ""
		}
		return "response lacks array field choices for openai_chat"
	case domain.OpenAIResponses:
		if raw, ok := obj["output"]; ok && isJSONArray(raw) {
			return ""
		}
		if s, ok := jsonStringField(obj, "object"); ok && s == "response" {
			return ""
		}
		return "response has neither array output nor object=response for openai_responses"
	case domain.Anthropic:
		typ, _ := jsonStringField(obj, "type")
		raw, ok := obj["content"]
		if typ == "message" && ok && isJSONArray(raw) {
			return ""
		}
		return "response lacks type=message and array content for anthropic"
	default:
		return "unsupported protocol"
	}
}
