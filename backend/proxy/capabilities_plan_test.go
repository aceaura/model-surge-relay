package proxy

import (
	"testing"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

func TestExplicitReasoningNameAcrossProtocolsAndSwitchStates(t *testing.T) {
	cases := []struct {
		proto  domain.Protocol
		format string
		body   string
		field  func(map[string]any) string
	}{
		{domain.OpenAIChat, "openai_chat", `{"messages":[]}`, func(m map[string]any) string { s, _ := m["reasoning_effort"].(string); return s }},
		{domain.OpenAIResponses, "openai_responses", `{"input":[]}`, func(m map[string]any) string {
			r, _ := m["reasoning"].(map[string]any)
			s, _ := r["effort"].(string)
			return s
		}},
		{domain.Anthropic, "anthropic_effort", `{"messages":[]}`, func(m map[string]any) string {
			o, _ := m["output_config"].(map[string]any)
			s, _ := o["effort"].(string)
			return s
		}},
	}
	for _, enabled := range []bool{false, true} {
		for _, tc := range cases {
			upstream := domain.Upstream{
				Protocol: tc.proto, EffortEnabled: enabled, EffortIn: tc.format, EffortFormat: tc.format,
				Efforts: []domain.EffortEntry{{Name: "low", Value: "medium"}, {Name: "medium", Value: "high"}},
			}
			got := decodeUpstreamBody(t, []byte(tc.body[:len(tc.body)-1]+`,"reasoning_name":"low"}`), upstream)
			if value := tc.field(got); value != "medium" {
				t.Fatalf("proto=%s enabled=%v got=%s want=medium body=%v", tc.proto, enabled, value, got)
			}
		}
	}
}

func TestIndexZeroRequiresNoneAndOffRejectsOmit(t *testing.T) {
	base := domain.Upstream{Protocol: domain.OpenAIChat, EffortEnabled: false, EffortFormat: "openai_chat", Efforts: []domain.EffortEntry{{Name: "low", Value: "low"}}}
	body := decodeUpstreamBody(t, []byte(`{"reasoning_level":0}`), base)
	if len(body) != 0 {
		t.Fatalf("missing none row must not invent effort: %v", body)
	}
	base.Efforts = append(base.Efforts, domain.EffortEntry{Name: "none", Value: "none"})
	base.EffortOff = "omit"
	body = decodeUpstreamBody(t, []byte(`{"reasoning_level":0}`), base)
	if body["reasoning_effort"] == "low" {
		t.Fatalf("off must never become low: %v", body)
	}
	base.EffortOff = ""
	base.Capabilities.Reasoning.SupportsOff = domain.TriSupported
	body = decodeUpstreamBody(t, []byte(`{"reasoning_level":0}`), base)
	if body["reasoning_effort"] != "none" {
		t.Fatalf("index 0 with none row = %v, want none", body)
	}
}
