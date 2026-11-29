package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"strings"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

// UpstreamRouting is administrator-declared upstream metadata. In particular,
// tags such as quality_tier are declarations, not inferred quality assessments.
type UpstreamRouting = selection.Routing

// NormalizeUpstreamRouting validates and detaches routing metadata. Empty and
// duplicate compliance/capability entries are removed while first-seen order is
// retained. Pricing and quota zero values retain their distinct unknown and
// unlimited meanings respectively.
func NormalizeUpstreamRouting(routing UpstreamRouting) (UpstreamRouting, error) {
	raw, err := json.Marshal(routing)
	if err != nil {
		return UpstreamRouting{}, invalidRouting("routing must contain only JSON values")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return UpstreamRouting{}, invalidRouting("routing must be a JSON object")
	}
	if err := decoder.Decode(&value); !errors.Is(err, io.EOF) {
		return UpstreamRouting{}, invalidRouting("routing must contain one JSON object")
	}
	root, ok := value.(map[string]any)
	if !ok {
		return UpstreamRouting{}, invalidRouting("routing must be a JSON object")
	}
	for _, field := range []string{"pricing", "quota"} {
		if err := normalizeRoutingIntegers(root, field); err != nil {
			return UpstreamRouting{}, err
		}
	}
	for _, field := range []string{"compliance", "capabilities"} {
		if err := normalizeRoutingStrings(root, field); err != nil {
			return UpstreamRouting{}, err
		}
	}
	raw, err = json.Marshal(root)
	if err != nil {
		return UpstreamRouting{}, invalidRouting("routing must contain only JSON values")
	}
	var normalized UpstreamRouting
	if err := json.Unmarshal(raw, &normalized); err != nil {
		return UpstreamRouting{}, invalidRouting("routing has an invalid structure")
	}
	return normalized, nil
}

// ValidateUpstreamRouting is the shared write validation boundary.
func ValidateUpstreamRouting(routing UpstreamRouting) error {
	_, err := NormalizeUpstreamRouting(routing)
	return err
}

func cloneUpstreamRouting(routing UpstreamRouting) UpstreamRouting {
	cloned, err := NormalizeUpstreamRouting(routing)
	if err != nil {
		return UpstreamRouting{}
	}
	return cloned
}

func normalizeRoutingIntegers(root map[string]any, field string) error {
	value, exists := root[field]
	if !exists || value == nil {
		return nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return invalidRouting("routing." + field + " must be an object")
	}
	for name, item := range object {
		if field == "pricing" && name == "currency" {
			continue
		}
		number, ok := item.(json.Number)
		if !ok {
			return invalidRouting("routing." + field + "." + name + " must be a non-negative integer")
		}
		parsed, ok := new(big.Int).SetString(number.String(), 10)
		if !ok || parsed.Sign() < 0 {
			return invalidRouting("routing." + field + "." + name + " must be a non-negative integer")
		}
	}
	return nil
}

func normalizeRoutingStrings(root map[string]any, field string) error {
	value, exists := root[field]
	if !exists || value == nil {
		return nil
	}
	items, ok := value.([]any)
	if !ok {
		return invalidRouting("routing." + field + " must be an array of strings")
	}
	normalized := make([]any, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return invalidRouting("routing." + field + " must be an array of strings")
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if _, exists := seen[text]; exists {
			continue
		}
		seen[text] = struct{}{}
		normalized = append(normalized, text)
	}
	if len(normalized) == 0 {
		delete(root, field)
		return nil
	}
	root[field] = normalized
	return nil
}

func invalidRouting(message string) error {
	return apperr.Field(apperr.InvalidRequest, "routing", message)
}
