package httpapi

import (
	"log/slog"

	"github.com/aceaura/model-surge-relay/backend/gateway"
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
	attrs := []any{
		"request_id", entry.RequestID,
		"model", entry.Model,
		"protocol", entry.Protocol,
		"policy_id", entry.PolicyID,
		"upstream_id", entry.UpstreamID,
		"attempts", entry.Attempts,
		"status", entry.Status,
		"duration_ms", entry.Duration.Milliseconds(),
	}
	if entry.Error != "" {
		attrs = append(attrs, "error", entry.Error)
		logger.Error("gateway request failed", attrs...)
		return
	}
	logger.Info("gateway request completed", attrs...)
}
