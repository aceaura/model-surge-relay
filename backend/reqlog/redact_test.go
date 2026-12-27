package reqlog

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRedactRequestContentAndSecrets(t *testing.T) {
	t.Parallel()
	raw := []byte(`{
		"model":"claude","messages":[{"role":"user","content":"private message"}],
		"input":"private input","system":"private system","contents":[{"text":"private contents"}],
		"tools":[{"name":"search","description":"private description"},{"function":{"name":"lookup"}}],
		"authorization":"Bearer secret","headers":{"X-API-Key":"secret","x-safe":"ok"},
		"nested":{"api_key":"secret","password":"secret","safe":"value"}
	}`)
	redacted := RedactRequest(raw)
	var value map[string]any
	if err := json.Unmarshal(redacted, &value); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"messages", "input", "system", "contents"} {
		if _, ok := value[key].(string); !ok {
			t.Errorf("%s = %#v, want item placeholder", key, value[key])
		}
	}
	if value["messages"] != "[1 item]" || value["contents"] != "[1 item]" {
		t.Errorf("unexpected placeholders: %#v", value)
	}
	tools, ok := value["tools"].([]any)
	if !ok || len(tools) != 2 || tools[0] != "search" || tools[1] != "lookup" {
		t.Errorf("tools = %#v", value["tools"])
	}
	headers := value["headers"].(map[string]any)
	if _, exists := headers["X-API-Key"]; exists || headers["x-safe"] != "ok" {
		t.Errorf("headers = %#v", headers)
	}
	nested := value["nested"].(map[string]any)
	if len(nested) != 1 || nested["safe"] != "value" {
		t.Errorf("nested = %#v", nested)
	}
	for _, secret := range []string{"private message", "private input", "private system", "private contents", "private description", "Bearer secret"} {
		if bytes.Contains(redacted, []byte(secret)) {
			t.Errorf("redacted body contains %q", secret)
		}
	}
}

func TestRedactRequestStringBoundariesAndUnicode(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		length int
		want   int
	}{{3999, 3999}, {4000, 4000}, {4001, 2000}} {
		input := strings.Repeat("界", test.length)
		raw, _ := json.Marshal(map[string]string{"note": input})
		var output map[string]string
		if err := json.Unmarshal(RedactRequest(raw), &output); err != nil {
			t.Fatal(err)
		}
		if got := utf8.RuneCountInString(output["note"]); got != test.want {
			t.Errorf("length %d produced %d runes, want %d", test.length, got, test.want)
		}
	}
}

func TestRedactRequestSizeLimitAndInvalidJSON(t *testing.T) {
	t.Parallel()
	values := make([]any, 100)
	for index := range values {
		values[index] = strings.Repeat("a", 3000)
	}
	raw, _ := json.Marshal(map[string]any{"values": values})
	redacted := RedactRequest(raw)
	if len(redacted) > MaxBodyBytes {
		t.Fatalf("redacted length = %d, limit = %d", len(redacted), MaxBodyBytes)
	}
	var summary struct {
		Truncated bool   `json:"truncated"`
		Preview   string `json:"preview"`
	}
	if err := json.Unmarshal(redacted, &summary); err != nil {
		t.Fatal(err)
	}
	if !summary.Truncated || summary.Preview == "" {
		t.Fatalf("unexpected bounded summary: %s", redacted)
	}
	if got := RedactRequest([]byte(`{"secret":`)); string(got) != `{"error":"invalid_json"}` {
		t.Fatalf("invalid JSON result = %s", got)
	}
	if got := RedactRequest(nil); got != nil {
		t.Fatalf("empty input = %s, want nil", got)
	}
	response := RedactResponse(strings.Repeat("x", MaxBodyBytes+100))
	if len(response) != MaxBodyBytes {
		t.Fatalf("RedactResponse length = %d", len(response))
	}
}

func TestLimitedBuffer(t *testing.T) {
	t.Parallel()
	buffer := NewLimitedBuffer(8)
	if n, err := buffer.Write([]byte("abcd")); n != 4 || err != nil {
		t.Fatalf("first Write = %d, %v", n, err)
	}
	if n, err := buffer.Write([]byte("efghijkl")); n != 8 || err != nil {
		t.Fatalf("second Write = %d, %v", n, err)
	}
	if buffer.String() != "abcdefgh" || buffer.Len() != 8 || !buffer.Truncated() {
		t.Fatalf("buffer = %q len=%d truncated=%v", buffer.String(), buffer.Len(), buffer.Truncated())
	}
	copyOfBytes := buffer.Bytes()
	copyOfBytes[0] = 'X'
	if buffer.String() != "abcdefgh" {
		t.Fatal("Bytes exposed mutable internal storage")
	}
	defaultBuffer := NewLimitedBuffer()
	if defaultBuffer.limit != MaxBodyBytes {
		t.Fatalf("default limit = %d", defaultBuffer.limit)
	}
}
