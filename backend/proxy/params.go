package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/aceaura/model-surge-relay/backend/capability"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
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
// reasoning_level and reasoning_name are Relay-only and consumed whether conversion is on or off.
func ApplyUpstreamBody(raw []byte, upstream domain.Upstream) ([]byte, error) {
	if len(upstream.Defaults) == 0 && len(upstream.Overrides) == 0 && len(upstream.Strip) == 0 && !upstream.EffortEnabled {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			// Preserve the legacy no-configuration behavior, including validation
			// ownership by the protocol adapter.
			return raw, nil
		}
		if _, hasLevel := fields["reasoning_level"]; !hasLevel {
			if _, hasName := fields["reasoning_name"]; !hasName {
				return raw, nil
			}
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
	body = capability.MergeDefaults(body, defaults)
	if upstream != nil {
		req, err := protocol.ExtractRequirements(upstream.Protocol, body)
		if err != nil {
			return nil, err
		}
		plan := capability.Plan(*upstream, req, body)
		body = capability.ApplyPlan(*upstream, body, plan)
	}
	mergeOverrides(body, overrides)
	delete(body, "reasoning_level")
	delete(body, "reasoning_name")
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
