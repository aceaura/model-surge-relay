// Package capability provides pure reasoning/vision capability planning and
// static capability aggregation shared by preflight, routing and proxy writes.
package capability

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/effort"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

type Status string

const (
	StatusOK          Status = "ok"
	StatusUnsupported Status = "unsupported"
	StatusUnknown     Status = "unknown"
)

// Write modes returned in PlanResult.Mode.
const (
	ModeNone        = "none"
	ModePassthrough = "passthrough"
	ModeValue       = "value"
	ModeOff         = "off"
	ModeBudget      = "budget"
	ModeEnable      = "enable"
)

type PlanResult struct {
	Status        Status
	Dimension     string
	Mode          string
	Value         string
	Format        string
	EffectiveInfo string
	Adjusted      bool
}

// CloneBodyForPlan returns a detached deep copy of a JSON object body.
func CloneBodyForPlan(body map[string]any) map[string]any {
	return cloneMap(body)
}

// Plan is a pure function: it never mutates body or upstream and decides both
// whether the candidate satisfies req and how ApplyPlan must write the body.
func Plan(u domain.Upstream, req selection.RequestRequirements, body map[string]any) PlanResult {
	if req.HasImages {
		switch u.Capabilities.Vision {
		case domain.TriSupported:
			// Vision requirement satisfied.
		case domain.TriUnsupported:
			return failPlan(StatusUnsupported, "vision")
		default:
			return failPlan(StatusUnknown, "vision")
		}
	}

	switch req.EffortKind {
	case "", selection.EffortKindNone:
		return PlanResult{Status: StatusOK, Mode: ModeNone}

	case selection.EffortKindLevel:
		if req.Extension {
			return planExplicitLevel(u, req.EffortName)
		}
		return planNativeLevel(u, req, body)

	case selection.EffortKindOff:
		if !req.Extension && !u.EffortEnabled {
			// External native off with conversion disabled stays untouched.
			switch u.Capabilities.Reasoning.SupportsOff {
			case domain.TriSupported:
				return PlanResult{Status: StatusOK, Mode: ModePassthrough, Value: "none", EffectiveInfo: "off"}
			case domain.TriUnsupported:
				return failPlan(StatusUnsupported, "effort")
			default:
				return failPlan(StatusUnknown, "effort")
			}
		}
		return planOff(u)

	case selection.EffortKindEnableOnly:
		return planEnableOnly(u, req, body)

	case selection.EffortKindBudget:
		return planBudget(u, req, body)

	case selection.EffortKindLevelIndex:
		return planLevelIndex(u, req)

	default:
		return failPlan(StatusUnsupported, "effort")
	}
}

// ApplyPlan applies a previously computed Plan onto a writable body and returns
// that same map. Mode none/passthrough leave native reasoning fields untouched.
func ApplyPlan(u domain.Upstream, body map[string]any, plan PlanResult) map[string]any {
	if body == nil {
		body = map[string]any{}
	}
	switch plan.Mode {
	case ModeNone, ModePassthrough:
		return body
	case ModeValue, ModeOff, ModeBudget:
		effort.StripAll(body)
		effort.Write(plan.Format, string(u.Protocol), body, plan.Value, u.EffortOff,
			u.EffortBudgets, effort.BodyMaxTokens(string(u.Protocol), body))
		return body
	case ModeEnable:
		effort.StripAll(body)
		thinking, ok := body["thinking"].(map[string]any)
		if !ok || thinking == nil {
			thinking = map[string]any{}
		}
		thinking["type"] = "adaptive"
		body["thinking"] = thinking
		return body
	default:
		return body
	}
}

func failPlan(status Status, dimension string) PlanResult {
	return PlanResult{Status: status, Dimension: dimension}
}

func planExplicitLevel(u domain.Upstream, rawName string) PlanResult {
	name := strings.TrimSpace(rawName)
	value, found := "", false
	if name != "" {
		for _, entry := range u.Efforts {
			if entry.Name == name {
				value, found = entry.Value, true
				break
			}
		}
		if !found && u.Capabilities.Reasoning.LevelsKnown && containsString(u.Capabilities.Reasoning.Levels, name) {
			value, found = name, true
		}
	}
	if !found {
		if len(u.Efforts) == 0 && !u.Capabilities.Reasoning.LevelsKnown {
			return failPlan(StatusUnknown, "effort")
		}
		return failPlan(StatusUnsupported, "effort")
	}
	if isNoneValue(value) {
		return planOff(u)
	}
	return planValue(u, value)
}

func planNativeLevel(u domain.Upstream, req selection.RequestRequirements, body map[string]any) PlanResult {
	if !u.EffortEnabled {
		return nativeLevelPassthrough(u, strings.TrimSpace(req.EffortName))
	}
	input, hit := "", false
	if u.EffortIn != "" {
		input, hit = effort.Read(u.EffortIn, body, u.Efforts, u.EffortBudgets)
	}
	if !hit {
		return nativeLevelPassthrough(u, strings.TrimSpace(req.EffortName))
	}
	in := strings.TrimSpace(input)
	value, matched := "", false
	for _, entry := range u.Efforts {
		if entry.Name == in {
			value, matched = entry.Value, true
			break
		}
	}
	if !matched {
		if len(u.Efforts) == 0 {
			return failPlan(StatusUnsupported, "effort")
		}
		value, _ = effort.Coerce(in, u.Efforts)
	}
	if isNoneValue(value) {
		return planOff(u)
	}
	return planValue(u, value)
}

func nativeLevelPassthrough(u domain.Upstream, name string) PlanResult {
	r := u.Capabilities.Reasoning
	if !r.LevelsKnown {
		return failPlan(StatusUnknown, "effort")
	}
	if r.Support == domain.TriUnsupported || !containsString(r.Levels, name) {
		return failPlan(StatusUnsupported, "effort")
	}
	return PlanResult{Status: StatusOK, Mode: ModePassthrough, Value: name, EffectiveInfo: "value:" + name}
}

func planValue(u domain.Upstream, value string) PlanResult {
	// anthropic_off always writes a thinking-off shape and cannot express a level.
	if effort.NormalizeFormat(u.EffortFormat) == effort.FormatAnthropicOff {
		return failPlan(StatusUnsupported, "effort")
	}
	return PlanResult{
		Status:        StatusOK,
		Mode:          ModeValue,
		Value:         value,
		Format:        u.EffortFormat,
		EffectiveInfo: "value:" + value,
	}
}

func planOff(u domain.Upstream) PlanResult {
	switch u.Capabilities.Reasoning.SupportsOff {
	case domain.TriSupported:
	default:
		if u.Capabilities.Reasoning.SupportsOff == domain.TriUnsupported {
			return failPlan(StatusUnsupported, "effort")
		}
		return failPlan(StatusUnknown, "effort")
	}
	if !canWriteOff(u) {
		return failPlan(StatusUnsupported, "effort")
	}
	return PlanResult{
		Status:        StatusOK,
		Mode:          ModeOff,
		Value:         "none",
		Format:        u.EffortFormat,
		EffectiveInfo: "off",
	}
}

func canWriteOff(u domain.Upstream) bool {
	if u.EffortOff == effort.OffOmit {
		return false
	}
	norm := effort.NormalizeFormat(u.EffortFormat)
	switch norm {
	case effort.FormatGeminiLevel, effort.FormatGeminiBudget:
		// Gemini Write is a no-op for value none; never pretend it closed thinking.
		return false
	case effort.FormatOpenAIChat, effort.FormatOpenAIResponses,
		effort.FormatAnthropicEffort, effort.FormatAnthropicBudget,
		effort.FormatAnthropicAdaptive, effort.FormatAnthropicOff:
		return true
	}
	if isAutoFormat(norm) {
		// FormatAuto delegates to effort.Apply / writeOff on the upstream protocol.
		return u.Protocol == domain.Anthropic || u.Protocol == domain.OpenAIChat || u.Protocol == domain.OpenAIResponses
	}
	return false
}

func isAutoFormat(norm string) bool {
	return norm == effort.FormatAuto || norm == "auto"
}

func planEnableOnly(u domain.Upstream, req selection.RequestRequirements, body map[string]any) PlanResult {
	if !u.EffortEnabled && !req.Extension {
		switch u.Capabilities.Reasoning.Support {
		case domain.TriUnsupported:
			return failPlan(StatusUnsupported, "effort")
		case domain.TriSupported:
		default:
			return failPlan(StatusUnknown, "effort")
		}
		if body == nil || hasNativeReasoningField(body) {
			return PlanResult{Status: StatusOK, Mode: ModePassthrough, EffectiveInfo: "enable"}
		}
		return failPlan(StatusUnsupported, "effort")
	}

	switch u.Capabilities.Reasoning.Support {
	case domain.TriUnsupported:
		return failPlan(StatusUnsupported, "effort")
	case domain.TriSupported:
	default:
		return failPlan(StatusUnknown, "effort")
	}

	norm := effort.NormalizeFormat(u.EffortFormat)
	if norm == effort.FormatAnthropicAdaptive || (isAutoFormat(norm) && u.Protocol == domain.Anthropic) {
		return PlanResult{Status: StatusOK, Mode: ModeEnable, Format: u.EffortFormat, EffectiveInfo: "enable"}
	}
	// No lossless "enabled without strength" representation in other formats;
	// never fabricate high or a default budget.
	return failPlan(StatusUnsupported, "effort")
}

func hasNativeReasoningField(body map[string]any) bool {
	if thinking, ok := body["thinking"].(map[string]any); ok && thinking != nil {
		return true
	}
	if reasoning, ok := body["reasoning"].(map[string]any); ok && reasoning != nil {
		return true
	}
	if raw, ok := body["reasoning_effort"].(string); ok && strings.TrimSpace(raw) != "" {
		return true
	}
	if output, ok := body["output_config"].(map[string]any); ok {
		if raw, ok := output["effort"].(string); ok && strings.TrimSpace(raw) != "" {
			return true
		}
	}
	return false
}

func planBudget(u domain.Upstream, req selection.RequestRequirements, body map[string]any) PlanResult {
	if !req.Extension && !u.EffortEnabled {
		info := "budget"
		if req.BudgetTokens != nil {
			info = "budget:" + strconv.FormatInt(*req.BudgetTokens, 10)
		}
		switch u.Capabilities.Reasoning.SupportsBudget {
		case domain.TriSupported:
			return PlanResult{Status: StatusOK, Mode: ModePassthrough, EffectiveInfo: info}
		case domain.TriUnsupported:
			return failPlan(StatusUnsupported, "effort")
		default:
			return failPlan(StatusUnknown, "effort")
		}
	}

	// ModeBudget's numeric Value is only a budget in budget output formats; other
	// formats would write the number as an effort level (e.g. output_config.effort="1024").
	switch effort.NormalizeFormat(u.EffortFormat) {
	case effort.FormatAnthropicBudget, effort.FormatGeminiBudget:
	default:
		return failPlan(StatusUnsupported, "effort")
	}
	budget, ok := resolveExplicitBudget(u, req, body)
	if !ok || budget <= 0 {
		return failPlan(StatusUnsupported, "effort")
	}
	maxTokens := planMaxTokens(u, body)
	clamped := effort.ClampBudget(budget, maxTokens)
	adjusted := clamped != budget
	value := strconv.Itoa(clamped)
	return PlanResult{
		Status:        StatusOK,
		Mode:          ModeBudget,
		Value:         value,
		Format:        u.EffortFormat,
		EffectiveInfo: "budget:" + value,
		Adjusted:      adjusted,
	}
}

type budgetThreshold struct {
	index     int
	threshold int64
}

func numericThresholds(entries []domain.EffortEntry) []budgetThreshold {
	out := make([]budgetThreshold, 0, len(entries))
	for i, entry := range entries {
		if strings.EqualFold(strings.TrimSpace(entry.Name), "none") {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(entry.Name), 10, 64)
		if err == nil && n > 0 {
			out = append(out, budgetThreshold{index: i, threshold: n})
		}
	}
	return out
}

func resolveExplicitBudget(u domain.Upstream, req selection.RequestRequirements, body map[string]any) (int, bool) {
	inBudgetFormat := effort.NormalizeFormat(u.EffortIn) == effort.FormatAnthropicBudget
	hasTarget := req.BudgetTokens != nil && *req.BudgetTokens > 0

	if hasTarget {
		if thresholds := numericThresholds(u.Efforts); len(thresholds) > 0 &&
			(inBudgetFormat || strings.TrimSpace(req.EffortName) == "") {
			target := *req.BudgetTokens
			bestIdx, bestThreshold := -1, int64(-1)
			for _, item := range thresholds {
				if item.threshold <= target && item.threshold > bestThreshold {
					bestThreshold = item.threshold
					bestIdx = item.index
				}
			}
			if bestIdx < 0 {
				// Below the minimum declared threshold: unsupported, never round up.
				return 0, false
			}
			// Entry.Value is the upstream budget string; use it directly, never Coerce.
			return explicitBudgetValue(u, u.Efforts[bestIdx].Value)
		}
	}

	name := strings.TrimSpace(req.EffortName)
	if name == "" && u.EffortIn != "" && !inBudgetFormat {
		if readName, hit := effort.Read(u.EffortIn, body, u.Efforts, u.EffortBudgets); hit {
			name = strings.TrimSpace(readName)
		}
	}
	if name != "" {
		for _, entry := range u.Efforts {
			if entry.Name == name {
				if b, ok := explicitBudgetValue(u, entry.Value); ok {
					return b, true
				}
				break
			}
		}
		if b, ok := u.EffortBudgets[name]; ok && b > 0 {
			return b, true
		}
		return 0, false
	}

	if hasTarget {
		numName := strconv.FormatInt(*req.BudgetTokens, 10)
		for _, entry := range u.Efforts {
			if entry.Name == numName {
				if b, ok := explicitBudgetValue(u, entry.Value); ok {
					return b, true
				}
			}
		}
		if b, ok := u.EffortBudgets[numName]; ok && b > 0 {
			return b, true
		}
	}
	return 0, false
}

// explicitBudgetValue resolves only explicit numeric strings or explicit
// EffortBudgets entries. It intentionally never calls effort.BudgetOf (whose
// built-in table would invent a default budget such as 4000).
func explicitBudgetValue(u domain.Upstream, raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n, true
	}
	if v, ok := u.EffortBudgets[s]; ok && v > 0 {
		return v, true
	}
	return 0, false
}

func planMaxTokens(u domain.Upstream, body map[string]any) int {
	if body == nil {
		return 0
	}
	if n, ok := bodyInt(body["max_tokens"]); ok && n > 0 {
		return n
	}
	if n, ok := bodyInt(body["max_output_tokens"]); ok && n > 0 {
		return n
	}
	if generation, ok := body["generationConfig"].(map[string]any); ok {
		if n, ok := bodyInt(generation["maxOutputTokens"]); ok && n > 0 {
			return n
		}
	}
	return 0
}

func bodyInt(v any) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case int64:
		return int(t), int64(int(t)) == t
	case int32:
		return int(t), true
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) || math.Trunc(t) != t {
			return 0, false
		}
		n := int(t)
		return n, float64(n) == t
	case json.Number:
		if n, err := t.Int64(); err == nil {
			return int(n), int64(int(n)) == n
		}
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(t))
		return n, err == nil
	}
	return 0, false
}

func planLevelIndex(u domain.Upstream, req selection.RequestRequirements) PlanResult {
	if !req.Extension || req.LevelIndex == nil {
		return failPlan(StatusUnsupported, "effort")
	}
	k := *req.LevelIndex
	if k < 0 {
		return failPlan(StatusUnsupported, "effort")
	}
	value := ""
	if k == 0 {
		found := false
		for _, entry := range u.Efforts {
			if strings.EqualFold(strings.TrimSpace(entry.Name), "none") {
				value, found = entry.Value, true
				break
			}
		}
		if !found {
			return failPlan(StatusUnsupported, "effort")
		}
	} else {
		if k > len(u.Efforts) {
			return failPlan(StatusUnsupported, "effort")
		}
		value = u.Efforts[k-1].Value
	}
	if isNoneValue(value) {
		return planOff(u)
	}
	return planValue(u, value)
}

func isNoneValue(value string) bool {
	return strings.EqualFold(strings.TrimSpace(value), "none")
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}
