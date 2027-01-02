package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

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

// ensureStreamUsage 为 OpenAI chat 流式请求代为向上游索取 usage。客户端没写
// stream_options.include_usage 时上游默认不返回用量，网关只能按字节估算 token
// （SSE 框架字节也被算进去，短回复可虚高一个量级）。注入后上游多补的 usage-only
// 帧由 protocol.UsageFrameFilter 对客户端隐藏，客户端看到的字节流保持不变。
// 客户端显式设置过 include_usage、或分组 strip 明确移除 stream_options 时不注入。
func ensureStreamUsage(raw []byte, upstream domain.Upstream) ([]byte, bool) {
	for _, path := range upstream.Strip {
		if path == "stream_options" || strings.HasPrefix(path, "stream_options.") {
			return raw, false
		}
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return raw, false
	}
	var stream bool
	if err := json.Unmarshal(body["stream"], &stream); err != nil || !stream {
		return raw, false
	}
	options := map[string]json.RawMessage{}
	if existing, ok := body["stream_options"]; ok {
		if err := json.Unmarshal(existing, &options); err != nil || options == nil {
			// null 或非对象：不与客户端意图对抗。
			return raw, false
		}
		if _, set := options["include_usage"]; set {
			return raw, false
		}
	}
	options["include_usage"] = json.RawMessage("true")
	encoded, err := json.Marshal(options)
	if err != nil {
		return raw, false
	}
	body["stream_options"] = encoded
	out, err := json.Marshal(body)
	if err != nil {
		return raw, false
	}
	return out, true
}
