package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/effort"
)

// ApplyParams applies recursive defaults and overrides, then removes dot paths.
// With no configured parameters, the body is returned byte-for-byte.
func ApplyParams(raw []byte, defaults, overrides map[string]any, strip []string) ([]byte, error) {
	if len(defaults) == 0 && len(overrides) == 0 && len(strip) == 0 {
		return raw, nil
	}
	return applyBody(raw, defaults, overrides, strip, nil)
}

// ApplyUpstreamBody applies the complete forwarding pipeline after model rewrite:
// recursive defaults, effort conversion, recursive overrides, then final strip.
// reasoning_level is Relay-only and is consumed whether conversion is on or off.
func ApplyUpstreamBody(raw []byte, upstream domain.Upstream) ([]byte, error) {
	if len(upstream.Defaults) == 0 && len(upstream.Overrides) == 0 && len(upstream.Strip) == 0 && !upstream.EffortEnabled {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			// Preserve the legacy no-configuration behavior, including validation
			// ownership by the protocol adapter.
			return raw, nil
		}
		if _, exists := fields["reasoning_level"]; !exists {
			return raw, nil
		}
	}
	return applyBody(raw, upstream.Defaults, upstream.Overrides, upstream.Strip, &upstream)
}

func applyBody(raw []byte, defaults, overrides map[string]any, strip []string, upstream *domain.Upstream) ([]byte, error) {
	paths, err := parseStripPaths(strip)
	if err != nil {
		return nil, err
	}
	body, err := decodeBody(raw)
	if err != nil {
		return nil, err
	}
	mergeDefaults(body, defaults)
	if upstream != nil {
		applyReasoningLevel(*upstream, body)
	}
	mergeOverrides(body, overrides)
	if upstream != nil {
		// The extension field is never a valid upstream override, even when an
		// administrator accidentally includes it in the override object.
		delete(body, "reasoning_level")
	}
	for _, path := range paths {
		deletePath(body, path)
	}
	return json.Marshal(body)
}

func decodeBody(raw []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var body map[string]any
	if err := decoder.Decode(&body); err != nil || body == nil {
		return nil, errors.New("request body must be a valid JSON object")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("request body must contain one JSON value")
	}
	return body, nil
}

func parseStripPaths(strip []string) ([][]string, error) {
	paths := make([][]string, len(strip))
	for i, path := range strip {
		if path == "" {
			return nil, errors.New("strip path must not be empty")
		}
		paths[i] = strings.Split(path, ".")
		for _, segment := range paths[i] {
			if segment == "" {
				return nil, errors.New("strip path segments must not be empty")
			}
		}
	}
	return paths, nil
}

// mergeDefaults recursively fills missing object keys. Existing request values,
// including null, arrays and scalars, always win over defaults.
func mergeDefaults(body, defaults map[string]any) {
	for key, value := range defaults {
		requestValue, exists := body[key]
		if !exists {
			body[key] = cloneJSONValue(value)
			continue
		}
		requestObject, requestIsObject := requestValue.(map[string]any)
		defaultObject, defaultIsObject := value.(map[string]any)
		if requestIsObject && defaultIsObject {
			mergeDefaults(requestObject, defaultObject)
		}
	}
}

// mergeOverrides recursively merges objects. Arrays and scalars are replaced as
// whole values, and all inserted configuration values are detached from cache.
func mergeOverrides(body, overrides map[string]any) {
	for key, value := range overrides {
		overrideObject, overrideIsObject := value.(map[string]any)
		requestObject, requestIsObject := body[key].(map[string]any)
		if overrideIsObject && requestIsObject {
			mergeOverrides(requestObject, overrideObject)
			continue
		}
		body[key] = cloneJSONValue(value)
	}
}

func cloneJSONValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		cloned := make(map[string]any, len(value))
		for key, item := range value {
			cloned[key] = cloneJSONValue(item)
		}
		return cloned
	case []any:
		cloned := make([]any, len(value))
		for index, item := range value {
			cloned[index] = cloneJSONValue(item)
		}
		return cloned
	default:
		return value
	}
}

// applyReasoningLevel mirrors the reference conversion pipeline. Explicit
// effort_in is read first, then reasoning_level is the fallback. Conversion is
// followed by StripAll and Write; overrides and strip still run afterwards.
func applyReasoningLevel(upstream domain.Upstream, body map[string]any) {
	if !upstream.EffortEnabled {
		delete(body, "reasoning_level")
		return
	}
	value, hit := "", false
	if upstream.EffortIn != "" {
		value, hit = effort.Read(upstream.EffortIn, body, upstream.Efforts, upstream.EffortBudgets)
	}
	level, hasLevel := reasoningLevel(body["reasoning_level"])
	delete(body, "reasoning_level")
	if !hit && hasLevel {
		value, hit = effort.LevelOf(upstream.Efforts, level)
		if !hit && len(upstream.Efforts) > 0 {
			if number, err := strconv.Atoi(level); err == nil && number >= len(upstream.Efforts) {
				value = upstream.Efforts[len(upstream.Efforts)-1].Value
				hit = true
			}
		}
	}
	if !hit {
		return
	}
	value, _ = effort.Coerce(value, upstream.Efforts)
	effort.StripAll(body)
	effort.Write(upstream.EffortFormat, string(upstream.Protocol), body, value,
		upstream.EffortOff, upstream.EffortBudgets, effort.BodyMaxTokens(string(upstream.Protocol), body))
}

// reasoningLevel accepts string and non-negative integer JSON forms. Invalid,
// fractional and negative values are still consumed but do not select a row.
func reasoningLevel(value any) (string, bool) {
	switch value := value.(type) {
	case string:
		text := strings.TrimSpace(value)
		return text, text != ""
	case json.Number:
		if integer, err := value.Int64(); err == nil {
			if integer >= 0 {
				return strconv.FormatInt(integer, 10), true
			}
			return "", false
		}
		if number, err := value.Float64(); err == nil {
			return reasoningLevel(number)
		}
	case float64:
		if value >= 0 && value <= math.MaxInt64 && value == math.Trunc(value) {
			return strconv.FormatInt(int64(value), 10), true
		}
	case int:
		if value >= 0 {
			return strconv.Itoa(value), true
		}
	case int64:
		if value >= 0 {
			return strconv.FormatInt(value, 10), true
		}
	}
	return "", false
}

func deletePath(body map[string]any, path []string) bool {
	if len(path) == 1 {
		if _, exists := body[path[0]]; !exists {
			return false
		}
		delete(body, path[0])
		return true
	}
	nested, ok := body[path[0]].(map[string]any)
	if !ok || !deletePath(nested, path[1:]) {
		return false
	}
	if len(nested) == 0 {
		delete(body, path[0])
	}
	return true
}
