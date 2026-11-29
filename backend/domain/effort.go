package domain

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/effort"
)

// EffortEntry is the public name-to-upstream-value reasoning mapping row.
type EffortEntry = effort.Entry

// NormalizeUpstreamEffort validates and detaches the complete effort write.
// Omitted legacy fields normalize to an explicitly empty, disabled configuration.
func NormalizeUpstreamEffort(input UpstreamInput) (UpstreamInput, error) {
	effortIn := strings.TrimSpace(input.EffortIn)
	if !validPublicFormat(effortIn, effort.ValidEntryFormat) {
		return UpstreamInput{}, apperr.Field(apperr.InvalidRequest, "effort_in",
			"effort_in must be one of: auto, openai_chat, openai_responses, anthropic_effort, anthropic_budget, anthropic_adaptive, anthropic_off")
	}
	format := strings.TrimSpace(input.EffortFormat)
	if !validPublicFormat(format, effort.ValidFormat) {
		return UpstreamInput{}, apperr.Field(apperr.InvalidRequest, "effort_format",
			"effort_format must be one of: auto, openai_chat, openai_responses, anthropic_effort, anthropic_budget, anthropic_adaptive, anthropic_off, gemini_level, gemini_budget")
	}
	off := strings.TrimSpace(input.EffortOff)
	if !effort.ValidOff(off) {
		return UpstreamInput{}, apperr.Field(apperr.InvalidRequest, "effort_off",
			"effort_off must be one of: disabled, between_tools, omit")
	}

	entries := append([]EffortEntry{}, input.Efforts...)
	raw, err := json.Marshal(entries)
	if err != nil {
		return UpstreamInput{}, apperr.Field(apperr.InvalidRequest, "efforts", "efforts must be an array of {name,value} entries")
	}
	pairs, err := effort.Effective(raw, nil, effortIn)
	if err != nil {
		return UpstreamInput{}, apperr.Field(apperr.InvalidRequest, "efforts", apperr.From(err).Message)
	}
	if err := validateEffortPairs(pairs, effortIn, format); err != nil {
		return UpstreamInput{}, err
	}

	budgets := cloneBudgets(input.EffortBudgets)
	for name, value := range budgets {
		if value <= 0 {
			return UpstreamInput{}, apperr.Field(apperr.InvalidRequest, "effort_budgets",
				fmt.Sprintf("effort_budgets[%q] must be positive", name))
		}
	}
	input.Efforts = append([]EffortEntry{}, pairs...)
	input.EffortFormat = format
	input.EffortIn = effortIn
	input.EffortOff = off
	input.EffortBudgets = budgets
	return input, nil
}

// Relay has no legacy effort-format values: only the public JSON vocabulary is
// accepted, while effort.NormalizeFormat remains available to copied internals.
func validPublicFormat(format string, valid func(string) bool) bool {
	return format == effort.NormalizeFormat(format) && valid(format)
}

func validateEffortPairs(list []EffortEntry, effortIn, format string) error {
	if format == effort.FormatAnthropicOff && len(list) > 0 {
		return apperr.Field(apperr.InvalidRequest, "efforts",
			"effort_format anthropic_off requires efforts to be an empty array")
	}
	inVocab, outVocab := effort.LevelsFor(effortIn), effort.LevelsFor(format)
	for _, entry := range list {
		if effortIn == effort.FormatAnthropicBudget {
			if !positiveInt(entry.Name) {
				return apperr.Field(apperr.InvalidRequest, "efforts", fmt.Sprintf(
					"effort entry name %q must be a positive integer budget threshold (effort_in anthropic_budget)", entry.Name))
			}
		} else if inVocab != nil && !inVocabulary(inVocab, entry.Name) {
			return apperr.Field(apperr.InvalidRequest, "efforts", fmt.Sprintf(
				"effort entry name %q must be one of %s (effort_in %s)", entry.Name, strings.Join(inVocab, ", "), effortIn))
		}
		if format == effort.FormatAnthropicBudget || format == effort.FormatGeminiBudget {
			if !positiveInt(entry.Value) && !strings.EqualFold(entry.Value, "none") {
				return apperr.Field(apperr.InvalidRequest, "efforts", fmt.Sprintf(
					"effort entry value %q must be a positive integer budget or none (effort_format %s)", entry.Value, format))
			}
		} else if outVocab != nil && !inVocabulary(outVocab, entry.Value) {
			return apperr.Field(apperr.InvalidRequest, "efforts", fmt.Sprintf(
				"effort entry value %q must be one of %s (effort_format %s)", entry.Value, strings.Join(outVocab, ", "), format))
		}
	}
	return nil
}

func positiveInt(value string) bool {
	number, err := strconv.Atoi(strings.TrimSpace(value))
	return err == nil && number > 0
}

func inVocabulary(vocabulary []string, value string) bool {
	for _, item := range vocabulary {
		if strings.EqualFold(item, strings.TrimSpace(value)) {
			return true
		}
	}
	return false
}

func cloneBudgets(budgets map[string]int) map[string]int {
	cloned := make(map[string]int, len(budgets))
	for name, value := range budgets {
		cloned[name] = value
	}
	return cloned
}
