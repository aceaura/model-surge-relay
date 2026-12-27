package chat

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestBuildRequestProtocolsAndFullHistory(t *testing.T) {
	history := []Message{
		{Role: RoleUser, Content: "first"},
		{Role: RoleAssistant, Content: "answer"},
		{Role: RoleError, Content: "do not send"},
		{Role: RoleUser, Content: "second"},
	}
	wantHistory := []wireMessage{{Role: "user", Content: "first"}, {Role: "assistant", Content: "answer"}, {Role: "user", Content: "second"}}
	tests := []struct {
		name     string
		protocol domain.Protocol
		field    string
	}{
		{name: "anthropic", protocol: domain.Anthropic, field: "messages"},
		{name: "openai chat", protocol: domain.OpenAIChat, field: "messages"},
		{name: "openai responses", protocol: domain.OpenAIResponses, field: "input"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			raw, err := buildRequest("public-model", test.protocol, history, "low")
			if err != nil {
				t.Fatal(err)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatal(err)
			}
			var model string
			if err := json.Unmarshal(body["model"], &model); err != nil || model != "public-model" {
				t.Fatalf("model = %q, err=%v", model, err)
			}
			var effortName string
			if err := json.Unmarshal(body["reasoning_name"], &effortName); err != nil || effortName != "low" {
				t.Fatalf("reasoning_name = %q, err=%v; want low", effortName, err)
			}
			var stream bool
			if err := json.Unmarshal(body["stream"], &stream); err != nil || stream {
				t.Fatalf("stream = %v, err=%v; want false", stream, err)
			}
			var messages []wireMessage
			if err := json.Unmarshal(body[test.field], &messages); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(messages, wantHistory) {
				t.Fatalf("history = %#v, want %#v", messages, wantHistory)
			}
			if test.protocol == domain.Anthropic {
				var maxTokens int
				if err := json.Unmarshal(body["max_tokens"], &maxTokens); err != nil || maxTokens != defaultMaxTokens {
					t.Fatalf("max_tokens = %d, err=%v", maxTokens, err)
				}
			}
		})
	}
}

func TestBuildRequestAttachmentWireShapesAndPlainCompatibility(t *testing.T) {
	pngData := "iVBORw0KGgo="
	jpegData := "/9j/4A=="
	history := []Message{
		{Role: RoleUser, Content: "plain text"},
		{Role: RoleAssistant, Content: "plain answer", Attachments: []Attachment{}},
		{Role: RoleUser, Content: "", Attachments: []Attachment{
			{MIME: "image/png", Data: pngData},
			{MIME: "image/jpeg", Data: jpegData},
		}},
		{Role: RoleError, Content: "skip error", Attachments: []Attachment{{MIME: "image/png", Data: pngData}}},
		{Role: RoleUser, Content: "看图说明", Attachments: []Attachment{{MIME: "image/png", Data: pngData}}},
		{Role: RoleAssistant, Content: "有图历史回复", Attachments: []Attachment{{MIME: "image/png", Data: pngData}}},
	}

	for _, proto := range domain.Protocols() {
		t.Run(string(proto), func(t *testing.T) {
			raw, err := buildRequest("public-model", proto, history, "  ")
			if err != nil {
				t.Fatal(err)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatal(err)
			}
			if _, exists := body["reasoning_name"]; exists {
				t.Fatalf("blank effortName must omit reasoning_name: %s", body["reasoning_name"])
			}
			key := "messages"
			if proto == domain.OpenAIResponses {
				key = "input"
			}
			var items []map[string]json.RawMessage
			if err := json.Unmarshal(body[key], &items); err != nil {
				t.Fatal(err)
			}
			// error item skipped: 6 input messages -> 5 wire items.
			if len(items) != 5 {
				t.Fatalf("wire item count = %d, want 5: %s", len(items), body[key])
			}

			// First two plain messages must retain the exact legacy wireMessage shape.
			for i, want := range []wireMessage{
				{Role: "user", Content: "plain text"},
				{Role: "assistant", Content: "plain answer"},
			} {
				if len(items[i]) != 2 {
					t.Fatalf("plain item %d must only have role and content: %v", i, items[i])
				}
				var role, contentString string
				if err := json.Unmarshal(items[i]["role"], &role); err != nil || role != want.Role {
					t.Fatalf("plain item %d role = %q, want %q", i, role, want.Role)
				}
				if err := json.Unmarshal(items[i]["content"], &contentString); err != nil || contentString != want.Content {
					t.Fatalf("plain content must stay string %q: %s err=%v", want.Content, items[i]["content"], err)
				}
			}

			// Pure image message (index 2) has only image blocks.
			pureImages := decodeBlockItems(t, proto, items[2], "user")
			if len(pureImages) != 2 {
				t.Fatalf("pure image blocks = %+v, want 2 image blocks", pureImages)
			}
			assertImageBlock(t, proto, pureImages[0], "image/png", pngData)
			assertImageBlock(t, proto, pureImages[1], "image/jpeg", jpegData)

			// Mixed user message (index 3): image first, text second.
			mixed := decodeBlockItems(t, proto, items[3], "user")
			if len(mixed) != 2 {
				t.Fatalf("mixed blocks = %+v, want image + text", mixed)
			}
			assertImageBlock(t, proto, mixed[0], "image/png", pngData)
			assertTextBlock(t, proto, mixed[1], "看图说明")

			// Assistant message with attachments also uses native blocks.
			assistantBlocks := decodeBlockItems(t, proto, items[4], "assistant")
			if len(assistantBlocks) != 2 {
				t.Fatalf("assistant image history blocks = %+v", assistantBlocks)
			}
		})
	}
}

func decodeBlockItems(t *testing.T, proto domain.Protocol, item map[string]json.RawMessage, wantRole string) []map[string]any {
	t.Helper()
	var role string
	if err := json.Unmarshal(item["role"], &role); err != nil || role != wantRole {
		t.Fatalf("block item role = %q, want %q, err=%v", role, wantRole, err)
	}
	if proto == domain.OpenAIResponses {
		var typ string
		if err := json.Unmarshal(item["type"], &typ); err != nil || typ != "message" {
			t.Fatalf("Responses attachment item type = %q, want message, err=%v", typ, err)
		}
	} else if _, hasType := item["type"]; hasType {
		t.Fatalf("non-Responses block item must not have type: %s", item)
	}
	var blocks []map[string]any
	if err := json.Unmarshal(item["content"], &blocks); err != nil {
		t.Fatalf("decode content blocks from %s: %v", item["content"], err)
	}
	return blocks
}

func assertImageBlock(t *testing.T, proto domain.Protocol, block map[string]any, mime, data string) {
	t.Helper()
	dataURL := "data:" + mime + ";base64," + data
	switch proto {
	case domain.OpenAIChat:
		if block["type"] != "image_url" {
			t.Fatalf("chat image block type = %v", block["type"])
		}
		imageURL, ok := block["image_url"].(map[string]any)
		if !ok || imageURL["url"] != dataURL {
			t.Fatalf("chat image_url = %+v, want %s", block["image_url"], dataURL)
		}
	case domain.OpenAIResponses:
		if block["type"] != "input_image" || block["image_url"] != dataURL {
			t.Fatalf("responses image block = %+v, want input_image %s", block, dataURL)
		}
	case domain.Anthropic:
		if block["type"] != "image" {
			t.Fatalf("anthropic image block type = %v", block["type"])
		}
		source, ok := block["source"].(map[string]any)
		if !ok || source["type"] != "base64" || source["media_type"] != mime || source["data"] != data {
			t.Fatalf("anthropic image source = %+v", block["source"])
		}
	}
}

func assertTextBlock(t *testing.T, proto domain.Protocol, block map[string]any, text string) {
	t.Helper()
	wantType := "text"
	if proto == domain.OpenAIResponses {
		wantType = "input_text"
	}
	if block["type"] != wantType || block["text"] != text || len(block) != 2 {
		t.Fatalf("text block = %+v, want type=%s text=%q", block, wantType, text)
	}
}

func TestBuildRequestResponsesAttachmentItemEnvelope(t *testing.T) {
	raw, err := buildRequest("m", domain.OpenAIResponses, []Message{
		{Role: RoleUser, Content: "with image", Attachments: []Attachment{{MIME: "image/webp", Data: "UklGRg=="}}},
		{Role: RoleUser, Content: "text only"},
	}, "low")
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Input []map[string]json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || len(body.Input) != 2 {
		t.Fatalf("input = %+v err=%v", body.Input, err)
	}
	var typ string
	if err := json.Unmarshal(body.Input[0]["type"], &typ); err != nil || typ != "message" {
		t.Fatalf("attachment Responses item type = %q, err=%v; raw=%s", typ, err, body.Input[0])
	}
	if _, hasType := body.Input[1]["type"]; hasType {
		t.Fatalf("plain Responses item unexpectedly has type: %v", body.Input[1])
	}
}

func TestParseAssistantResponseProtocols(t *testing.T) {
	tests := []struct {
		name     string
		protocol domain.Protocol
		raw      string
		text     string
		usage    domain.Usage
	}{
		{
			name: "anthropic", protocol: domain.Anthropic, text: "hello\nworld",
			raw:   `{"content":[{"type":"text","text":"hello"},{"type":"tool_use"},{"type":"text","text":"world"}],"usage":{"input_tokens":11,"output_tokens":7,"cache_read_input_tokens":3}}`,
			usage: domain.Usage{InputTokens: 11, OutputTokens: 7, CacheReadTokens: 3},
		},
		{
			name: "openai chat", protocol: domain.OpenAIChat, text: "chat answer",
			raw:   `{"choices":[{"message":{"role":"assistant","content":"chat answer"}}],"usage":{"prompt_tokens":13,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":4}}}`,
			usage: domain.Usage{InputTokens: 13, OutputTokens: 5, CacheReadTokens: 4},
		},
		{
			name: "openai chat content parts", protocol: domain.OpenAIChat, text: "part one\npart two",
			raw: `{"choices":[{"message":{"content":[{"type":"text","text":"part one"},{"type":"output_text","text":"part two"}]}}]}`,
		},
		{
			name: "openai responses", protocol: domain.OpenAIResponses, text: "response answer",
			raw:   `{"output":[{"type":"message","content":[{"type":"output_text","text":"response answer"}]}],"usage":{"input_tokens":17,"output_tokens":9,"input_tokens_details":{"cached_tokens":6}}}`,
			usage: domain.Usage{InputTokens: 17, OutputTokens: 9, CacheReadTokens: 6},
		},
		{
			name: "openai responses output text", protocol: domain.OpenAIResponses, text: "convenience text",
			raw: `{"output_text":"convenience text"}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			text, usage, err := parseAssistantResponse(test.protocol, []byte(test.raw))
			if err != nil {
				t.Fatal(err)
			}
			if text != test.text || usage != test.usage {
				t.Fatalf("text=%q usage=%+v, want text=%q usage=%+v", text, usage, test.text, test.usage)
			}
		})
	}
}

func TestParseAssistantResponseRejectsInvalidPayloads(t *testing.T) {
	for _, proto := range domain.Protocols() {
		if _, _, err := parseAssistantResponse(proto, []byte("not json")); !errors.Is(err, errUnparseableResponse) {
			t.Fatalf("protocol %s error = %v", proto, err)
		}
	}
	if _, _, err := parseAssistantResponse(domain.OpenAIChat, []byte(`{"choices":[]}`)); !errors.Is(err, errUnparseableResponse) {
		t.Fatalf("empty choices error = %v", err)
	}
}
