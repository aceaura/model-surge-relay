package reqlog

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	MaxBodyBytes        = 64 * 1024
	longStringThreshold = 4000
	longStringPrefix    = 2000
)

// RedactRequest converts a JSON request into a bounded, secret-free summary.
// Invalid or empty input is never copied into the result.
func RedactRequest(raw []byte) json.RawMessage {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return json.RawMessage(`{"error":"invalid_json"}`)
	}
	redacted := redactValue(value, "")
	encoded, err := json.Marshal(redacted)
	if err != nil {
		return json.RawMessage(`{"error":"redaction_failed"}`)
	}
	if len(raw) <= MaxBodyBytes && len(encoded) <= MaxBodyBytes {
		return json.RawMessage(encoded)
	}
	return boundedPreview(encoded)
}

func redactValue(value any, key string) any {
	if isSecretKey(key) {
		return nil
	}
	switch normalizedKey(key) {
	case "messages", "input", "system", "contents":
		return itemPlaceholder(value)
	case "tools":
		return toolNames(value)
	}
	switch typed := value.(type) {
	case map[string]any:
		imageBlock := isImageBlock(typed)
		out := make(map[string]any, len(typed))
		for childKey, child := range typed {
			if isSecretKey(childKey) {
				continue
			}
			if imageBlock {
				norm := normalizedKey(childKey)
				if norm == "data" || norm == "imageurl" || norm == "url" || norm == "filedata" {
					out[childKey] = "[image]"
					continue
				}
			}
			out[childKey] = redactValue(child, childKey)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, child := range typed {
			out[index] = redactValue(child, key)
		}
		return out
	case string:
		if strings.HasPrefix(strings.ToLower(typed), "data:image/") {
			return "[image data]"
		}
		return truncateLongString(typed)
	default:
		return value
	}
}

func isImageBlock(value map[string]any) bool {
	if kind, ok := value["type"].(string); ok {
		kind = strings.ToLower(kind)
		if kind == "image" || kind == "image_url" || kind == "input_image" {
			return true
		}
	}
	_, hasMedia := value["media_type"]
	_, hasData := value["data"]
	return hasMedia && hasData
}

func itemPlaceholder(value any) string {
	count := 0
	switch typed := value.(type) {
	case []any:
		count = len(typed)
	case map[string]any:
		count = len(typed)
	case string:
		if typed != "" {
			count = 1
		}
	case nil:
		count = 0
	default:
		count = 1
	}
	if count == 1 {
		return "[1 item]"
	}
	return "[" + jsonNumber(count) + " items]"
}

func jsonNumber(value int) string {
	// Avoid fmt in this hot path; item counts are small and non-negative.
	if value == 0 {
		return "0"
	}
	var buffer [24]byte
	position := len(buffer)
	for value > 0 {
		position--
		buffer[position] = byte('0' + value%10)
		value /= 10
	}
	return string(buffer[position:])
}

func toolNames(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return []string{}
	}
	names := make([]string, 0, len(items))
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := object["name"].(string)
		if name == "" {
			if function, ok := object["function"].(map[string]any); ok {
				name, _ = function["name"].(string)
			}
		}
		if name != "" {
			names = append(names, truncateLongString(name))
		}
	}
	return names
}

func truncateLongString(value string) string {
	if utf8.RuneCountInString(value) <= longStringThreshold {
		return value
	}
	runes := []rune(value)
	return string(runes[:longStringPrefix])
}

func normalizedKey(key string) string {
	key = strings.ToLower(strings.TrimSpace(key))
	key = strings.ReplaceAll(key, "-", "")
	key = strings.ReplaceAll(key, "_", "")
	return key
}

func isSecretKey(key string) bool {
	switch normalizedKey(key) {
	case "authorization", "proxyauthorization", "xapikey", "apikey",
		"gatewaykey", "adminkey", "managementkey", "accesstoken", "refreshtoken",
		"xauthtoken", "authtoken", "token", "secret", "clientsecret", "password",
		"credential", "credentials", "privatekey", "cookie", "setcookie":
		return true
	default:
		return false
	}
}

func boundedPreview(encoded []byte) json.RawMessage {
	// Keep valid JSON rather than storing an invalid raw JSON prefix in JSONB.
	const overhead = `{"truncated":true,"preview":""}`
	prefix := encoded
	if len(prefix) > MaxBodyBytes {
		prefix = prefix[:MaxBodyBytes]
		for !utf8.Valid(prefix) && len(prefix) > 0 {
			prefix = prefix[:len(prefix)-1]
		}
	}
	for {
		candidate, _ := json.Marshal(struct {
			Truncated bool   `json:"truncated"`
			Preview   string `json:"preview"`
		}{Truncated: true, Preview: string(prefix)})
		if len(candidate) <= MaxBodyBytes {
			return json.RawMessage(candidate)
		}
		overflow := len(candidate) - MaxBodyBytes + 1
		if overflow >= len(prefix) {
			return json.RawMessage(`{"truncated":true}`)
		}
		prefix = prefix[:len(prefix)-overflow]
		for !utf8.Valid(prefix) && len(prefix) > 0 {
			prefix = prefix[:len(prefix)-1]
		}
		if len(overhead) >= MaxBodyBytes {
			return json.RawMessage(`{"truncated":true}`)
		}
	}
}

func RedactResponse(raw string) string {
	if len(raw) > MaxBodyBytes {
		raw = raw[:MaxBodyBytes]
		for !utf8.ValidString(raw) && raw != "" {
			raw = raw[:len(raw)-1]
		}
	}
	return raw
}

// LimitedBuffer accepts every write while retaining at most the configured
// prefix. The default limit is 64 KiB.
type LimitedBuffer struct {
	mu        sync.Mutex
	buffer    []byte
	limit     int
	truncated bool
}

func NewLimitedBuffer(limit ...int) *LimitedBuffer {
	maximum := MaxBodyBytes
	if len(limit) > 0 && limit[0] > 0 {
		maximum = limit[0]
	}
	return &LimitedBuffer{buffer: make([]byte, 0, min(maximum, 4096)), limit: maximum}
}

func (b *LimitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	originalLength := len(p)
	remaining := b.limit - len(b.buffer)
	if remaining > 0 {
		if len(p) > remaining {
			b.buffer = append(b.buffer, p[:remaining]...)
			b.truncated = true
		} else {
			b.buffer = append(b.buffer, p...)
		}
	}
	if len(p) > remaining {
		b.truncated = true
	}
	return originalLength, nil
}

func (b *LimitedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buffer...)
}

func (b *LimitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buffer)
}

func (b *LimitedBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.buffer)
}

func (b *LimitedBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}
