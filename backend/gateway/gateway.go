// Package gateway coordinates authentication, routing, retries and native responses.
package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/capability"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	"github.com/aceaura/model-surge-relay/backend/router"
	"github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/selection"
	"github.com/aceaura/model-surge-relay/backend/settings"
	"github.com/aceaura/model-surge-relay/backend/store"
	"github.com/aceaura/model-surge-relay/backend/trace"
)

type LogEntry struct {
	RequestID  string
	Model      string
	Protocol   domain.Protocol
	PolicyID   string
	UpstreamID string
	Attempts   int
	Status     int
	Duration   time.Duration
	Error      string
}

type Logger interface {
	GatewayRequest(LogEntry)
}

type LogSink interface {
	Enqueue(reqlog.RequestLog) bool
}

type Server struct {
	Store    *store.Store
	Runtime  *runtime.Manager
	Client   *http.Client
	Settings *settings.Service
	Logs     LogSink
	Logger   Logger
}

func (s *Server) gatewayKey() string {
	if s.Settings == nil {
		return ""
	}
	return s.Settings.Current().GatewayKey
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	for _, p := range domain.Protocols() {
		adapter := protocol.For(p)
		mux.Handle("POST "+adapter.Path(), requireGatewayKey(s.gatewayKey, adapter, s.Logger,
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				s.serve(w, r, adapter)
			}), s.Logs))
	}
	mux.Handle("GET /v1/models", requireGatewayKey(s.gatewayKey, protocol.For(domain.OpenAIChat), s.Logger, http.HandlerFunc(s.models)))
	return mux
}

func requireGatewayKey(key func() string, adapter protocol.Adapter, logger Logger, next http.Handler, sinks ...LogSink) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !matches(key(), bearer(r)) {
			started := time.Now()
			requestID, err := domain.NewID()
			if err != nil {
				requestID = "unavailable"
			}
			adapter.WriteError(w, http.StatusUnauthorized, string(apperr.Unauthorized), "unauthorized")
			if len(sinks) > 0 && sinks[0] != nil {
				recorder := trace.Start(requestID, "gateway", adapter.Protocol(), started)
				recorder.Facts(selection.RequestFacts{Protocol: string(adapter.Protocol()), RawBytes: r.ContentLength})
				recorder.Terminate(trace.TerminalRejected, nil)
				decision := recorder.Finish(http.StatusUnauthorized, string(apperr.Unauthorized), domain.Usage{}, time.Now())
				if encoded, marshalErr := decision.Marshal(); marshalErr == nil {
					sinks[0].Enqueue(reqlog.RequestLog{
						RequestID: requestID, CreatedAt: started, Source: "gateway", Protocol: string(adapter.Protocol()),
						Status: http.StatusUnauthorized, StatusClass: reqlog.StatusRejected, ErrorCode: string(apperr.Unauthorized),
						DurationMS: time.Since(started).Milliseconds(), Trace: encoded, Attempts: []reqlog.AttemptRow{},
					})
				}
			}
			if logger != nil {
				logger.GatewayRequest(LogEntry{RequestID: requestID, Protocol: adapter.Protocol(),
					Status: http.StatusUnauthorized, Duration: time.Since(started), Error: string(apperr.Unauthorized)})
			}
			return
		}
		next.ServeHTTP(w, r)
	})
}

func bearer(r *http.Request) string {
	raw := r.Header.Get("Authorization")
	const prefix = "bearer "
	if len(raw) < len(prefix) || !strings.EqualFold(raw[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(raw[len(prefix):])
}

func matches(configured, presented string) bool {
	return configured != "" && presented != "" && subtle.ConstantTimeCompare([]byte(configured), []byte(presented)) == 1
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request, adapter protocol.Adapter) {
	s.serveWithSource(w, r, adapter, "gateway")
}

func (s *Server) serveWithSource(w http.ResponseWriter, r *http.Request, adapter protocol.Adapter, source string) {
	started := time.Now()
	requestID, err := domain.NewID()
	if err != nil {
		requestID = "unavailable"
	}
	if target, ok := r.Context().Value(chatRequestIDKey{}).(*string); ok {
		*target = requestID
	}
	recorder := trace.Start(requestID, source, adapter.Protocol(), started)
	entry := LogEntry{RequestID: requestID, Protocol: adapter.Protocol(), Status: http.StatusInternalServerError}
	var raw []byte
	var capturedRequest json.RawMessage
	var totalUsage domain.Usage
	attemptUsages := make(map[int]domain.Usage)
	var route domain.Route
	var lastSelection *router.Selection
	var capture *reqlog.LimitedBuffer
	defer func() {
		entry.Duration = time.Since(started)
		decision := recorder.Finish(entry.Status, entry.Error, totalUsage, time.Now())
		if s.Logs != nil {
			encoded, marshalErr := decision.Marshal()
			if marshalErr == nil {
				log := reqlog.RequestLog{RequestID: requestID, CreatedAt: started, Source: source,
					Protocol: string(adapter.Protocol()), Status: entry.Status, StatusClass: reqlog.StatusClass(entry.Status, entry.Error),
					ErrorCode: entry.Error, Stream: decision.Facts.Stream, DurationMS: entry.Duration.Milliseconds(), Trace: encoded,
					InputTokens: totalUsage.InputTokens, OutputTokens: totalUsage.OutputTokens, CacheReadTokens: totalUsage.CacheReadTokens,
					RequestBody: capturedRequest}
				if route.Downstream.ID != "" {
					log.DownstreamID, log.DownstreamName = route.Downstream.ID, route.Downstream.Name
					log.PolicyID, log.PolicyName, log.Mode = route.Policy.Policy.ID, route.Policy.Policy.Name, string(route.Policy.Policy.Mode)
				}
				log.UpstreamID = entry.UpstreamID
				for _, attempt := range decision.Attempts {
					if attempt.Chosen == "" {
						continue
					}
					row := reqlog.AttemptRow{RequestID: requestID, Seq: attempt.Seq, UpstreamID: attempt.Chosen}
					usage := attemptUsages[attempt.Seq]
					row.InputTokens, row.OutputTokens, row.CacheReadTokens = usage.InputTokens, usage.OutputTokens, usage.CacheReadTokens
					for _, candidate := range attempt.Selection.Candidates {
						if candidate.UpstreamID == attempt.Chosen {
							row.UpstreamName = candidate.Name
							if attempt.Outcome != nil && attempt.Outcome.Retry.Decision == trace.DecisionRetry {
								row.Retried = true
							}
						}
					}
					if attempt.Outcome != nil {
						outcome := attempt.Outcome
						row.StartedAt, row.TTFBMS, row.DurationMS, row.Status = outcome.StartedAt, outcome.TTFBMS, outcome.DurationMS, outcome.Status
						row.ErrorKind, row.Committed, row.Cooled, row.RetryReason = outcome.ErrorKind, outcome.Committed, outcome.Cooled, outcome.Retry.Reason
						if outcome.Retry.Decision == trace.DecisionRetry {
							row.Retried = true
						}
					}
					if attempt.Outcome != nil && entry.UpstreamID == row.UpstreamID && log.UpstreamName == "" {
						log.UpstreamName = row.UpstreamName
					}
					log.Attempts = append(log.Attempts, row)
					if log.TTFBMS == nil {
						log.TTFBMS = row.TTFBMS
					}
				}
				if capture != nil {
					log.ResponseBody = reqlog.RedactResponse(capture.String())
				}
				s.Logs.Enqueue(log)
			}
		}
		if s.Logger != nil {
			s.Logger.GatewayRequest(entry)
		}
	}()
	writeError := func(status int, code, message string, param ...string) {
		entry.Status = status
		entry.Error = code
		reason := trace.TerminalInternal
		switch {
		case status == http.StatusBadRequest:
			reason = trace.TerminalInvalidRequest
		case status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound:
			reason = trace.TerminalRejected
		case status == http.StatusServiceUnavailable && code == string(apperr.NoAvailableUpstream):
			reason = trace.TerminalNoCandidates
		}
		recorder.Terminate(reason, lastSelection)
		adapter.WriteError(w, status, code, message, param...)
	}

	raw, err = io.ReadAll(r.Body)
	if err != nil {
		if r.Context().Err() == nil {
			writeError(http.StatusBadRequest, string(apperr.InvalidRequest), "read request body")
		}
		return
	}
	model, stream, err := adapter.ParseRequest(raw)
	if err != nil {
		writeError(http.StatusBadRequest, string(apperr.InvalidRequest), err.Error())
		return
	}
	route, err = s.Store.Route(r.Context(), model)
	if err != nil {
		s.writeStoreError(w, adapter, &entry, err)
		return
	}
	// Only a stored public Downstream name is safe for logs. An unknown model is
	// attacker-controlled text and could otherwise be used to inject secrets.
	entry.Model = route.Downstream.Name
	entry.PolicyID = route.Policy.Policy.ID
	if !route.Downstream.Enabled {
		writeError(http.StatusForbidden, string(apperr.Disabled), "downstream model is disabled")
		return
	}
	states, err := s.Runtime.States(r.Context())
	if err != nil {
		writeError(http.StatusInternalServerError, string(apperr.Internal), "load upstream runtime")
		return
	}

	policy := route.Policy.Policy
	var affinity *selection.AffinityConfig
	if policy.Config != nil {
		affinity = policy.Config.Affinity
	}
	facts, err := BuildRequestFactsChecked(raw, adapter.Protocol(), stream, r.Header, affinity)
	if err != nil {
		writeError(http.StatusBadRequest, string(apperr.InvalidRequest), "invalid request capability fields")
		return
	}
	recorder.Facts(facts)
	retryPolicy := retryPolicyFor(policy)
	maxAttempts := maxAttemptsFor(policy)
	recorder.Route(route, trace.RetrySummaryFromStrategy(policy.EffectiveStrategy().Config), maxAttempts)
	preSelection, _, capableIDs := StaticCapabilityPlan(route, adapter.Protocol(), facts.Requirements, facts.Body)
	if ProtocolEligibleCount(route, adapter.Protocol()) > 0 && len(capableIDs) == 0 {
		lastSelection = &preSelection
		entry.Status = http.StatusBadRequest
		entry.Error = string(apperr.CapabilityUnsupported)
		recorder.Terminate(trace.TerminalAllExcluded, &preSelection)
		adapter.WriteError(w, http.StatusBadRequest, string(apperr.CapabilityUnsupported), "no enabled upstream supports requested capabilities", capabilityParam(facts.Requirements, preSelection))
		return
	}
	seed, err := newRequestSeed()
	if err != nil {
		writeError(http.StatusInternalServerError, string(apperr.Internal), "generate request seed")
		return
	}
	windows, err := s.Runtime.CurrentUsageWindows(r.Context())
	if err != nil {
		writeError(http.StatusInternalServerError, string(apperr.Internal), "load upstream usage")
		return
	}
	options := router.SelectionOptions{Seed: seed, Request: facts, Usage: usageSnapshot(windows), Explain: s.Logs != nil}
	pinBypassedByCapability := false
	if policy.Mode == domain.OrderStickyFailover {
		// This is the request's sole active-upstream read. Retries deliberately
		// reuse the snapshot even if another request completes and changes the pin.
		options.ActiveUpstreamID, err = s.Store.ActiveUpstream(r.Context(), policy.ID, adapter.Protocol())
		if err != nil {
			writeError(http.StatusInternalServerError, string(apperr.Internal), "load active upstream")
			return
		}
		pinBypassedByCapability = options.ActiveUpstreamID != "" && !capableIDs[options.ActiveUpstreamID]
	}
	if router.NeedsOffset(policy, facts) {
		// Reserve at most once for a new client request, including indirect
		// session/rule fallbacks. Retries reuse this value and all request facts.
		options.Offset, err = s.Store.ReserveOffset(r.Context(), policy.ID, adapter.Protocol())
		if err != nil {
			writeError(http.StatusInternalServerError, string(apperr.Internal), "reserve policy offset")
			return
		}
	}

	recorder.Context(options.Offset, seed, options.ActiveUpstreamID, router.NeedsOffset(policy, facts))
	tried := make(map[string]bool)
	attempt := proxy.Attempt{Client: s.Client, Adapter: adapter, RetryPolicy: retryPolicy}
	if s.Settings != nil && s.Settings.Current().CaptureBodies {
		capturedRequest = reqlog.RedactRequest(raw)
		capture = reqlog.NewLimitedBuffer(64 << 10)
		attempt.Capture = capture
	}
	for {
		if maxAttempts > 0 && entry.Attempts >= maxAttempts {
			recorder.Terminate(trace.TerminalMaxAttempts, lastSelection)
			writeError(http.StatusServiceUnavailable, string(apperr.NoAvailableUpstream), "no available upstream for this protocol")
			return
		}
		options.Inflight = s.Runtime.InflightSnapshot()
		selected := router.Select(route, states, adapter.Protocol(), tried, options)
		lastSelection = &selected
		if selected.Err != nil || len(selected.Candidates) == 0 {
			reason := trace.TerminalNoCandidates
			if len(selected.Excluded) > 0 {
				reason = trace.TerminalAllExcluded
			}
			recorder.Terminate(reason, &selected)
			writeError(http.StatusServiceUnavailable, string(apperr.NoAvailableUpstream), "no available upstream for this protocol")
			return
		}
		upstream := selected.Candidates[0].Upstream
		if target, ok := r.Context().Value(chatUpstreamNameKey{}).(*string); ok {
			*target = upstream.Name
		}
		tried[upstream.ID] = true
		entry.Attempts++
		entry.UpstreamID = upstream.ID
		attemptStarted := time.Now()
		attemptSeq := recorder.AttemptStart(selected, selected.Candidates[0], attemptStarted)
		if observation, ok := r.Context().Value(chatObservationKey{}).(*chatObservation); ok && observation != nil {
			plan := planForUpstream(upstream, adapter.Protocol(), facts.Requirements, facts.Body)
			if plan.Mode != "none" && plan.Mode != "passthrough" {
				observation.EffectiveEffort = plan.Value
				if observation.EffectiveEffort == "" {
					observation.EffectiveEffort = plan.EffectiveInfo
				}
				observation.EffortAdjusted = plan.Adjusted
			}
		}
		result := func() proxy.Result {
			release := s.Runtime.BeginAttempt(upstream.ID)
			defer release()
			return attempt.Execute(r.Context(), w, r, upstream, raw, stream)
		}()
		if result.Committed {
			attemptUsages[attemptSeq] = result.Usage
		}
		outcome := trace.AttemptOutcome{TTFB: result.Metrics.TTFT, Duration: time.Since(attemptStarted), Status: result.Status, Committed: result.Committed}
		if result.Err != nil {
			outcome.ErrorKind = "response"
			outcome.RetryDecision = trace.DecisionStop
			outcome.RetryReason = trace.RetryReasonNotRetryable
			if result.Transport {
				outcome.ErrorKind = "transport"
			}
			if retryPolicy.RetryStatus(result.Status) || (result.Transport && retryPolicy.Transport) {
				outcome.RetryDecision = trace.DecisionRetry
				outcome.RetryReason = trace.RetryReasonTransport
				if result.Status >= 500 {
					outcome.RetryReason = trace.RetryReasonStatus5xx
				} else if result.Status != 0 {
					outcome.RetryReason = "status_" + strconv.Itoa(result.Status)
				}
			}
		}
		recorder.AttemptEnd(attemptSeq, outcome)
		if result.Err != nil && !result.Committed {
			if r.Context().Err() != nil {
				recorder.Terminate(trace.TerminalClientCanceled, &selected)
				entry.Status = 0
				entry.Error = "client_canceled"
				return
			}
			var localErr *proxy.LocalParameterError
			if errors.As(result.Err, &localErr) {
				writeError(http.StatusInternalServerError, string(apperr.Internal), "build upstream request parameters")
				return
			}
			retryAfter := (*time.Time)(nil)
			responded := result.Status != 0
			if responded {
				retryAfter = result.RetryAfter
			}
			coolingUntil, failureErr := s.Runtime.RecordFailureWithCooldown(r.Context(), upstream.ID, retryAfter, responded)
			if failureErr != nil {
				writeError(http.StatusInternalServerError, string(apperr.Internal), "record upstream failure")
				return
			}
			outcome.Cooled = coolingUntil != nil
			recorder.AttemptEnd(attemptSeq, outcome)
			canSwitch := responded || (result.Transport && retryPolicy.Transport)
			if canSwitch {
				continue
			}
			writeError(http.StatusServiceUnavailable, string(apperr.NoAvailableUpstream), "no available upstream for this protocol")
			return
		}
		entry.Status = result.Status
		if result.Committed {
			totalUsage = result.Usage
			clientCanceled := r.Context().Err() != nil && result.Err != nil
			if clientCanceled {
				recorder.Terminate(trace.TerminalClientCanceled, &selected)
				entry.Status = 0
			}
			// Persist observed usage even when the client has gone away.
			recordCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
			if result.Status >= 200 && result.Status < 300 && result.Complete {
				err = s.Runtime.RecordSuccessWithMetrics(recordCtx, upstream.ID, result.Usage, result.Metrics)
				if err == nil && policy.Mode == domain.OrderStickyFailover && !pinBypassedByCapability {
					// Only a complete 2xx response can move the pin. The response is
					// already committed, so persistence failures are logged only.
					err = s.Store.PinActiveUpstream(recordCtx, policy.ID, adapter.Protocol(), upstream.ID)
				}
			} else {
				err = s.Runtime.RecordFinalWithMetrics(recordCtx, upstream.ID, result.Usage, result.Metrics)
			}
			cancel()
			if err != nil {
				entry.Error = "runtime_record_failed"
			} else if clientCanceled {
				entry.Error = "client_canceled"
			} else if result.Err != nil {
				entry.Error = "response_interrupted"
			} else {
				entry.Error = ""
			}
			return
		}
		writeError(http.StatusServiceUnavailable, string(apperr.NoAvailableUpstream), "no available upstream for this protocol")
		return
	}
}

func (s *Server) ServeChat(ctx context.Context, proto domain.Protocol, body []byte) (int, []byte, string, error) {
	var requestID, upstreamName string
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, protocol.For(proto).Path(), bytes.NewReader(body))
	if err != nil {
		return 0, nil, "", err
	}
	request = request.WithContext(context.WithValue(request.Context(), chatRequestIDKey{}, &requestID))
	request = request.WithContext(context.WithValue(request.Context(), chatUpstreamNameKey{}, &upstreamName))
	observation := &chatObservation{}
	request = request.WithContext(context.WithValue(request.Context(), chatObservationKey{}, observation))
	request.Header.Set("Content-Type", "application/json")
	writer := &chatResponseWriter{header: make(http.Header), body: new(bytes.Buffer), requestID: &requestID}
	s.serveWithSource(writer, request, protocol.For(proto), "chat")
	responseBody := writer.body.Bytes()
	if writer.status >= 200 && writer.status < 300 && upstreamName != "" {
		var response map[string]any
		if json.Unmarshal(responseBody, &response) == nil {
			response["upstream_name"] = upstreamName
			if observation.EffectiveEffort != "" {
				response["effective_effort"] = observation.EffectiveEffort
				response["effort_adjusted"] = observation.EffortAdjusted
			}
			if encoded, encodeErr := json.Marshal(response); encodeErr == nil {
				responseBody = encoded
			}
		}
	}
	return writer.status, responseBody, requestID, nil
}

type chatRequestIDKey struct{}
type chatUpstreamNameKey struct{}
type chatObservationKey struct{}
type chatObservation struct {
	EffectiveEffort string
	EffortAdjusted  bool
}

type chatResponseWriter struct {
	header    http.Header
	body      *bytes.Buffer
	status    int
	requestID *string
}

func (w *chatResponseWriter) Header() http.Header { return w.header }
func (w *chatResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *chatResponseWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(body)
}

func newRequestSeed() (int64, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return 0, err
	}
	return int64(binary.BigEndian.Uint64(raw[:])), nil
}

func usageSnapshot(windows map[string]runtime.UsageWindows) map[string]selection.UsageWindows {
	snapshot := make(map[string]selection.UsageWindows, len(windows))
	for upstreamID, window := range windows {
		usage := selection.UsageWindows{}
		if window.Minute != nil {
			usage.MinuteRequests = window.Minute.RequestCount
			usage.MinuteTokens = windowTokens(*window.Minute)
		}
		if window.Day != nil {
			usage.DayRequests = window.Day.RequestCount
			usage.DayTokens = windowTokens(*window.Day)
		}
		snapshot[upstreamID] = usage
	}
	return snapshot
}

func windowTokens(usage domain.Usage) int64 {
	return usage.InputTokens + usage.OutputTokens
}

func retryPolicyFor(policy domain.Policy) proxy.RetryPolicy {
	retry := proxy.RetryPolicy{Statuses: make(map[int]bool)}
	for _, condition := range policy.EffectiveStrategy().Config.RetryOn {
		switch condition {
		case domain.RetryTransport:
			retry.Transport = true
		case domain.RetryStatus401:
			retry.Statuses[http.StatusUnauthorized] = true
		case domain.RetryStatus403:
			retry.Statuses[http.StatusForbidden] = true
		case domain.RetryStatus408:
			retry.Statuses[http.StatusRequestTimeout] = true
		case domain.RetryStatus429:
			retry.Statuses[http.StatusTooManyRequests] = true
		case domain.RetryStatus5xx:
			retry.Status5xx = true
		}
	}
	return retry
}

func maxAttemptsFor(policy domain.Policy) int {
	return policy.EffectiveStrategy().Config.MaxAttempts
}

func (s *Server) writeStoreError(w http.ResponseWriter, adapter protocol.Adapter, entry *LogEntry, err error) {
	e := apperr.From(err)
	entry.Status = apperr.Status(e.Code)
	entry.Error = string(e.Code)
	adapter.WriteError(w, entry.Status, string(e.Code), e.Message)
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	routes, err := s.Store.Routes(r.Context())
	if err != nil {
		protocol.For(domain.OpenAIChat).WriteError(w, http.StatusInternalServerError, string(apperr.Internal), "list models")
		return
	}
	type model struct {
		ID           string                          `json:"id"`
		Name         string                          `json:"name"`
		Object       string                          `json:"object"`
		Protocols    []domain.Protocol               `json:"protocols"`
		Capabilities map[string]capability.Aggregate `json:"capabilities"`
	}
	out := make([]model, 0)
	for _, route := range routes {
		if !route.Downstream.Enabled {
			continue
		}
		protocols := router.SupportedProtocols(route)
		capabilities := make(map[string]capability.Aggregate, len(protocols))
		for _, proto := range protocols {
			capabilities[string(proto)] = capability.AggregateRoute(route, proto)
		}
		out = append(out, model{ID: route.Downstream.Name, Name: route.Downstream.Name,
			Object: "model", Protocols: protocols, Capabilities: capabilities})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": out, "models": out})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// IsCancellation lets tests and callers distinguish client cancellation without
// exposing the underlying transport error (which may contain URLs).
func IsCancellation(ctx context.Context) bool {
	return errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded)
}
