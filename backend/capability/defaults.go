package capability

// MergeDefaults returns a deep-copied new map with defaults recursively filling
// missing keys. Existing request keys win, including explicit null values,
// arrays and scalars. Neither input map is mutated.
func MergeDefaults(body, defaults map[string]any) map[string]any {
	out := cloneMap(body)
	mergeMissing(out, defaults)
	return out
}

func mergeMissing(dst, defaults map[string]any) {
	for key, value := range defaults {
		requestValue, exists := dst[key]
		if !exists {
			dst[key] = cloneValue(value)
			continue
		}
		requestObject, requestIsObject := requestValue.(map[string]any)
		defaultObject, defaultIsObject := value.(map[string]any)
		if requestIsObject && defaultIsObject {
			mergeMissing(requestObject, defaultObject)
		}
	}
}

func cloneMap(input map[string]any) map[string]any {
	out := make(map[string]any, len(input))
	for key, value := range input {
		out[key] = cloneValue(value)
	}
	return out
}

func cloneValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return cloneMap(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneValue(item)
		}
		return out
	default:
		return value
	}
}
