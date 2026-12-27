package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/selection"
)

const (
	maxContentWalkDepth = 32
	maxContentInt       = int(^uint(0) >> 1)
	maxContentInt64     = int64(^uint64(0) >> 1)
)

var contentChildKeys = [...]string{"content", "parts", "output", "result"}

// ParseRequirements decodes exactly one JSON object (with UseNumber) and
// extracts its image and reasoning requirements.
func ParseRequirements(proto domain.Protocol, raw []byte) (selection.RequestRequirements, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var body map[string]any
	if err := decoder.Decode(&body); err != nil || body == nil {
		return selection.RequestRequirements{}, errors.New("request body must be a valid JSON object")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return selection.RequestRequirements{}, errors.New("request body must contain a single JSON object")
	}
	return ExtractRequirements(proto, body)
}

// ExtractRequirements reads image and reasoning requirements without mutating
// body or downloading any remote image URLs.
func ExtractRequirements(proto domain.Protocol, body map[string]any) (selection.RequestRequirements, error) {
	req := selection.RequestRequirements{EffortKind: selection.EffortKindNone}
	extractContentImages(proto, body, &req)

	rawLevel, hasLevel := body["reasoning_level"]
	level := 0
	if hasLevel {
		var ok bool
		level, ok = contentNonNegativeLevel(rawLevel)
		if !ok {
			return selection.RequestRequirements{}, errors.New("reasoning_level must be a non-negative integer")
		}
	}
	if rawName, hasName := body["reasoning_name"]; hasName {
		name, ok := rawName.(string)
		if !ok || strings.TrimSpace(name) == "" {
			return selection.RequestRequirements{}, errors.New("reasoning_name must be a non-empty string")
		}
		req.EffortKind = selection.EffortKindLevel
		req.EffortName = strings.TrimSpace(name)
		req.Extension = true
		return req, nil
	}
	if hasLevel {
		req.EffortKind = selection.EffortKindLevelIndex
		req.LevelIndex = &level
		req.Extension = true
		return req, nil
	}

	switch proto {
	case domain.OpenAIChat:
		if raw, ok := body["reasoning_effort"].(string); ok {
			applyContentEffortName(&req, raw)
		}
	case domain.OpenAIResponses:
		if reasoning, ok := body["reasoning"].(map[string]any); ok {
			if raw, ok := reasoning["effort"].(string); ok {
				applyContentEffortName(&req, raw)
			}
		}
	case domain.Anthropic:
		if err := applyAnthropicContentEffort(body, &req); err != nil {
			return selection.RequestRequirements{}, err
		}
	}
	return req, nil
}

func applyContentEffortName(req *selection.RequestRequirements, raw string) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return
	}
	if strings.EqualFold(name, "none") {
		req.EffortKind = selection.EffortKindOff
		req.EffortName = ""
		return
	}
	req.EffortKind = selection.EffortKindLevel
	req.EffortName = name
}

func applyAnthropicContentEffort(body map[string]any, req *selection.RequestRequirements) error {
	applyOutputEffort := func() bool {
		outputConfig, ok := body["output_config"].(map[string]any)
		if !ok {
			return false
		}
		raw, ok := outputConfig["effort"].(string)
		if !ok || strings.TrimSpace(raw) == "" {
			return false
		}
		applyContentEffortName(req, raw)
		return true
	}

	if thinking, ok := body["thinking"].(map[string]any); ok {
		typ, _ := thinking["type"].(string)
		switch strings.TrimSpace(typ) {
		case "disabled", "between_tools":
			req.EffortKind = selection.EffortKindOff
			return nil
		case "enabled":
			if rawBudget, exists := thinking["budget_tokens"]; exists {
				budget, ok := contentPositiveBudget(rawBudget)
				if !ok {
					return errors.New("thinking.budget_tokens must be a positive integer")
				}
				req.EffortKind = selection.EffortKindBudget
				req.BudgetTokens = &budget
				return nil
			}
			if applyOutputEffort() {
				return nil
			}
			req.EffortKind = selection.EffortKindEnableOnly
			return nil
		case "adaptive":
			if applyOutputEffort() {
				return nil
			}
			req.EffortKind = selection.EffortKindEnableOnly
			return nil
		}
	}
	applyOutputEffort()
	return nil
}

func extractContentImages(proto domain.Protocol, body map[string]any, req *selection.RequestRequirements) {
	var rootKey string
	switch proto {
	case domain.OpenAIChat, domain.Anthropic:
		rootKey = "messages"
	case domain.OpenAIResponses:
		rootKey = "input"
	default:
		return
	}
	root, ok := body[rootKey]
	if !ok {
		return
	}
	walkContentImages(root, proto, req, 0)
	req.HasImages = req.ImageCount > 0
}

func walkContentImages(value any, proto domain.Protocol, req *selection.RequestRequirements, depth int) {
	if depth > maxContentWalkDepth {
		return
	}
	switch node := value.(type) {
	case []any:
		for _, item := range node {
			walkContentImages(item, proto, req, depth+1)
		}
	case []map[string]any:
		for _, item := range node {
			walkContentImages(item, proto, req, depth+1)
		}
	case map[string]any:
		appendContentImage(proto, node, req)
		for _, key := range contentChildKeys {
			if child, ok := node[key]; ok {
				walkContentImages(child, proto, req, depth+1)
			}
		}
	}
}

func appendContentImage(proto domain.Protocol, node map[string]any, req *selection.RequestRequirements) {
	typ, _ := node["type"].(string)
	switch proto {
	case domain.OpenAIChat:
		if typ == "image_url" {
			req.ImageCount++
			req.ImageMIMEs = append(req.ImageMIMEs, openAIContentImageMIME(node))
		}
	case domain.OpenAIResponses:
		if typ == "input_image" {
			req.ImageCount++
			req.ImageMIMEs = append(req.ImageMIMEs, openAIContentImageMIME(node))
		}
	case domain.Anthropic:
		if typ == "image" {
			req.ImageCount++
			req.ImageMIMEs = append(req.ImageMIMEs, anthropicContentImageMIME(node))
		}
	}
}

func openAIContentImageMIME(block map[string]any) string {
	rawURL := ""
	switch value := block["image_url"].(type) {
	case map[string]any:
		rawURL, _ = value["url"].(string)
	case string:
		rawURL = value
	}
	rawURL = strings.TrimSpace(rawURL)
	if strings.HasPrefix(rawURL, "data:image/") {
		rest := rawURL[len("data:"):]
		end := strings.IndexByte(rest, ';')
		if end < 0 {
			end = strings.IndexByte(rest, ',')
		}
		if end < 0 {
			end = len(rest)
		}
		if mime := rest[:end]; mime != "" {
			return mime
		}
		return "unknown"
	}
	return "remote"
}

func anthropicContentImageMIME(block map[string]any) string {
	if source, ok := block["source"].(map[string]any); ok {
		if mediaType, ok := source["media_type"].(string); ok && strings.TrimSpace(mediaType) != "" {
			return strings.TrimSpace(mediaType)
		}
	}
	return "unknown"
}

func contentNonNegativeLevel(value any) (int, bool) {
	switch v := value.(type) {
	case json.Number:
		n, err := v.Int64()
		if err != nil || n < 0 || uint64(n) > uint64(maxContentInt) {
			return 0, false
		}
		return int(n), true
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 0, false
		}
		for i := 0; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return 0, false
			}
		}
		u, err := strconv.ParseUint(s, 10, 64)
		if err != nil || u > uint64(maxContentInt) {
			return 0, false
		}
		return int(u), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || math.Trunc(v) != v || v >= float64(maxContentInt) {
			return 0, false
		}
		return int(v), true
	case int:
		if v < 0 {
			return 0, false
		}
		return v, true
	case int64:
		if v < 0 || v > int64(maxContentInt) {
			return 0, false
		}
		return int(v), true
	case int32:
		if v < 0 {
			return 0, false
		}
		return int(v), true
	case uint:
		if uint64(v) > uint64(maxContentInt) {
			return 0, false
		}
		return int(v), true
	case uint64:
		if v > uint64(maxContentInt) {
			return 0, false
		}
		return int(v), true
	}
	return 0, false
}

func contentPositiveBudget(value any) (int64, bool) {
	var n int64
	switch v := value.(type) {
	case json.Number:
		parsed, err := v.Int64()
		if err != nil || parsed <= 0 {
			return 0, false
		}
		return parsed, true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || math.Trunc(v) != v || v >= float64(uint64(maxContentInt64)+1) {
			return 0, false
		}
		n = int64(v)
	case int:
		n = int64(v)
	case int64:
		n = v
	case int32:
		n = int64(v)
	case uint:
		if uint64(v) > uint64(maxContentInt64) {
			return 0, false
		}
		n = int64(v)
	case uint64:
		if v > uint64(maxContentInt64) {
			return 0, false
		}
		n = int64(v)
	default:
		return 0, false
	}
	return n, n > 0
}
