package selection

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

const (
	AffinityKeySourceExplicit   = "explicit"
	AffinityKeySourceDefault    = "default"
	AffinityKeySourcePrefixHash = "prefix_hash"
	AffinityKeySourceNone       = "none"

	maxAffinitySessionKeyLen = 512
	maxPrefixStableItems     = 16
)

var (
	DefaultAffinityHeaders = []string{
		"x-session-id", "x-conversation-id", "x-thread-id", "x-user-id",
	}
	DefaultAffinityBodyPaths = []string{
		"/session_id", "/conversation_id", "/thread_id", "/user",
		"/metadata/session_id", "/metadata/conversation_id", "/metadata/thread_id", "/metadata/user_id",
	}
)

// ResolveAffinitySessionKey derives SessionKey and SessionKeySource without
// mutating request or config. Explicit affinity.headers/body_paths win first,
// then built-in default session headers/fields, then (when AutoPrefixHash is on)
// the deterministic prompt prefix hash, and finally no key.
func ResolveAffinitySessionKey(request RequestFacts, config *AffinityConfig) RequestFacts {
	normalized := AffinityConfig{}
	if config != nil {
		normalized = config.Normalize()
	}
	if config != nil {
		if value := sessionKeyFromHeaders(request.Headers, config.Headers); value != "" {
			request.SessionKey = value
			request.SessionKeySource = AffinityKeySourceExplicit
			return request
		}
		if value := sessionKeyFromBody(request.Body, config.BodyPaths); value != "" {
			request.SessionKey = value
			request.SessionKeySource = AffinityKeySourceExplicit
			return request
		}
	}
	if value := sessionKeyFromHeaders(request.Headers, DefaultAffinityHeaders); value != "" {
		request.SessionKey = value
		request.SessionKeySource = AffinityKeySourceDefault
		return request
	}
	if value := sessionKeyFromBody(request.Body, DefaultAffinityBodyPaths); value != "" {
		request.SessionKey = value
		request.SessionKeySource = AffinityKeySourceDefault
		return request
	}
	if normalized.AutoPrefixHash {
		if key, _, ok := PrefixSessionKey(request.Body, request.Protocol, normalized.EffectiveMinPrefixChars(), normalized.EffectiveMaxPrefixChars()); ok {
			request.SessionKey = key
			request.SessionKeySource = AffinityKeySourcePrefixHash
			return request
		}
	}
	request.SessionKey = ""
	request.SessionKeySource = AffinityKeySourceNone
	return request
}

func sessionKeyFromHeaders(headers map[string]string, names []string) string {
	for _, name := range names {
		value, ok := ruleHeaderValue(headers, strings.TrimSpace(name))
		if !ok {
			continue
		}
		if cleaned := cleanAffinitySessionValue(value); cleaned != "" {
			return cleaned
		}
	}
	return ""
}

func sessionKeyFromBody(body map[string]any, paths []string) string {
	for _, path := range paths {
		value, ok, err := jsonPointerValue(body, strings.TrimSpace(path))
		if err != nil || !ok {
			continue
		}
		if cleaned := cleanAffinitySessionValue(value); cleaned != "" {
			return cleaned
		}
	}
	return ""
}

func cleanAffinitySessionValue(value any) string {
	text, ok := affinityScalarKey(value)
	if !ok {
		return ""
	}
	text = strings.TrimSpace(text)
	if text == "" || len(text) > maxAffinitySessionKeyLen {
		return ""
	}
	return text
}

// PrefixSessionKey extracts protocol-specific stable prefix content (ignoring
// trailing incremental messages, timestamps/cache_control markers and binary
// payloads), enforces min/max rune thresholds and returns a salted SHA-256 key
// with no plaintext content.
func PrefixSessionKey(body map[string]any, proto string, minChars, maxChars int) (string, int, bool) {
	if body == nil {
		return "", 0, false
	}
	if minChars <= 0 {
		minChars = DefaultAffinityMinPrefixChars
	}
	if maxChars <= 0 {
		maxChars = DefaultAffinityMaxPrefixChars
	}
	prefix := strings.TrimSpace(strings.Join(prefixSections(body, proto), "\n"))
	runes := []rune(prefix)
	count := len(runes)
	if count < minChars {
		return "", count, false
	}
	if len(runes) > maxChars {
		runes = runes[:maxChars]
	}
	model, _ := body["model"].(string)
	digest := sha256.Sum256([]byte("msr-prefix-v1\x00" + proto + "\x00" + model + "\x00" + string(runes)))
	return "pfx:" + hex.EncodeToString(digest[:]), count, true
}

func prefixSections(body map[string]any, proto string) []string {
	sections := make([]string, 0, 18)
	appendSection := func(label, text string) {
		text = strings.TrimSpace(text)
		if text != "" {
			sections = append(sections, label+": "+text)
		}
	}
	switch proto {
	case "openai_chat":
		appendSection("system", extractPrefixText(body["system"]))
		if tools := canonicalToolsJSON(body["tools"]); tools != "" {
			sections = append(sections, "tools: "+tools)
		}
		sections = appendStableItems(sections, body["messages"])
	case "anthropic":
		appendSection("system", extractPrefixText(body["system"]))
		if tools := canonicalToolsJSON(body["tools"]); tools != "" {
			sections = append(sections, "tools: "+tools)
		}
		sections = appendStableItems(sections, body["messages"])
	case "openai_responses":
		appendSection("instructions", extractPrefixText(body["instructions"]))
		if tools := canonicalToolsJSON(body["tools"]); tools != "" {
			sections = append(sections, "tools: "+tools)
		}
		if input, ok := body["input"].(string); ok {
			appendSection("input", input)
		} else {
			sections = appendStableItems(sections, body["input"])
		}
	}
	return sections
}

func appendStableItems(sections []string, value any) []string {
	items, ok := value.([]any)
	if !ok || len(items) < 2 {
		return sections
	}
	limit := len(items) - 1
	if limit > maxPrefixStableItems {
		limit = maxPrefixStableItems
	}
	for i := 0; i < limit; i++ {
		if itemText := formatPrefixItem(items[i]); itemText != "" {
			sections = append(sections, itemText)
		}
	}
	return sections
}

func formatPrefixItem(value any) string {
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	object, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	role, _ := object["role"].(string)
	if strings.TrimSpace(role) == "" {
		role, _ = object["type"].(string)
	}
	if strings.TrimSpace(role) == "" {
		role = "item"
	}
	text := extractPrefixText(object["content"])
	if strings.TrimSpace(text) == "" {
		text = extractPrefixText(object["output"])
	}
	if strings.TrimSpace(text) == "" {
		if args, ok := object["arguments"].(string); ok {
			text = args
		}
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	return strings.TrimSpace(role) + ": " + text
}

func extractPrefixText(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			if part := extractPrefixText(item); strings.TrimSpace(part) != "" {
				parts = append(parts, part)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		kind, _ := typed["type"].(string)
		if kind != "" && kind != "text" && kind != "input_text" && kind != "output_text" {
			return ""
		}
		text, _ := typed["text"].(string)
		return text
	default:
		return ""
	}
}

func canonicalToolsJSON(value any) string {
	items, ok := value.([]any)
	if !ok || len(items) == 0 {
		return ""
	}
	cleaned := stripVolatileJSON(items)
	raw, err := json.Marshal(cleaned)
	if err != nil || len(raw) == 0 || string(raw) == "[]" {
		return ""
	}
	return string(raw)
}

func stripVolatileJSON(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if key == "cache_control" {
				continue
			}
			out[key] = stripVolatileJSON(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = stripVolatileJSON(item)
		}
		return out
	default:
		return value
	}
}
