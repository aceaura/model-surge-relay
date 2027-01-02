package protocol

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

var billingKeywords = []string{
	"insufficient_quota", "insufficient_balance", "insufficient credit",
	"billing_error", "payment_required", "credit balance is too low",
	"credit balance too low", "balance is too low", "you exceeded your current quota",
	"exceeded your current quota", "account balance", "billing quota",
	"余额不足", "额度不足", "账户余额不足", "欠费", "充值后继续",
}

// IsBillingText reports whether lower-cased error text indicates account
// balance/quota exhaustion rather than a short-lived RPM rate window.
func IsBillingText(lowerText string) bool {
	for _, kw := range billingKeywords {
		if strings.Contains(lowerText, kw) {
			return true
		}
	}
	return false
}

func textOf(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return strings.ToLower(v)
	}
	return ""
}

// InspectErrorObject extracts status, billing flag and failure flag from a parsed
// JSON object. errStatus is a semantic HTTP status for retry decisions (402/401/
// 403/408/429/529/503).
func InspectErrorObject(obj map[string]any) (isErr bool, errStatus int, billing bool) {
	if obj == nil {
		return false, 0, false
	}
	var parts []string
	errType := textOf(obj, "type")
	switch errType {
	case "error", "response.failed":
		isErr = true
	}
	codeStatus := 0
	noteCode := func(v any) {
		if codeStatus != 0 {
			return
		}
		if st := numericHTTPStatus(v); st != 0 {
			codeStatus = st
		}
	}
	collect := func(m map[string]any) {
		if m == nil {
			return
		}
		if v, exists := m["error"]; exists && v != nil {
			if em, ok := v.(map[string]any); ok {
				if len(em) > 0 {
					isErr = true
					noteCode(em["code"])
					parts = append(parts, textOf(em, "code"), textOf(em, "type"), textOf(em, "message"))
				}
			} else if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				isErr = true
				parts = append(parts, strings.ToLower(s))
			}
		}
		noteCode(m["code"])
		if status, ok := m["status"].(string); ok && strings.EqualFold(status, "failed") {
			isErr = true
		}
	}
	collect(obj)
	// Responses SSE response.failed envelopes nest status and error under "response".
	var rm map[string]any
	if nested, ok := obj["response"].(map[string]any); ok {
		rm = nested
		collect(rm)
	}
	if !isErr {
		return false, 0, false
	}
	parts = append(parts, textOf(obj, "code"), textOf(obj, "type"), textOf(obj, "message"))
	if rm != nil {
		parts = append(parts, textOf(rm, "code"), textOf(rm, "message"))
	}
	combined := strings.Join(parts, " ")
	billing = IsBillingText(combined)
	switch {
	case billing || codeStatus == 402:
		return true, 402, true
	case strings.Contains(combined, "rate_limit") || strings.Contains(combined, "rate limit") || strings.Contains(combined, "too many requests"):
		return true, 429, false
	case strings.Contains(combined, "overloaded"):
		return true, 529, false
	case strings.Contains(combined, "authentication") || strings.Contains(combined, "invalid_api_key") || strings.Contains(combined, "unauthorized"):
		return true, 401, false
	case strings.Contains(combined, "permission") || strings.Contains(combined, "forbidden"):
		return true, 403, false
	case strings.Contains(combined, "timeout"):
		return true, 408, false
	case codeStatus == 429:
		return true, 429, false
	case codeStatus >= 400 && codeStatus <= 599:
		return true, codeStatus, false
	case containsAny(combined,
		"context_length_exceeded", "maximum context length", "context window", "context length",
		"prompt is too long", "request_too_large", "request entity too large", "too many tokens",
		"invalid_request_error"):
		// Client prompt/parameter errors are semantic 400: callers must not cool
		// healthy upstream capacity for errors caused by the client's own input.
		return true, 400, false
	default:
		return true, 503, false
	}
}

// numericHTTPStatus extracts an explicit HTTP status code (400-599) from a numeric
// or numeric-string error code field; vendor business codes outside that range return 0.
func numericHTTPStatus(v any) int {
	switch x := v.(type) {
	case float64:
		if x == float64(int64(x)) && x >= 400 && x <= 599 {
			return int(x)
		}
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil && n >= 400 && n <= 599 {
			return n
		}
	}
	return 0
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// InspectErrorJSON inspects raw JSON bytes; non-JSON input returns isErr=false.
func InspectErrorJSON(raw []byte) (isErr bool, errStatus int, billing bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false, 0, false
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return false, 0, false
	}
	return InspectErrorObject(obj)
}

// ValidateNonStreamBody validates a 2xx non-stream response. Empty bodies and
// malformed/embedded-error JSON payloads are rejected as bad bodies; non-empty
// non-JSON text (e.g. text/plain) passes through unchanged.
func ValidateNonStreamBody(body []byte, contentType string) (valid bool, billing bool, errStatus int) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return false, false, 0
	}
	lowerCT := strings.ToLower(contentType)
	probe := trimmed
	if len(probe) > 32 {
		probe = probe[:32]
	}
	head := strings.ToLower(string(probe))
	// An HTML document (WAF challenge / reverse-proxy error interstitial) is never a
	// valid chat completion even when served with 200, text/plain or missing CT.
	if strings.Contains(lowerCT, "text/html") || strings.Contains(lowerCT, "application/xhtml") ||
		strings.HasPrefix(head, "<!doctype html") || strings.HasPrefix(head, "<html") {
		return false, false, 0
	}
	if !strings.Contains(lowerCT, "json") && trimmed[0] != '{' {
		return true, false, 0
	}
	if len(trimmed) < 2 || trimmed[0] != '{' {
		return false, false, 0
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || len(obj) == 0 {
		return false, false, 0
	}
	isErr, st, bill := InspectErrorObject(obj)
	if isErr {
		return false, bill, st
	}
	return true, false, 0
}
