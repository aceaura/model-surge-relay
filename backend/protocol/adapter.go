// Package protocol implements the three native gateway wire protocols.
package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

type Adapter interface {
	Protocol() domain.Protocol
	Path() string
	ParseRequest(raw []byte) (model string, stream bool, err error)
	RewriteModel(raw []byte, nativeModel string) ([]byte, error)
	Endpoint(baseURL string) (string, error)
	ApplyAuth(header http.Header, upstream domain.Upstream) error
	WriteError(w http.ResponseWriter, status int, code, message string, param ...string)
	UsageFromJSON(raw []byte) domain.Usage
	NewStreamObserver() StreamObserver
	RetryAfter(header http.Header, now time.Time) *time.Time
}

type StreamObserver interface {
	Observe(chunk []byte)
	Finish()
	Usage() domain.Usage
	// StreamError reports whether an in-band SSE error/failed event was seen, its
	// inferred semantic HTTP status (402/401/403/408/429/529/503) and billing flag.
	StreamError() (failed bool, status int, billing bool)
	// Completed reports whether a protocol stream completion event was observed
	// as an actual SSE frame ([DONE], response.completed or message_stop).
	Completed() bool
}

type adapter struct {
	protocol domain.Protocol
	resource string
}

func For(p domain.Protocol) Adapter {
	switch p {
	case domain.OpenAIChat:
		return &openAIAdapter{adapter: adapter{protocol: p, resource: "chat/completions"}}
	case domain.OpenAIResponses:
		return &openAIAdapter{adapter: adapter{protocol: p, resource: "responses"}}
	case domain.Anthropic:
		return &anthropicAdapter{adapter: adapter{protocol: p, resource: "messages"}}
	default:
		return nil
	}
}

func (a adapter) Protocol() domain.Protocol { return a.protocol }
func (a adapter) Path() string              { return a.protocol.Path() }

func (a adapter) ParseRequest(raw []byte) (string, bool, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return "", false, errors.New("request body must be a valid JSON object")
	}
	modelRaw, ok := fields["model"]
	if !ok {
		return "", false, errors.New("model is required")
	}
	var model string
	if err := json.Unmarshal(modelRaw, &model); err != nil || strings.TrimSpace(model) == "" {
		return "", false, errors.New("model must be a non-empty string")
	}
	stream := false
	if streamRaw, ok := fields["stream"]; ok {
		if err := json.Unmarshal(streamRaw, &stream); err != nil || bytes.Equal(bytes.TrimSpace(streamRaw), []byte("null")) {
			return "", false, errors.New("stream must be a boolean")
		}
	}
	return model, stream, nil
}

func (a adapter) RewriteModel(raw []byte, nativeModel string) ([]byte, error) {
	if strings.TrimSpace(nativeModel) == "" {
		return nil, errors.New("native model is required")
	}
	fields, err := decodeObject(raw)
	if err != nil {
		return nil, errors.New("request body must be a valid JSON object")
	}
	if _, ok := fields["model"]; !ok {
		return nil, errors.New("model is required")
	}
	model, _ := json.Marshal(nativeModel)
	fields["model"] = model
	return json.Marshal(fields)
}

func decodeObject(raw []byte) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, errors.New("invalid JSON object")
	}
	return fields, nil
}

func (a adapter) Endpoint(baseURL string) (string, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("invalid upstream base URL")
	}
	// Users often paste the full endpoint URL; do not append it twice.
	if strings.HasSuffix(u.Path, "/v1/"+a.resource) {
		return baseURL, nil
	}
	if strings.HasSuffix(u.Path, "/v1") {
		return baseURL + "/" + a.resource, nil
	}
	return baseURL + "/v1/" + a.resource, nil
}

func clearInboundAuth(header http.Header) {
	header.Del("Authorization")
	header.Del("X-Api-Key")
}

func protectedHeader(name string) bool {
	switch strings.ToLower(name) {
	case "authorization", "x-api-key":
		return true
	default:
		return false
	}
}

func openAIErrorType(status int) string {
	switch {
	case status == http.StatusUnauthorized:
		return "authentication_error"
	case status == http.StatusForbidden:
		return "permission_error"
	case status == http.StatusNotFound:
		return "not_found_error"
	case status == http.StatusTooManyRequests:
		return "rate_limit_error"
	case status >= 500:
		return "api_error"
	default:
		return "invalid_request_error"
	}
}

func writeOpenAIError(w http.ResponseWriter, status int, code, message string, param ...string) {
	body := map[string]any{"code": code, "message": message, "type": openAIErrorType(status)}
	if len(param) > 0 && param[0] != "" {
		body["param"] = param[0]
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": body})
}

func retryAfter(header http.Header, now time.Time) *time.Time {
	for _, name := range []string{"retry-after-ms", "x-ms-retry-after-ms"} {
		if raw := strings.TrimSpace(header.Get(name)); raw != "" {
			if ms, err := strconv.ParseFloat(raw, 64); err == nil && ms >= 0 {
				value := now.Add(time.Duration(ms * float64(time.Millisecond)))
				return &value
			}
		}
	}
	if raw := header.Get("Retry-After"); raw != "" {
		if value := parseRetryValue(raw, now, true); value != nil {
			return value
		}
	}
	var earliest *time.Time
	for _, name := range []string{
		"anthropic-ratelimit-unified-reset", "anthropic-ratelimit-reset",
		"x-ratelimit-reset-requests", "x-ratelimit-reset", "x-ratelimit-reset-tokens",
	} {
		if raw := header.Get(name); raw != "" {
			if value := parseRetryValue(raw, now, false); value != nil && value.After(now) {
				if earliest == nil || value.Before(*earliest) {
					earliest = value
				}
			}
		}
	}
	return earliest
}

func parseRetryValue(raw string, now time.Time, retryAfter bool) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if seconds, err := strconvParseFloat(raw); err == nil {
		var value time.Time
		if !retryAfter && seconds > 1_000_000_000 {
			value = time.Unix(int64(seconds), 0).UTC()
		} else if seconds >= 0 {
			value = now.Add(time.Duration(seconds * float64(time.Second)))
		} else {
			return nil
		}
		return &value
	}
	if parsed, err := http.ParseTime(raw); err == nil {
		value := parsed.UTC()
		return &value
	}
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		value := parsed.UTC()
		return &value
	}
	if duration, err := time.ParseDuration(raw); err == nil && duration >= 0 {
		value := now.Add(duration)
		return &value
	}
	return nil
}

// Kept behind a tiny helper to make all numeric parsing consistent.
func strconvParseFloat(raw string) (float64, error) {
	return strconv.ParseFloat(raw, 64)
}
