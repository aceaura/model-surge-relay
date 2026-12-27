package gateway

import (
	"fmt"
	"strconv"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

// EventSink receives preformatted debug lines (implemented by *svclog.Ring).
type EventSink interface {
	Push(level, source, msg string)
}

func (s *Server) pushResolveSelected(route domain.Route, model string, stream bool, proto domain.Protocol, requestID string) {
	if s.DebugSink == nil {
		return
	}
	msg := fmt.Sprintf(
		"model=%s → policy=%s mode=%s protocol=%s stream=%t upstreams=%d request_id=%s",
		svclog.QuoteToken(route.Downstream.Name), svclog.QuoteToken(route.Policy.Policy.Name),
		string(route.Policy.Policy.Mode), string(proto), stream, len(route.Policy.Upstreams),
		svclog.QuoteToken(requestID),
	)
	s.DebugSink.Push(svclog.LevelInfo, "resolve", msg)
}

func (s *Server) pushPolicyChosen(model, upName, native, policyName, mode string, attempt, candidates, excluded int, requestID string) {
	if s.DebugSink == nil {
		return
	}
	msg := fmt.Sprintf(
		"model=%s upstream=%s native=%s policy=%s mode=%s attempt=%d candidates=%d excluded=%d request_id=%s",
		svclog.QuoteToken(model), svclog.QuoteToken(upName), svclog.QuoteToken(native),
		svclog.QuoteToken(policyName), mode, attempt, candidates, excluded, svclog.QuoteToken(requestID),
	)
	s.DebugSink.Push(svclog.LevelInfo, "policy", msg)
}

func (s *Server) pushRetryDecision(model, upName, policyName string, nextAttempt, maxAttempts int, backoff time.Duration, responded bool, status int, reason, requestID string) {
	if s.DebugSink == nil {
		return
	}
	maxText := "unlimited"
	if maxAttempts > 0 {
		maxText = strconv.Itoa(maxAttempts)
	}
	after := backoff.Round(time.Millisecond).String()
	var msg string
	if responded {
		msg = fmt.Sprintf(
			"↻ retry model=%s upstream=%s policy=%s attempt=%d/%s after=%s status=%d reason=%s request_id=%s",
			svclog.QuoteToken(model), svclog.QuoteToken(upName), svclog.QuoteToken(policyName),
			nextAttempt, maxText, after, status, reason, svclog.QuoteToken(requestID),
		)
	} else {
		msg = fmt.Sprintf(
			"↻ retry model=%s upstream=%s policy=%s attempt=%d/%s after=%s transport_error=true reason=%s request_id=%s",
			svclog.QuoteToken(model), svclog.QuoteToken(upName), svclog.QuoteToken(policyName),
			nextAttempt, maxText, after, reason, svclog.QuoteToken(requestID),
		)
	}
	s.DebugSink.Push(svclog.LevelWarn, "proxy", msg)
}
