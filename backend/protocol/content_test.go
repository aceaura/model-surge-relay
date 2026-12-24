package protocol

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

func TestContentRequirementsImagesAcrossProtocols(t *testing.T) {
	cases := []struct {
		name      string
		proto     domain.Protocol
		body      map[string]any
		wantCount int
		wantMIMEs []string
	}{
		{
			name:  "chat nested content and tool results",
			proto: domain.OpenAIChat,
			body: map[string]any{
				"messages": []any{
					map[string]any{"role": "system", "content": "plain text"},
					map[string]any{"role": "user", "content": []any{
						map[string]any{"type": "text", "text": "describe"},
						map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AAAABBBB"}},
						map[string]any{"type": "image", "image_url": map[string]any{"url": "data:image/gif;base64,IGNORED"}},
						map[string]any{"type": "image_url", "image_url": "https://images.example.com/private/cat.png?sig=secret"},
						map[string]any{
							"type": "tool_result",
							"content": []any{
								map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/webp;base64,CCCC"}},
							},
						},
					}},
					map[string]any{"role": "tool", "output": map[string]any{
						"result": []any{
							map[string]any{"type": "image_url", "image_url": "data:image/jpeg;base64,DDDD"},
						},
					}},
				},
			},
			wantCount: 4,
			wantMIMEs: []string{"image/png", "remote", "image/webp", "image/jpeg"},
		},
		{
			name:  "responses input content and function output",
			proto: domain.OpenAIResponses,
			body: map[string]any{
				"input": []any{
					map[string]any{"role": "user", "content": []any{
						map[string]any{"type": "input_text", "text": "look"},
						map[string]any{"type": "input_image", "image_url": "data:image/png;base64,AAAA"},
						map[string]any{"type": "input_image", "image_url": map[string]any{"url": "https://cdn.example.com/a.png"}},
						map[string]any{"type": "image_url", "image_url": "data:image/gif;base64,NOTRESPONSES"},
					}},
					map[string]any{"type": "function_call_output", "call_id": "c1", "output": []any{
						map[string]any{"type": "input_image", "image_url": "data:image/webp;base64,BBBB"},
					}},
					map[string]any{"type": "input_image", "image_url": "data:image/jpeg;base64,CCCC"},
				},
			},
			wantCount: 4,
			wantMIMEs: []string{"image/png", "remote", "image/webp", "image/jpeg"},
		},
		{
			name:  "anthropic nested tool result content",
			proto: domain.Anthropic,
			body: map[string]any{
				"messages": []any{
					map[string]any{"role": "user", "content": []any{
						map[string]any{"type": "text", "text": "compare"},
						map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": "QUJDRA=="}},
						map[string]any{"type": "image", "source": map[string]any{"type": "base64", "data": "RUZHSA=="}},
						map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/gif;base64,NOTANTHROPIC"}},
						map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": []any{
							map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/webp"}},
							map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": "https://example.com/hidden.png"}},
						}},
					}},
				},
			},
			wantCount: 4,
			wantMIMEs: []string{"image/png", "unknown", "image/webp", "unknown"},
		},
		{
			name:  "responses string input has no images",
			proto: domain.OpenAIResponses,
			body:  map[string]any{"input": "just text"},
		},
		{
			name:  "chat string content has no images",
			proto: domain.OpenAIChat,
			body:  map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hello"}}},
		},
		{
			name:  "images outside content root ignored",
			proto: domain.OpenAIChat,
			body: map[string]any{
				"input": []any{map[string]any{"type": "input_image", "image_url": "data:image/png;base64,AA"}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before, err := json.Marshal(tc.body)
			if err != nil {
				t.Fatalf("marshal input: %v", err)
			}
			req, err := ExtractRequirements(tc.proto, tc.body)
			if err != nil {
				t.Fatalf("ExtractRequirements: %v", err)
			}
			after, err := json.Marshal(tc.body)
			if err != nil {
				t.Fatalf("re-marshal input: %v", err)
			}
			if string(before) != string(after) {
				t.Fatalf("body mutated: before=%s after=%s", before, after)
			}
			if req.ImageCount != tc.wantCount {
				t.Fatalf("ImageCount = %d, want %d (MIMEs=%v)", req.ImageCount, tc.wantCount, req.ImageMIMEs)
			}
			if req.HasImages != (tc.wantCount > 0) {
				t.Fatalf("HasImages = %v, want %v", req.HasImages, tc.wantCount > 0)
			}
			if !reflect.DeepEqual(req.ImageMIMEs, tc.wantMIMEs) {
				t.Fatalf("ImageMIMEs = %v, want %v", req.ImageMIMEs, tc.wantMIMEs)
			}
			for _, mime := range req.ImageMIMEs {
				if strings.Contains(mime, "://") || strings.Contains(mime, "base64") || strings.Contains(mime, "data:") {
					t.Fatalf("URL or payload leaked into MIMEs: %q", mime)
				}
			}
		})
	}
}

func TestContentRequirementsCyclicContentDoesNotRecurseForever(t *testing.T) {
	block := map[string]any{"type": "image_url", "image_url": "data:image/png;base64,AA"}
	messages := []any{}
	body := map[string]any{"messages": messages}
	block["content"] = messages
	messages = append(messages, block)
	body["messages"] = messages

	req, err := ExtractRequirements(domain.OpenAIChat, body)
	if err != nil {
		t.Fatalf("ExtractRequirements: %v", err)
	}
	if !req.HasImages || req.ImageCount < 1 {
		t.Fatalf("expected at least one image before depth cap, got %+v", req)
	}
}

func TestContentRequirementsDefaultNone(t *testing.T) {
	for _, proto := range domain.Protocols() {
		for _, body := range []map[string]any{
			nil,
			{},
			{"messages": []any{map[string]any{"role": "user", "content": "hi"}}},
			{"input": "hello"},
		} {
			req, err := ExtractRequirements(proto, body)
			if err != nil {
				t.Fatalf("%s ExtractRequirements: %v", proto, err)
			}
			if req.EffortKind != selection.EffortKindNone || req.EffortName != "" || req.HasImages ||
				req.ImageCount != 0 || req.Extension || req.BudgetTokens != nil || req.LevelIndex != nil {
				t.Fatalf("%s default requirements = %+v, want EffortKindNone only", proto, req)
			}
		}
	}
}

func TestContentRequirementsNativeEffort(t *testing.T) {
	budgetPtr := func(n int64) *int64 { return &n }
	cases := []struct {
		name  string
		proto domain.Protocol
		body  map[string]any
		kind  string
		level string
		bud   *int64
	}{
		{
			name:  "chat none maps to off",
			proto: domain.OpenAIChat,
			body:  map[string]any{"reasoning_effort": "none"},
			kind:  selection.EffortKindOff,
		},
		{
			name:  "chat NONE uppercase maps to off",
			proto: domain.OpenAIChat,
			body:  map[string]any{"reasoning_effort": " NONE "},
			kind:  selection.EffortKindOff,
		},
		{
			name:  "chat low distinct from off",
			proto: domain.OpenAIChat,
			body:  map[string]any{"reasoning_effort": "low"},
			kind:  selection.EffortKindLevel,
			level: "low",
		},
		{
			name:  "chat high trimmed",
			proto: domain.OpenAIChat,
			body:  map[string]any{"reasoning_effort": "  high  "},
			kind:  selection.EffortKindLevel,
			level: "high",
		},
		{
			name:  "chat empty effort ignored",
			proto: domain.OpenAIChat,
			body:  map[string]any{"reasoning_effort": "   "},
			kind:  selection.EffortKindNone,
		},
		{
			name:  "responses reasoning effort none",
			proto: domain.OpenAIResponses,
			body:  map[string]any{"reasoning": map[string]any{"effort": "none", "summary": "auto"}},
			kind:  selection.EffortKindOff,
		},
		{
			name:  "responses reasoning effort low",
			proto: domain.OpenAIResponses,
			body:  map[string]any{"reasoning": map[string]any{"effort": "low"}},
			kind:  selection.EffortKindLevel,
			level: "low",
		},
		{
			name:  "anthropic thinking disabled",
			proto: domain.Anthropic,
			body:  map[string]any{"thinking": map[string]any{"type": "disabled"}},
			kind:  selection.EffortKindOff,
		},
		{
			name:  "anthropic thinking between_tools",
			proto: domain.Anthropic,
			body:  map[string]any{"thinking": map[string]any{"type": "between_tools"}},
			kind:  selection.EffortKindOff,
		},
		{
			name:  "anthropic enabled without budget is enable_only",
			proto: domain.Anthropic,
			body:  map[string]any{"thinking": map[string]any{"type": "enabled"}},
			kind:  selection.EffortKindEnableOnly,
		},
		{
			name:  "anthropic enabled without budget uses output_config effort",
			proto: domain.Anthropic,
			body: map[string]any{
				"thinking":      map[string]any{"type": "enabled"},
				"output_config": map[string]any{"effort": "low"},
			},
			kind:  selection.EffortKindLevel,
			level: "low",
		},
		{
			name:  "anthropic enabled with budget uses budget over effort",
			proto: domain.Anthropic,
			body: map[string]any{
				"thinking":      map[string]any{"type": "enabled", "budget_tokens": json.Number("4096")},
				"output_config": map[string]any{"effort": "high"},
			},
			kind: selection.EffortKindBudget,
			bud:  budgetPtr(4096),
		},
		{
			name:  "anthropic adaptive with effort",
			proto: domain.Anthropic,
			body: map[string]any{
				"thinking":      map[string]any{"type": "adaptive"},
				"output_config": map[string]any{"effort": "medium"},
			},
			kind:  selection.EffortKindLevel,
			level: "medium",
		},
		{
			name:  "anthropic adaptive effort none is off",
			proto: domain.Anthropic,
			body: map[string]any{
				"thinking":      map[string]any{"type": "adaptive"},
				"output_config": map[string]any{"effort": "none"},
			},
			kind: selection.EffortKindOff,
		},
		{
			name:  "anthropic adaptive without effort is enable_only",
			proto: domain.Anthropic,
			body:  map[string]any{"thinking": map[string]any{"type": "adaptive"}},
			kind:  selection.EffortKindEnableOnly,
		},
		{
			name:  "anthropic standalone output_config effort",
			proto: domain.Anthropic,
			body:  map[string]any{"output_config": map[string]any{"effort": "high"}},
			kind:  selection.EffortKindLevel,
			level: "high",
		},
		{
			name:  "anthropic standalone output_config none is off",
			proto: domain.Anthropic,
			body:  map[string]any{"output_config": map[string]any{"effort": "none"}},
			kind:  selection.EffortKindOff,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := ExtractRequirements(tc.proto, tc.body)
			if err != nil {
				t.Fatalf("ExtractRequirements: %v", err)
			}
			if req.EffortKind != tc.kind || req.EffortName != tc.level || req.Extension {
				t.Fatalf("effort = (kind=%q name=%q ext=%v), want (kind=%q name=%q ext=false)",
					req.EffortKind, req.EffortName, req.Extension, tc.kind, tc.level)
			}
			if tc.bud == nil {
				if req.BudgetTokens != nil {
					t.Fatalf("BudgetTokens = %v, want nil", *req.BudgetTokens)
				}
			} else if req.BudgetTokens == nil || *req.BudgetTokens != *tc.bud {
				t.Fatalf("BudgetTokens = %v, want %d", req.BudgetTokens, *tc.bud)
			}
		})
	}
}

func TestContentRequirementsInvalidBudget(t *testing.T) {
	invalid := []any{
		0, -1, -1024,
		json.Number("0"), json.Number("-5"), json.Number("1024.5"),
		float64(0), float64(512.25),
		"1024", "abc", "", nil, true, []any{1024},
	}
	for _, budget := range invalid {
		body := map[string]any{
			"thinking": map[string]any{"type": "enabled", "budget_tokens": budget},
		}
		if _, err := ExtractRequirements(domain.Anthropic, body); err == nil {
			t.Fatalf("budget_tokens=%#v: expected error, got nil", budget)
		}
	}

	// Valid numeric representations of positive integers.
	for _, valid := range []any{1024, int64(2048), float64(3072), json.Number("4096")} {
		body := map[string]any{
			"thinking": map[string]any{"type": "enabled", "budget_tokens": valid},
		}
		req, err := ExtractRequirements(domain.Anthropic, body)
		if err != nil {
			t.Fatalf("budget_tokens=%#v: unexpected error %v", valid, err)
		}
		if req.EffortKind != selection.EffortKindBudget || req.BudgetTokens == nil || *req.BudgetTokens <= 0 {
			t.Fatalf("budget_tokens=%#v: unexpected requirements %+v", valid, req)
		}
	}

	// ParseRequirements decodes numbers as json.Number.
	req, err := ParseRequirements(domain.Anthropic, []byte(`{"thinking":{"type":"enabled","budget_tokens":2048}}`))
	if err != nil || req.EffortKind != selection.EffortKindBudget || req.BudgetTokens == nil || *req.BudgetTokens != 2048 {
		t.Fatalf("ParseRequirements budget = %+v, err=%v", req, err)
	}
}

func TestContentRequirementsExtensionsAndPriority(t *testing.T) {
	t.Run("reasoning_name wins over reasoning_level and native fields", func(t *testing.T) {
		req, err := ExtractRequirements(domain.OpenAIChat, map[string]any{
			"reasoning_name":   "  custom-high  ",
			"reasoning_level":  json.Number("2"),
			"reasoning_effort": "none",
			"reasoning":        map[string]any{"effort": "low"},
			"thinking":         map[string]any{"type": "disabled"},
		})
		if err != nil {
			t.Fatalf("ExtractRequirements: %v", err)
		}
		if req.EffortKind != selection.EffortKindLevel || req.EffortName != "custom-high" || !req.Extension || req.LevelIndex != nil {
			t.Fatalf("unexpected extension requirements: %+v", req)
		}
	})

	t.Run("valid reasoning_level ignored when reasoning_name set", func(t *testing.T) {
		for _, lvl := range []any{0, json.Number("3"), "4"} {
			req, err := ExtractRequirements(domain.Anthropic, map[string]any{
				"reasoning_name":  "low",
				"reasoning_level": lvl,
			})
			if err != nil {
				t.Fatalf("level %#v: %v", lvl, err)
			}
			if req.EffortKind != selection.EffortKindLevel || req.EffortName != "low" || !req.Extension || req.LevelIndex != nil {
				t.Fatalf("level %#v: unexpected requirements %+v", lvl, req)
			}
		}
	})

	t.Run("reasoning_level alone sets level_index", func(t *testing.T) {
		cases := []struct {
			in   any
			want int
		}{
			{0, 0},
			{json.Number("0"), 0},
			{json.Number("5"), 5},
			{"7", 7},
			{" 8 ", 8},
			{float64(3), 3},
		}
		for _, tc := range cases {
			req, err := ExtractRequirements(domain.OpenAIResponses, map[string]any{"reasoning_level": tc.in})
			if err != nil {
				t.Fatalf("level %#v: %v", tc.in, err)
			}
			if req.EffortKind != selection.EffortKindLevelIndex || !req.Extension || req.LevelIndex == nil || *req.LevelIndex != tc.want {
				t.Fatalf("level %#v: unexpected requirements %+v", tc.in, req)
			}
		}
	})

	t.Run("images and extension both extracted", func(t *testing.T) {
		req, err := ExtractRequirements(domain.OpenAIChat, map[string]any{
			"reasoning_name": "low",
			"messages": []any{
				map[string]any{"content": []any{map[string]any{"type": "image_url", "image_url": "data:image/png;base64,AA"}}},
			},
		})
		if err != nil || !req.HasImages || req.ImageCount != 1 || req.EffortKind != selection.EffortKindLevel || !req.Extension {
			t.Fatalf("requirements = %+v, err=%v", req, err)
		}
	})

	t.Run("invalid reasoning_name errors", func(t *testing.T) {
		for _, bad := range []any{"", "   ", "\t\n", nil, 12, true} {
			if _, err := ExtractRequirements(domain.OpenAIChat, map[string]any{"reasoning_name": bad}); err == nil {
				t.Fatalf("reasoning_name=%#v: expected error", bad)
			}
		}
	})

	t.Run("invalid reasoning_level errors even with reasoning_name", func(t *testing.T) {
		invalid := []any{
			-1, json.Number("-1"), "-1",
			1.5, json.Number("1.5"), "1.5", float64(2.25),
			"abc", "", "  ", "1e2", true, nil, []any{1},
		}
		for _, bad := range invalid {
			if _, err := ExtractRequirements(domain.OpenAIChat, map[string]any{"reasoning_level": bad}); err == nil {
				t.Fatalf("reasoning_level=%#v: expected error", bad)
			}
			if _, err := ExtractRequirements(domain.OpenAIChat, map[string]any{
				"reasoning_name":  "high",
				"reasoning_level": bad,
			}); err == nil {
				t.Fatalf("reasoning_level=%#v with reasoning_name: expected error", bad)
			}
		}
	})
}

func TestParseRequirementsStrictSingleObject(t *testing.T) {
	valid := []string{
		`{}`,
		`{"reasoning_name":"low"}` + "\n\t  ",
		`{"reasoning_level":2}`,
	}
	for _, raw := range valid {
		if _, err := ParseRequirements(domain.OpenAIChat, []byte(raw)); err != nil {
			t.Fatalf("ParseRequirements(%q) unexpected error: %v", raw, err)
		}
	}

	invalid := []string{
		``,
		`   `,
		`null`,
		`[]`,
		`[1,2]`,
		`"string"`,
		`123`,
		`true`,
		`{"a":1} {"b":2}`,
		`{"reasoning_level":1} {"reasoning_level":2}`,
		`{"a":1} null`,
		`{"a":1} 42`,
		`{"a":1} true`,
		`{"a":1} trailing`,
		`{"a":1} {`,
		`{"a":`,
		`{"reasoning_level":-1}`,
		`{"reasoning_name":" "}`,
	}
	for _, raw := range invalid {
		if _, err := ParseRequirements(domain.OpenAIChat, []byte(raw)); err == nil {
			t.Fatalf("ParseRequirements(%q): expected error, got nil", raw)
		}
	}
}
