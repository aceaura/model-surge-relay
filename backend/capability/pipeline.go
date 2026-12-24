package capability

import (
	"errors"
	"strings"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
)

// ApplyBodyPipeline runs the shared body mutation pipeline in exact order:
// recursive defaults -> effort planning (when upstream != nil) -> recursive
// overrides -> reasoning_level/reasoning_name deletion -> dot-path strip.
// All inserted values are deep-cloned; input maps are never mutated.
func ApplyBodyPipeline(body map[string]any, defaults, overrides map[string]any, strip []string, upstream *domain.Upstream) (map[string]any, error) {
	paths, err := ParseStripPaths(strip)
	if err != nil {
		return nil, err
	}
	out := MergeDefaults(body, defaults)
	if upstream != nil {
		req, err := protocol.ExtractRequirements(upstream.Protocol, out)
		if err != nil {
			return nil, err
		}
		plan := Plan(*upstream, req, out)
		out = ApplyPlan(*upstream, out, plan)
	}
	MergeOverrides(out, overrides)
	delete(out, "reasoning_level")
	delete(out, "reasoning_name")
	for _, path := range paths {
		DeletePath(out, path)
	}
	return out, nil
}

// ParseStripPaths validates and splits dot-separated strip paths.
func ParseStripPaths(strip []string) ([][]string, error) {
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

// MergeOverrides recursively merges override objects into body. Arrays and
// scalars are replaced as whole values, and inserted values are deep-cloned.
func MergeOverrides(body, overrides map[string]any) {
	for key, value := range overrides {
		overrideObject, overrideIsObject := value.(map[string]any)
		requestObject, requestIsObject := body[key].(map[string]any)
		if overrideIsObject && requestIsObject {
			MergeOverrides(requestObject, overrideObject)
			continue
		}
		body[key] = cloneValue(value)
	}
}

// CloneValue returns a deep copy of JSON-like maps, slices and scalar values.
func CloneValue(value any) any {
	return cloneValue(value)
}

// DeletePath removes the nested object field addressed by path, pruning emptied
// parent maps. It never traverses arrays and reports whether a key was removed.
func DeletePath(body map[string]any, path []string) bool {
	if len(path) == 0 {
		return false
	}
	if len(path) == 1 {
		if _, exists := body[path[0]]; !exists {
			return false
		}
		delete(body, path[0])
		return true
	}
	nested, ok := body[path[0]].(map[string]any)
	if !ok || !DeletePath(nested, path[1:]) {
		return false
	}
	if len(nested) == 0 {
		delete(body, path[0])
	}
	return true
}
