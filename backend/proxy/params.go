package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// ApplyParams applies root-key defaults and overrides, then removes dot paths.
// With no configured parameters, the rewritten body is returned byte-for-byte.
func ApplyParams(raw []byte, defaults, overrides map[string]any, strip []string) ([]byte, error) {
	if len(defaults) == 0 && len(overrides) == 0 && len(strip) == 0 {
		return raw, nil
	}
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

	for key, value := range defaults {
		if _, exists := body[key]; !exists {
			body[key] = value
		}
	}
	for key, value := range overrides {
		body[key] = value
	}
	for _, path := range paths {
		deletePath(body, path)
	}
	return json.Marshal(body)
}

func deletePath(body map[string]any, path []string) {
	current := body
	for _, segment := range path[:len(path)-1] {
		nested, ok := current[segment].(map[string]any)
		if !ok {
			return
		}
		current = nested
	}
	delete(current, path[len(path)-1])
}
