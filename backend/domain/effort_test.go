package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/apperr"
)

func TestLegacyUpstreamEffortZeroValueNormalizesDisabled(t *testing.T) {
	input, err := NormalizeUpstreamEffort(UpstreamInput{})
	if err != nil {
		t.Fatal(err)
	}
	if input.Efforts == nil || len(input.Efforts) != 0 || input.EffortBudgets == nil || len(input.EffortBudgets) != 0 ||
		input.EffortFormat != "" || input.EffortIn != "" || input.EffortOff != "" || input.EffortEnabled {
		t.Fatalf("legacy effort defaults = %+v", input)
	}
	raw, err := json.Marshal((Upstream{}).Read())
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`"efforts":[]`, `"effort_format":""`, `"effort_in":""`,
		`"effort_off":""`, `"effort_budgets":{}`, `"effort_enabled":false`} {
		if !strings.Contains(string(raw), fragment) {
			t.Fatalf("legacy read JSON missing %s: %s", fragment, raw)
		}
	}
}

func TestNormalizeUpstreamEffortPairsAndBudgets(t *testing.T) {
	input, err := NormalizeUpstreamEffort(UpstreamInput{
		Efforts:  []EffortEntry{{Name: " low ", Value: " medium "}, {Name: "low", Value: "max"}, {Name: "", Value: "high"}},
		EffortIn: " openai_chat ", EffortFormat: " openai_responses ", EffortOff: " between_tools ",
		EffortBudgets: map[string]int{"medium": 5000}, EffortEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []EffortEntry{{Name: "low", Value: "medium"}, {Name: "high", Value: "high"}}
	if !reflect.DeepEqual(input.Efforts, want) || input.EffortIn != "openai_chat" || input.EffortFormat != "openai_responses" ||
		input.EffortOff != "between_tools" || input.EffortBudgets["medium"] != 5000 || !input.EffortEnabled {
		t.Fatalf("normalized effort input = %+v", input)
	}

	budget, err := NormalizeUpstreamEffort(UpstreamInput{
		EffortIn: "anthropic_budget", EffortFormat: "anthropic_budget",
		Efforts: []EffortEntry{{Name: "1024", Value: "2048"}, {Name: "4000", Value: "none"}},
	})
	if err != nil || len(budget.Efforts) != 2 {
		t.Fatalf("valid budget mapping rejected: %+v, %v", budget, err)
	}
}

func TestNormalizeUpstreamEffortValidation(t *testing.T) {
	valid := func() UpstreamInput {
		return UpstreamInput{Efforts: []EffortEntry{{Name: "low", Value: "medium"}}, EffortIn: "openai_chat", EffortFormat: "openai_responses"}
	}
	tests := []struct {
		name  string
		field string
		edit  func(*UpstreamInput)
	}{
		{name: "legacy output alias", field: "effort_format", edit: func(input *UpstreamInput) { input.EffortFormat = "responses" }},
		{name: "unknown output", field: "effort_format", edit: func(input *UpstreamInput) { input.EffortFormat = "unknown" }},
		{name: "gemini input", field: "effort_in", edit: func(input *UpstreamInput) { input.EffortIn = "gemini_level" }},
		{name: "unknown input", field: "effort_in", edit: func(input *UpstreamInput) { input.EffortIn = "unknown" }},
		{name: "off", field: "effort_off", edit: func(input *UpstreamInput) { input.EffortOff = "unknown" }},
		{name: "input vocabulary", field: "efforts", edit: func(input *UpstreamInput) { input.Efforts[0].Name = "ultra" }},
		{name: "output vocabulary", field: "efforts", edit: func(input *UpstreamInput) { input.Efforts[0].Value = "ultra" }},
		{name: "empty value", field: "efforts", edit: func(input *UpstreamInput) { input.Efforts[0].Value = " " }},
		{name: "budget input name", field: "efforts", edit: func(input *UpstreamInput) {
			input.EffortIn = "anthropic_budget"
			input.EffortFormat = "anthropic_budget"
			input.Efforts[0].Name = "low"
			input.Efforts[0].Value = "2048"
		}},
		{name: "budget output value", field: "efforts", edit: func(input *UpstreamInput) {
			input.EffortIn = "anthropic_budget"
			input.EffortFormat = "anthropic_budget"
			input.Efforts[0].Name = "1024"
			input.Efforts[0].Value = "0"
		}},
		{name: "off requires no rows", field: "efforts", edit: func(input *UpstreamInput) {
			input.EffortIn = ""
			input.EffortFormat = "anthropic_off"
		}},
		{name: "zero budget override", field: "effort_budgets", edit: func(input *UpstreamInput) { input.EffortBudgets = map[string]int{"low": 0} }},
		{name: "negative budget override", field: "effort_budgets", edit: func(input *UpstreamInput) { input.EffortBudgets = map[string]int{"low": -1} }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := valid()
			test.edit(&input)
			_, err := NormalizeUpstreamEffort(input)
			if err == nil {
				t.Fatal("invalid effort configuration accepted")
			}
			got := errorField(err)
			if got != test.field {
				t.Fatalf("error field = %q, want %q (error %v)", got, test.field, err)
			}
		})
	}
}

func errorField(err error) string {
	return apperr.From(err).Field
}
