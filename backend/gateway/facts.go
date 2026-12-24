package gateway

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

const (
	maxRuleTextBytes = 1 << 20
	maxSessionKeyLen = 512
)

var defaultAffinityHeaders = []string{
	"x-session-id", "x-conversation-id", "x-thread-id", "x-user-id",
}

var defaultAffinityBodyPaths = []string{
	"/session_id", "/conversation_id", "/thread_id", "/user",
	"/metadata/session_id", "/metadata/conversation_id", "/metadata/thread_id", "/metadata/user_id",
}

// BuildRequestFacts decodes the request once for every strategy. Text is only
// deterministic protocol content, never an AI evaluation of request quality.
func BuildRequestFacts(raw []byte, protocol domain.Protocol, stream bool, headers http.Header, affinity *selection.AffinityConfig) selection.RequestFacts {
	facts, _ := BuildRequestFactsChecked(raw, protocol, stream, headers, affinity)
	return facts
}

func BuildRequestFactsChecked(raw []byte, proto domain.Protocol, stream bool, headers http.Header, affinity *selection.AffinityConfig) (selection.RequestFacts, error) {
	facts := selection.RequestFacts{
		Protocol: string(proto), Stream: stream, RawBytes: int64(len(raw)),
		Headers: make(map[string]string, len(headers)),
	}
	for name, values := range headers {
		facts.Headers[strings.ToLower(name)] = strings.Join(values, ",")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&facts.Body); err != nil {
		return facts, err
	}
	req, err := protocol.ExtractRequirements(proto, facts.Body)
	if err != nil {
		return facts, err
	}
	facts.Requirements = req
	facts.OutputTokens = requestOutputTokens(facts.Body, proto)
	if facts.Body != nil {
		var text strings.Builder
		for _, key := range []string{"messages", "input", "system"} {
			collectRequestText(&text, facts.Body[key])
		}
		facts.Text = text.String()
	}
	facts.SessionKey = affinitySessionKey(facts, affinity)
	return facts, nil
}

func affinitySessionKey(facts selection.RequestFacts, affinity *selection.AffinityConfig) string {
	headers := defaultAffinityHeaders
	paths := defaultAffinityBodyPaths
	if affinity != nil {
		if len(affinity.Headers) > 0 {
			headers = affinity.Headers
		}
		if len(affinity.BodyPaths) > 0 {
			paths = affinity.BodyPaths
		}
	}
	for _, name := range headers {
		if value := cleanSessionValue(facts.Headers[strings.ToLower(strings.TrimSpace(name))]); value != "" {
			return value
		}
	}
	for _, path := range paths {
		if value, ok := jsonPointer(facts.Body, strings.TrimSpace(path)); ok {
			if value := cleanSessionValue(value); value != "" {
				return value
			}
		}
	}
	return ""
}

func cleanSessionValue(value any) string {
	var text string
	switch value := value.(type) {
	case string:
		text = value
	case json.Number:
		text = value.String()
	case float64:
		text = strconv.FormatFloat(value, 'g', -1, 64)
	case bool:
		text = strconv.FormatBool(value)
	default:
		return ""
	}
	text = strings.TrimSpace(text)
	if text == "" || len(text) > maxSessionKeyLen {
		return ""
	}
	return text
}

func jsonPointer(body any, pointer string) (any, bool) {
	if pointer == "" {
		return body, true
	}
	if !strings.HasPrefix(pointer, "/") {
		return nil, false
	}
	current := body
	for _, segment := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		segment = strings.ReplaceAll(strings.ReplaceAll(segment, "~1", "/"), "~0", "~")
		switch value := current.(type) {
		case map[string]any:
			current = value[segment]
		case []any:
			index, err := strconv.Atoi(segment)
			if err != nil || index < 0 || index >= len(value) {
				return nil, false
			}
			current = value[index]
		default:
			return nil, false
		}
	}
	return current, true
}

func requestOutputTokens(body any, protocol domain.Protocol) int64 {
	object, ok := body.(map[string]any)
	if !ok {
		return 0
	}
	keys := []string{"max_tokens"}
	switch protocol {
	case domain.OpenAIChat:
		keys = []string{"max_completion_tokens", "max_tokens"}
	case domain.OpenAIResponses:
		keys = []string{"max_output_tokens"}
	}
	for _, key := range keys {
		if value, ok := positiveInteger(object[key]); ok {
			return value
		}
	}
	return 0
}

func positiveInteger(value any) (int64, bool) {
	switch value := value.(type) {
	case json.Number:
		integer, err := value.Int64()
		return integer, err == nil && integer > 0
	case float64:
		if value > 0 && value <= math.MaxInt64 && value == math.Trunc(value) {
			return int64(value), true
		}
	case int:
		return int64(value), value > 0
	case int64:
		return value, value > 0
	}
	return 0, false
}

func collectRequestText(text *strings.Builder, value any) {
	if value == nil || text.Len() >= maxRuleTextBytes {
		return
	}
	switch value := value.(type) {
	case string:
		appendRequestText(text, value)
	case []any:
		for _, item := range value {
			collectRequestText(text, item)
		}
	case map[string]any:
		if content, ok := value["text"].(string); ok {
			appendRequestText(text, content)
		}
		if content, exists := value["content"]; exists {
			collectRequestText(text, content)
		}
	}
}

func appendRequestText(text *strings.Builder, value string) {
	if strings.TrimSpace(value) == "" || text.Len() >= maxRuleTextBytes {
		return
	}
	if text.Len() > 0 {
		text.WriteByte('\n')
	}
	remaining := maxRuleTextBytes - text.Len()
	if len(value) > remaining {
		value = value[:remaining]
	}
	text.WriteString(value)
}
