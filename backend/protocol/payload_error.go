package protocol

import (
	"bytes"
	"encoding/json"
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
	if v, exists := obj["error"]; exists && v != nil {
		if em, ok := v.(map[string]any); ok {
			if len(em) > 0 {
				isErr = true
				parts = append(parts, textOf(em, "code"), textOf(em, "type"), textOf(em, "message"))
			}
		} else if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			isErr = true
			parts = append(parts, strings.ToLower(s))
		}
	}
	if status, ok := obj["status"].(string); ok && strings.EqualFold(status, "failed") {
		isErr = true
	}
	if !isErr {
		return false, 0, false
	}
	parts = append(parts, textOf(obj, "code"), textOf(obj, "type"), textOf(obj, "message"))
	combined := strings.Join(parts, " ")
	billing = IsBillingText(combined)
	switch {
	case billing:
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
	default:
		return true, 503, false
	}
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
func ValidateNonStreamBody(body []byte, contentType string) (valid bool, billing bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return false, false
	}
	lowerCT := strings.ToLower(contentType)
	if !strings.Contains(lowerCT, "json") && trimmed[0] != '{' {
		return true, false
	}
	if len(trimmed) < 2 || trimmed[0] != '{' {
		return false, false
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil || len(obj) == 0 {
		return false, false
	}
	isErr, _, bill := InspectErrorObject(obj)
	if isErr {
		return false, bill
	}
	return true, false
}
