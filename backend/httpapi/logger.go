package httpapi

import (
	"fmt"
	"log/slog"
	"strconv"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

// SlogLogger consumes a deliberately secret-free gateway log DTO.
type SlogLogger struct {
	Log *slog.Logger
}

func (l SlogLogger) GatewayRequest(entry gateway.LogEntry) {
	logger := l.Log
	if logger == nil {
		logger = slog.Default()
	}
	durationMS := entry.Duration.Milliseconds()

	if entry.Error == "client_canceled" || entry.Error == "client_write" {
		attrs := baseLogAttrs(entry, "proxy", durationMS)
		msg := fmt.Sprintf(
			"gateway request canceled model=%s upstream=%s policy=%s attempts=%d duration_ms=%d request_id=%s reason=%s",
			tokenOrDash(entry.Model), tokenOrDash(entry.UpstreamName), tokenOrDash(entry.PolicyName),
			entry.Attempts, durationMS, tokenOrDash(entry.RequestID), entry.Error,
		)
		logger.Info(msg, attrs...)
		return
	}

	if entry.Attempts == 0 && isEarlyRejectCode(entry.Error) {
		attrs := baseLogAttrs(entry, rejectSourceOf(entry), durationMS)
		msg := fmt.Sprintf(
			"← reject model=%s status=%d reason=%s protocol=%s attempts=%d duration_ms=%d request_id=%s",
			tokenOrDash(entry.Model), entry.Status, entry.Error, protocolOrDash(entry.Protocol),
			entry.Attempts, durationMS, tokenOrDash(entry.RequestID),
		)
		logger.Warn(msg, attrs...)
		return
	}

	if entry.Error != "" || entry.Status >= 500 {
		reasonCode := entry.Error
		if reasonCode == "" {
			reasonCode = "status_" + strconv.Itoa(entry.Status)
		}
		attrs := baseLogAttrs(entry, "proxy", durationMS)
		attrs = append(attrs, "error", reasonCode)
		msg := fmt.Sprintf(
			"gateway request failed model=%s upstream=%s policy=%s status=%d error=%s attempts=%d duration_ms=%d request_id=%s",
			tokenOrDash(entry.Model), tokenOrDash(entry.UpstreamName), tokenOrDash(entry.PolicyName),
			entry.Status, tokenOrDash(reasonCode), entry.Attempts, durationMS, tokenOrDash(entry.RequestID),
		)
		logger.Error(msg, attrs...)
		return
	}

	attrs := baseLogAttrs(entry, "proxy", durationMS)
	msg := fmt.Sprintf(
		"gateway request completed model=%s upstream=%s policy=%s mode=%s protocol=%s status=%d stream=%t attempts=%d ttfb_ms=%s duration_ms=%d input_tokens=%d output_tokens=%d cache_read_tokens=%d request_id=%s",
		tokenOrDash(entry.Model), tokenOrDash(entry.UpstreamName), tokenOrDash(entry.PolicyName),
		tokenOrDash(entry.Mode), protocolOrDash(entry.Protocol), entry.Status, entry.Stream,
		entry.Attempts, ttfbText(entry.TTFBMS), durationMS, entry.InputTokens, entry.OutputTokens,
		entry.CacheReadTokens, tokenOrDash(entry.RequestID),
	)
	if entry.Status >= 400 {
		logger.Warn(msg, attrs...)
		return
	}
	logger.Info(msg, attrs...)
}

func baseLogAttrs(entry gateway.LogEntry, component string, durationMS int64) []any {
	return []any{
		"request_id", entry.RequestID,
		"model", entry.Model,
		"protocol", entry.Protocol,
		"policy_id", entry.PolicyID,
		"upstream_id", entry.UpstreamID,
		"attempts", entry.Attempts,
		"status", entry.Status,
		"duration_ms", durationMS,
		"component", component,
		"_svclog_raw", true,
	}
}

func isEarlyRejectCode(code string) bool {
	switch code {
	case "unauthorized", "not_found", "invalid_request", "capability_unsupported", "disabled", "rate_limit_exceeded":
		return true
	default:
		return false
	}
}

func rejectSourceOf(entry gateway.LogEntry) string {
	if entry.RejectSource != "" {
		return entry.RejectSource
	}
	switch entry.Error {
	case "not_found":
		return "resolve"
	case "capability_unsupported", "disabled", "rate_limit_exceeded":
		return "policy"
	default:
		return "proxy"
	}
}

func tokenOrDash(s string) string { return svclog.QuoteToken(s) }

func protocolOrDash(p domain.Protocol) string {
	if p == "" {
		return "-"
	}
	return string(p)
}

func ttfbText(v *int64) string {
	if v == nil {
		return "-"
	}
	return strconv.FormatInt(*v, 10)
}
