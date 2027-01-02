package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
)

const defaultMaxTokens = 4096

var errUnparseableResponse = errors.New("上游响应无法解析")

type wireMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// wireBlockMessage is only used for turns carrying image attachments. Plain
// text turns keep wireMessage so content stays a JSON string and Responses
// input items keep their original {role, content} shape.
type wireBlockMessage struct {
	Type    string `json:"type,omitempty"`
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

func buildRequest(model string, proto domain.Protocol, history []Message, effortName string) ([]byte, error) {
	if proto != domain.Anthropic && proto != domain.OpenAIChat && proto != domain.OpenAIResponses {
		return nil, errors.New("unsupported chat protocol")
	}
	messages := make([]any, 0, len(history))
	for _, message := range history {
		if message.Role != RoleUser && message.Role != RoleAssistant {
			continue
		}
		if len(message.Attachments) == 0 {
			messages = append(messages, wireMessage{Role: string(message.Role), Content: message.Content})
			continue
		}
		item := wireBlockMessage{Role: string(message.Role), Content: wireContentBlocks(proto, message)}
		if proto == domain.OpenAIResponses {
			item.Type = "message"
		}
		messages = append(messages, item)
	}
	body := map[string]any{"model": model, "stream": false}
	if effortName = strings.TrimSpace(effortName); effortName != "" {
		body["reasoning_name"] = effortName
	}
	switch proto {
	case domain.Anthropic:
		body["max_tokens"] = defaultMaxTokens
		body["messages"] = messages
	case domain.OpenAIChat:
		body["messages"] = messages
	case domain.OpenAIResponses:
		body["input"] = messages
	}
	return json.Marshal(body)
}

func wireContentBlocks(proto domain.Protocol, message Message) []any {
	blocks := make([]any, 0, len(message.Attachments)+1)
	for _, attachment := range message.Attachments {
		dataURL := "data:" + attachment.MIME + ";base64," + attachment.Data
		switch proto {
		case domain.OpenAIChat:
			blocks = append(blocks, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": dataURL},
			})
		case domain.OpenAIResponses:
			blocks = append(blocks, map[string]any{
				"type":      "input_image",
				"image_url": dataURL,
			})
		case domain.Anthropic:
			blocks = append(blocks, map[string]any{
				"type": "image",
				"source": map[string]any{
					"type":       "base64",
					"media_type": attachment.MIME,
					"data":       attachment.Data,
				},
			})
		}
	}
	if message.Content != "" {
		textType := "text"
		if proto == domain.OpenAIResponses {
			textType = "input_text"
		}
		blocks = append(blocks, map[string]any{"type": textType, "text": message.Content})
	}
	return blocks
}

func parseAssistantResponse(proto domain.Protocol, raw []byte) (string, domain.Usage, error) {
	if !json.Valid(raw) {
		return "", domain.Usage{}, errUnparseableResponse
	}
	var text string
	switch proto {
	case domain.Anthropic:
		var body struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			return "", domain.Usage{}, errUnparseableResponse
		}
		parts := make([]string, 0, len(body.Content))
		for _, block := range body.Content {
			if block.Type == "text" {
				parts = append(parts, block.Text)
			}
		}
		text = strings.Join(parts, "\n")
	case domain.OpenAIChat:
		var body struct {
			Choices []struct {
				Message struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(raw, &body); err != nil || len(body.Choices) == 0 {
			return "", domain.Usage{}, errUnparseableResponse
		}
		var err error
		text, err = parseOpenAIContent(body.Choices[0].Message.Content)
		if err != nil {
			return "", domain.Usage{}, errUnparseableResponse
		}
	case domain.OpenAIResponses:
		var body struct {
			OutputText string `json:"output_text"`
			Output     []struct {
				Type    string `json:"type"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"output"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			return "", domain.Usage{}, errUnparseableResponse
		}
		if body.OutputText != "" {
			text = body.OutputText
		} else {
			parts := make([]string, 0)
			for _, item := range body.Output {
				if item.Type != "" && item.Type != "message" {
					continue
				}
				for _, block := range item.Content {
					if block.Type == "output_text" || block.Type == "text" {
						parts = append(parts, block.Text)
					}
				}
			}
			text = strings.Join(parts, "\n")
		}
	default:
		return "", domain.Usage{}, errors.New("unsupported chat protocol")
	}
	usage := protocol.For(proto).UsageFromJSON(raw)
	if strings.TrimSpace(text) == "" {
		// Thinking-only, tool-only or truncated responses carry no displayable text;
		// persisting "" as an assistant turn would poison subsequent buildRequest history.
		return "", usage, errUnparseableResponse
	}
	return text, usage, nil
}

func parseOpenAIContent(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", errUnparseableResponse
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text, nil
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return "", errUnparseableResponse
	}
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		if part.Type == "text" || part.Type == "output_text" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "\n"), nil
}

func effortObservationFromResponse(raw []byte) (string, bool) {
	if len(raw) == 0 || !json.Valid(raw) {
		return "", false
	}
	var body struct {
		EffectiveEffort string `json:"effective_effort"`
		EffortAdjusted  bool   `json:"effort_adjusted"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return "", false
	}
	return body.EffectiveEffort, body.EffortAdjusted
}

func upstreamNameFromResponse(raw []byte) string {
	var body struct {
		UpstreamName string          `json:"upstream_name"`
		Upstream     json.RawMessage `json:"upstream"`
	}
	if json.Unmarshal(raw, &body) != nil || body.UpstreamName != "" {
		return body.UpstreamName
	}
	if len(body.Upstream) == 0 {
		return ""
	}
	var name string
	if json.Unmarshal(body.Upstream, &name) == nil {
		return name
	}
	var upstream struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(body.Upstream, &upstream) == nil {
		return upstream.Name
	}
	return ""
}

func gatewayErrorMessage(status int, raw []byte) string {
	if !json.Valid(raw) {
		return errUnparseableResponse.Error()
	}
	var body struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &body) == nil {
		if body.Message != "" {
			return body.Message
		}
		var message string
		if json.Unmarshal(body.Error, &message) == nil && message != "" {
			return message
		}
		var nested struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(body.Error, &nested) == nil && nested.Message != "" {
			return nested.Message
		}
	}
	return fmt.Sprintf("对话请求失败 (HTTP %d)", status)
}
