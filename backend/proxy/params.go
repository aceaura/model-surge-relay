package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"github.com/aceaura/model-surge-relay/backend/capability"
	"github.com/aceaura/model-surge-relay/backend/domain"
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
	if _, err := capability.ParseStripPaths(strip); err != nil {
		return nil, err
	}
	body, err := decodeBody(raw)
	if err != nil {
		return nil, err
	}
	out, err := capability.ApplyBodyPipeline(body, defaults, overrides, strip, upstream)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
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
