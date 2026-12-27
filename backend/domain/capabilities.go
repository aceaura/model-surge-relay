package domain

import (
	"fmt"
	"strings"
)

type TriState string

const (
	TriUnknown     TriState = "unknown"
	TriSupported   TriState = "supported"
	TriUnsupported TriState = "unsupported"
)

type Capabilities struct {
	Vision    TriState              `json:"vision"`
	Reasoning ReasoningCapabilities `json:"reasoning"`
}

type ReasoningCapabilities struct {
	Support        TriState `json:"support"`
	LevelsKnown    bool     `json:"levels_known"`
	Levels         []string `json:"levels"`
	SupportsOff    TriState `json:"supports_off"`
	SupportsBudget TriState `json:"supports_budget"`
}

func validTri(value TriState) bool {
	return value == TriUnknown || value == TriSupported || value == TriUnsupported
}

func NormalizeCapabilities(input Capabilities) (Capabilities, error) {
	out := input
	if out.Vision == "" {
		out.Vision = TriUnknown
	}
	if out.Reasoning.Support == "" {
		out.Reasoning.Support = TriUnknown
	}
	if out.Reasoning.SupportsOff == "" {
		out.Reasoning.SupportsOff = TriUnknown
	}
	if out.Reasoning.SupportsBudget == "" {
		out.Reasoning.SupportsBudget = TriUnknown
	}
	for _, value := range []TriState{out.Vision, out.Reasoning.Support, out.Reasoning.SupportsOff, out.Reasoning.SupportsBudget} {
		if !validTri(value) {
			return Capabilities{}, fmt.Errorf("capability tri-state must be unknown, supported or unsupported")
		}
	}
	if !out.Reasoning.LevelsKnown && len(out.Reasoning.Levels) > 0 {
		return Capabilities{}, fmt.Errorf("levels must be null when levels_known is false")
	}
	levels := []string{}
	seen := map[string]bool{}
	for _, level := range out.Reasoning.Levels {
		level = strings.TrimSpace(level)
		if level == "" {
			return Capabilities{}, fmt.Errorf("capability level must not be empty")
		}
		if !seen[level] {
			seen[level] = true
			levels = append(levels, level)
		}
	}
	if !out.Reasoning.LevelsKnown {
		out.Reasoning.Levels = nil
	} else {
		out.Reasoning.Levels = levels
	}
	return out, nil
}

func CloneCapabilities(input Capabilities) Capabilities {
	if input.Reasoning.Levels == nil {
		return input
	}
	input.Reasoning.Levels = append([]string{}, input.Reasoning.Levels...)
	return input
}
