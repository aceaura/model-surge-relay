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
	mathrand "math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aceaura/model-surge-relay/backend/affinitypin"
	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/capability"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/ratelimit"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	"github.com/aceaura/model-surge-relay/backend/router"
	"github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/selection"
	"github.com/aceaura/model-surge-relay/backend/settings"
	"github.com/aceaura/model-surge-relay/backend/store"
	"github.com/aceaura/model-surge-relay/backend/trace"
)

type LogEntry struct {
	RequestID       string
	Model           string
	Protocol        domain.Protocol
	PolicyID        string
	UpstreamID      string
	Attempts        int
	Status          int
	Duration        time.Duration
	Error           string
	Source          string // 新增
	RejectSource    string // 新增
	PolicyName      string // 新增
	Mode            string // 新增
	UpstreamName    string // 新增
	Stream          bool   // 新增
	TTFBMS          *int64 // 新增
	InputTokens     int64  // 新增
	OutputTokens    int64  // 新增
	CacheReadTokens int64  // 新增
}

type Logger interface {
	GatewayRequest(LogEntry)
}

type LogSink interface {
	Enqueue(reqlog.RequestLog) bool
}

type Server struct {
	Store        *store.Store
	Runtime      *runtime.Manager
	Client       *http.Client
	Settings     *settings.Service
	Logs         LogSink
	Logger       Logger
	RateLimiter  *ratelimit.Limiter
	AffinityPins *affinitypin.Store
	DebugSink    EventSink // 新增

	affinityPinsOnce     sync.Once
	affinityPinsFallback *affinitypin.Store
}

func (s *Server) affinityPinStore() *affinitypin.Store {
	if s.AffinityPins != nil {
		return s.AffinityPins
	}
	s.affinityPinsOnce.Do(func() {
		s.affinityPinsFallback = affinitypin.New(nil)
	})
	return s.affinityPinsFallback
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
					Status: http.StatusUnauthorized, Duration: time.Since(started), Error: string(apperr.Unauthorized),
					Source: "gateway", RejectSource: "proxy"})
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
	entry := LogEntry{RequestID: requestID, Protocol: adapter.Protocol(), Status: http.StatusInternalServerError, Source: source}
	var raw []byte
	var capturedRequest json.RawMessage
	var totalUsage domain.Usage
	attemptUsages := make(map[int]domain.Usage)
	var route domain.Route
	namesByID := make(map[string]string)
	var capture *reqlog.LimitedBuffer
	defer func() {
		entry.Duration = time.Since(started)
		decision := recorder.Finish(entry.Status, entry.Error, totalUsage, time.Now())
		entry.Stream = decision.Facts.Stream
		if len(decision.Attempts) > 0 {
			last := decision.Attempts[len(decision.Attempts)-1]
			if last.Outcome != nil {
				entry.TTFBMS = last.Outcome.TTFBMS
			}
		}
		entry.InputTokens = totalUsage.InputTokens
		entry.OutputTokens = totalUsage.OutputTokens
		entry.CacheReadTokens = totalUsage.CacheReadTokens
		if s.Logs != nil {
			encoded, marshalErr := decision.Marshal()
			if marshalErr == nil {
				log := reqlog.RequestLog{RequestID: requestID, CreatedAt: started, Source: source,
					Protocol: string(adapter.Protocol()), Status: entry.Status, StatusClass: reqlog.StatusClass(entry.Status, entry.Error),
					ErrorCode: entry.Error, Stream: decision.Facts.Stream, DurationMS: entry.Duration.Milliseconds(), Trace: encoded,
					InputTokens: totalUsage.InputTokens, OutputTokens: totalUsage.OutputTokens, CacheReadTokens: totalUsage.CacheReadTokens,
					RequestBody: capturedRequest, Attempts: make([]reqlog.AttemptRow, 0, len(decision.Attempts))}
				if route.Downstream.ID != "" {
					log.DownstreamID, log.DownstreamName = route.Downstream.ID, route.Downstream.Name
					log.PolicyID, log.PolicyName, log.Mode = route.Policy.Policy.ID, route.Policy.Policy.Name, string(route.Policy.Policy.Mode)
				}
				for _, attempt := range decision.Attempts {
					if attempt.Chosen == "" || attempt.Outcome == nil {
						continue
					}
					row := reqlog.AttemptRow{RequestID: requestID, Seq: len(log.Attempts) + 1, UpstreamID: attempt.Chosen}
					usage := attemptUsages[attempt.Seq]
					row.InputTokens, row.OutputTokens, row.CacheReadTokens = usage.InputTokens, usage.OutputTokens, usage.CacheReadTokens
					row.UpstreamName = namesByID[attempt.Chosen]
					if row.UpstreamName == "" {
						for _, candidate := range attempt.Selection.Candidates {
							if candidate.UpstreamID == attempt.Chosen {
								row.UpstreamName = candidate.Name
								break
							}
						}
					}
					if row.UpstreamName == "" {
						row.UpstreamName = attempt.Chosen
					}
					outcome := attempt.Outcome
					row.StartedAt, row.TTFBMS, row.DurationMS, row.Status = outcome.StartedAt, outcome.TTFBMS, outcome.DurationMS, outcome.Status
					row.ErrorKind, row.Committed, row.Cooled, row.RetryReason = outcome.ErrorKind, outcome.Committed, outcome.Cooled, outcome.Retry.Reason
					log.Attempts = append(log.Attempts, row)
				}
				// retried 只在后面确实发起了下一次真实 attempt 时为 true。
				for i := range log.Attempts {
					log.Attempts[i].Retried = i < len(log.Attempts)-1
				}
				if len(log.Attempts) > 0 {
					last := log.Attempts[len(log.Attempts)-1]
					log.TTFBMS = last.TTFBMS
					log.UpstreamName = last.UpstreamName
					log.UpstreamID = last.UpstreamID
				} else {
					log.TTFBMS = nil
					log.UpstreamName = ""
					log.UpstreamID = ""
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
		case status == http.StatusTooManyRequests && code == string(apperr.RateLimitExceeded):
			reason = trace.TerminalRejected
		case status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound:
			reason = trace.TerminalRejected
		case status == http.StatusServiceUnavailable && code == string(apperr.NoAvailableUpstream):
			reason = trace.TerminalNoCandidates
		}
		// Terminate 幂等：若上面已显式标记终态原因（如 max_attempts），此处不会覆盖。
		recorder.Terminate(reason, nil)
		adapter.WriteError(w, status, code, message, param...)
	}

	raw, err = io.ReadAll(r.Body)
	if err != nil {
		entry.RejectSource = "proxy"
		if r.Context().Err() != nil {
			entry.Status = 0
			entry.Error = "client_canceled"
		} else {
			writeError(http.StatusBadRequest, string(apperr.InvalidRequest), "read request body")
		}
		return
	}
	model, stream, err := adapter.ParseRequest(raw)
	if err != nil {
		entry.RejectSource = "proxy"
		writeError(http.StatusBadRequest, string(apperr.InvalidRequest), err.Error())
		return
	}
	route, err = s.Store.Route(r.Context(), model)
	if err != nil {
		entry.RejectSource = "resolve"
		e := apperr.From(err)
		writeError(apperr.Status(e.Code), string(e.Code), e.Message)
		return
	}
	// Only a stored public Downstream name is safe for logs. An unknown model is
	// attacker-controlled text and could otherwise be used to inject secrets.
	entry.Model = route.Downstream.Name
	entry.PolicyID = route.Policy.Policy.ID
	entry.PolicyName = route.Policy.Policy.Name
	entry.Mode = string(route.Policy.Policy.Mode)
	s.pushResolveSelected(route, model, stream, adapter.Protocol(), requestID)
	for _, edge := range route.Policy.Upstreams {
		if edge.Upstream.ID != "" {
			namesByID[edge.Upstream.ID] = edge.Upstream.Name
		}
	}
	if !route.Downstream.Enabled {
		entry.RejectSource = "policy"
		writeError(http.StatusForbidden, string(apperr.Disabled), "downstream model is disabled")
		return
	}

	// 下游限速：鉴权、Route 解析与 Enabled 检查之后，States / ReserveOffset / Select 之前。
	if s.RateLimiter != nil && (route.Downstream.RPM > 0 || route.Downstream.MaxConcurrency > 0) {
		release, allowed, retryAfterSec, remaining := s.RateLimiter.Acquire(r.Context(), route.Downstream.ID, route.Downstream.RPM, route.Downstream.MaxConcurrency)
		defer release()
		if route.Downstream.RPM > 0 {
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(route.Downstream.RPM))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
		}
		if !allowed {
			entry.RejectSource = "policy"
			w.Header().Set("Retry-After", strconv.Itoa(retryAfterSec))
			if route.Downstream.RPM > 0 {
				w.Header().Set("X-RateLimit-Limit", strconv.Itoa(route.Downstream.RPM))
			}
			w.Header().Set("X-RateLimit-Remaining", "0")
			writeError(http.StatusTooManyRequests, string(apperr.RateLimitExceeded), "downstream rate limit exceeded")
			return
		}
	}

	states, err := s.Runtime.StatesForRouting(r.Context())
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
		entry.RejectSource = "proxy"
		writeError(http.StatusBadRequest, string(apperr.InvalidRequest), "invalid request capability fields")
		return
	}
	recorder.Facts(facts)
	retryPolicy := retryPolicyFor(policy)
	maxAttempts := maxAttemptsFor(policy)
	retryPolicyCfg := policy.EffectiveStrategy().Config.RetryPolicy
	conditionRetries := make(map[string]int, 5)
	recorder.Route(route, trace.RetrySummaryFromStrategy(policy.EffectiveStrategy().Config), maxAttempts)
	preSelection, _, capableIDs := StaticCapabilityPlan(route, adapter.Protocol(), facts.Requirements, facts.Body)
	if ProtocolEligibleCount(route, adapter.Protocol()) > 0 && len(capableIDs) == 0 {
		entry.Status = http.StatusBadRequest
		entry.Error = string(apperr.CapabilityUnsupported)
		entry.RejectSource = "policy"
		recorder.Terminate(trace.TerminalAllExcluded, &preSelection)
		adapter.WriteError(w, http.StatusBadRequest, string(apperr.CapabilityUnsupported), "no enabled upstream supports requested capabilities", capabilityParam(facts.Requirements, preSelection))
		return
	}
	seed, err := newRequestSeed()
	if err != nil {
		writeError(http.StatusInternalServerError, string(apperr.Internal), "generate request seed")
		return
	}
	windows, err := s.Runtime.QuotaUsageForRouting(r.Context())
	if err != nil {
		writeError(http.StatusInternalServerError, string(apperr.Internal), "load upstream usage")
		return
	}
	options := router.SelectionOptions{Seed: seed, Request: facts, Usage: usageSnapshot(windows), Explain: s.Logs != nil}
	affinityPinKey := ""
	affinityPinTTL := time.Duration(0)
	if affinity != nil && (policy.Mode == domain.OrderSessionAffinity || policy.Mode == domain.OrderRuleBased) {
		normalizedAffinity := affinity.Normalize()
		if normalizedAffinity.PinEnabledEffective() && facts.SessionKey != "" {
			affinityPinKey = affinitypin.Key(policy.ID, route.Downstream.ID, normalizedAffinity.ScopeByDownstreamEnabled(), facts.SessionKey)
			affinityPinTTL = time.Duration(normalizedAffinity.EffectiveIdleTTLSeconds()) * time.Second
			if pinnedID, ok := s.affinityPinStore().Lookup(r.Context(), affinityPinKey); ok {
				options.PinnedUpstreamID = pinnedID
			}
		}
	}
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
			if apperr.From(err).Code == apperr.NotFound {
				writeError(http.StatusNotFound, string(apperr.NotFound), "policy not found")
				return
			}
			writeError(http.StatusInternalServerError, string(apperr.Internal), "reserve policy offset")
			return
		}
	}

	recorder.Context(options.Offset, seed, options.ActiveUpstreamID, router.NeedsOffset(policy, facts))
	tried := make(map[string]bool)
	permanentExcluded := make(map[string]bool)
	consecutiveRateLimits := 0
	unavailable := make(map[string]bool)
	attempt := proxy.Attempt{
		Client: s.Client, Adapter: adapter, RetryPolicy: retryPolicy,
		DebugSink: s.DebugSink, Model: route.Downstream.Name,
		Policy: route.Policy.Policy.Name, RequestID: requestID,
	}
	if s.Settings != nil {
		attempt.StreamIdleTimeout = func() time.Duration { return s.Settings.Current().StreamIdleTimeout }
	}
	if s.Settings != nil && s.Settings.Current().CaptureBodies {
		capturedRequest = reqlog.RedactRequest(raw)
		capture = reqlog.NewLimitedBuffer(64 << 10)
		attempt.Capture = capture
	}
	for {
		if entry.Attempts > 0 {
			// 每次重选前刷新冷却与半开状态：前序尝试的冷却（含 Retry-After、阈值冷却）
			// 已同步写入 PG，同时反映并发请求刚写入的冷却与退避期内的恢复变化；
			// 读取失败时保留上一份快照兜底，不中断重试。
			if freshStates, stErr := s.Runtime.StatesForRouting(r.Context()); stErr == nil && freshStates != nil {
				states = freshStates
			}
			// Quota-aware routing also depends on window usage: attempts in this request
			// consume quota (tracked live in pendingWindows). Refresh so second-pass
			// retries never reselect an upstream whose RPM/token quota is now exhausted.
			if policy.Mode == domain.OrderQuotaAware {
				if freshUsage, uErr := s.Runtime.QuotaUsageForRouting(r.Context()); uErr == nil && freshUsage != nil {
					options.Usage = usageSnapshot(freshUsage)
				}
			}
		}
		mergedExcluded := make(map[string]bool, len(tried)+len(unavailable))
		for id := range tried {
			mergedExcluded[id] = true
		}
		for id := range unavailable {
			mergedExcluded[id] = true
		}
		options.Inflight = s.Runtime.InflightSnapshot()
		selected := router.Select(route, states, adapter.Protocol(), mergedExcluded, options)
		for _, candidate := range selected.Candidates {
			namesByID[candidate.Upstream.ID] = candidate.Upstream.Name
		}
		for _, excluded := range selected.Excluded {
			namesByID[excluded.UpstreamID] = excluded.Name
		}
		if selected.Err != nil || len(selected.Candidates) == 0 {
			reason := trace.TerminalNoCandidates
			if len(selected.Excluded) > 0 {
				reason = trace.TerminalAllExcluded
			}
			recorder.Terminate(reason, nil)
			writeError(http.StatusServiceUnavailable, string(apperr.NoAvailableUpstream), "no available upstream for this protocol")
			return
		}
		chosen := selected.Candidates[0]
		upstream := chosen.Upstream
		probeClaimed := false
		if states[upstream.ID].HalfOpen {
			claimed, claimErr := s.Runtime.ClaimHalfOpenProbe(r.Context(), upstream.ID)
			if claimErr != nil || !claimed {
				// 其他实例已持有探针租约：本次请求避开该上游重选，不计真实尝试。
				unavailable[upstream.ID] = true
				continue
			}
			probeClaimed = true
		}
		if target, ok := r.Context().Value(chatUpstreamNameKey{}).(*string); ok {
			*target = upstream.Name
		}
		tried[upstream.ID] = true
		entry.Attempts++
		entry.UpstreamID = upstream.ID
		entry.UpstreamName = upstream.Name
		if entry.UpstreamName == "" {
			entry.UpstreamName = upstream.ID
		}
		attempt.AttemptNum = entry.Attempts
		upName := upstream.Name
		if upName == "" {
			upName = upstream.ID
		}
		s.pushPolicyChosen(route.Downstream.Name, upName, upstream.NativeModel, policy.Name, string(policy.Mode), entry.Attempts, len(selected.Candidates), len(selected.Excluded), requestID)
		attemptStarted := time.Now()
		credentialFP := domain.CredentialFingerprint(upstream.APIKey)
		attemptSeq := recorder.AttemptStart(selected, chosen, attemptStarted)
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
		estimatedTokens := facts.RawBytes/4 + maxInt64(facts.OutputTokens, 256)
		if estimatedTokens < 1024 {
			estimatedTokens = 1024
		}
		result := func() proxy.Result {
			release := s.Runtime.BeginAttemptWithReservation(upstream.ID, estimatedTokens)
			defer release()
			return attempt.Execute(r.Context(), w, r, upstream, raw, stream)
		}()
		attemptUsages[attemptSeq] = result.Usage
		recordCtx, cancelRecord := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
		attemptDuration := result.Duration
		if attemptDuration <= 0 {
			attemptDuration = time.Since(attemptStarted)
		}
		outcome := trace.AttemptOutcome{TTFB: result.Metrics.TTFT, Duration: attemptDuration, Status: result.Status, Committed: result.Committed}

		var localErr *proxy.LocalParameterError
		switch {
		case errors.As(result.Err, &localErr):
			// 本地参数构造失败不是上游故障：不记失败/冷却，直接 500。
			if probeClaimed {
				_ = s.Runtime.ReleaseHalfOpenProbe(recordCtx, upstream.ID)
			}
			outcome.RetryDecision = trace.DecisionStop
			outcome.RetryReason = trace.RetryReasonNotRetryable
			recorder.AttemptEnd(attemptSeq, outcome)
			cancelRecord()
			writeError(http.StatusInternalServerError, string(apperr.Internal), "build upstream request parameters")
			return

		case r.Context().Err() != nil || result.FailureKind == proxy.FailureClientCanceled:
			if result.Committed {
				// 已消费配额但取消非上游过错：只记请求数/已知 usage，不用 RawBytes 估算 token。
				_ = s.Runtime.RecordFinalWithMetrics(recordCtx, upstream.ID, result.Usage, domain.AttemptMetrics{})
				totalUsage = result.Usage
			}
			if probeClaimed {
				_ = s.Runtime.ReleaseHalfOpenProbe(recordCtx, upstream.ID)
			}
			outcome.ErrorKind = proxy.FailureClientCanceled
			outcome.RetryDecision = trace.DecisionStop
			outcome.RetryReason = trace.RetryReasonClientCanceled
			recorder.AttemptEnd(attemptSeq, outcome)
			cancelRecord()
			entry.Status = 0
			entry.Error = "client_canceled"
			recorder.Terminate(trace.TerminalClientCanceled, nil)
			return

		case result.FailureKind == proxy.FailureClientWrite:
			_ = s.Runtime.RecordUsageOnly(recordCtx, upstream.ID, result.Usage, result.Metrics)
			if probeClaimed {
				_ = s.Runtime.ReleaseHalfOpenProbe(recordCtx, upstream.ID)
			}
			totalUsage = result.Usage
			outcome.ErrorKind = proxy.FailureClientWrite
			outcome.RetryDecision = trace.DecisionStop
			outcome.RetryReason = trace.RetryReasonCommitted
			recorder.AttemptEnd(attemptSeq, outcome)
			cancelRecord()
			entry.Status = result.Status
			entry.Error = proxy.FailureClientWrite
			recorder.Terminate(trace.TerminalClientCanceled, nil)
			return

		case result.FailureKind == proxy.FailureResponseInterrupted || result.FailureKind == proxy.FailureStreamIdleTimeout:
			// 已提交的断流/空闲超时：绝不切换上游，进入 upstream_error。
			// 但流内语义为客户端自身请求错误（400/413/422，如上下文超长）时保持上游健康中立：
			// 只记已知用量，不增失败次数、不触发冷却（与 4xx 透传健康中立契约一致）。
			failureReason := runtime.CooldownReasonTransport
			if result.FailureKind == proxy.FailureStreamIdleTimeout {
				failureReason = runtime.CooldownReasonStreamIdle
			} else if result.StreamErrorStatus != 0 {
				if sr := runtime.CooldownReasonForStatus(result.StreamErrorStatus, false); sr != "" {
					failureReason = sr
				}
			}
			if result.Billing && failureReason == "" {
				failureReason = runtime.CooldownReasonRateLimit
			}
			var coolingUntil *time.Time
			if result.FailureKind == proxy.FailureResponseInterrupted && isClientErrorSemanticStatus(result.StreamErrorStatus) {
				_ = s.Runtime.RecordUsageOnly(recordCtx, upstream.ID, result.Usage, result.Metrics)
				if probeClaimed {
					_ = s.Runtime.ReleaseHalfOpenProbe(recordCtx, upstream.ID)
				}
			} else {
				coolingUntil, _ = s.Runtime.RecordCommittedFailureWithContext(recordCtx, upstream.ID, result.Usage, result.Metrics, result.RetryAfter,
					runtime.FailureContext{Reason: failureReason, StartedAt: attemptStarted, CredentialFP: credentialFP,
						CooldownFloor: failureCooldownFloor(result, retryPolicyCfg)})
			}
			cancelRecord()
			totalUsage = result.Usage
			kind := proxy.FailureResponseInterrupted
			retryReason := trace.RetryReasonStreamInterrupted
			if result.FailureKind == proxy.FailureStreamIdleTimeout {
				kind = proxy.FailureStreamIdleTimeout
				retryReason = trace.RetryReasonStreamIdle
			}
			outcome.ErrorKind = kind
			outcome.Committed = true
			outcome.Cooled = coolingUntil != nil
			outcome.RetryDecision = trace.DecisionStop
			outcome.RetryReason = retryReason
			recorder.AttemptEnd(attemptSeq, outcome)
			entry.Status = result.Status
			entry.Error = kind
			recorder.Terminate(trace.TerminalUpstreamError, nil)
			return

		case result.Committed:
			totalUsage = result.Usage
			switch {
			case result.Status >= http.StatusOK && result.Status < http.StatusMultipleChoices && result.Complete:
				_ = s.Runtime.RecordSuccessWithMetricsAndCredential(recordCtx, upstream.ID, result.Usage, result.Metrics, credentialFP)
				if policy.Mode == domain.OrderStickyFailover && !pinBypassedByCapability {
					// Only a complete 2xx response can move the pin. The response is
					// already committed, so persistence failures are logged only.
					_ = s.Store.PinActiveUpstream(recordCtx, policy.ID, adapter.Protocol(), upstream.ID)
				}
				// Only persist session-affinity pins when this candidate order was actually
				// produced by session_affinity (main mode or session_affinity fallback branch).
				// A rule-hit or non-affinity fallback order must not write session pins.
				if affinityPinKey != "" && selected.SessionKeyFound {
					s.affinityPinStore().EstablishOrTouch(recordCtx, affinityPinKey, upstream.ID, affinityPinTTL)
				}
				outcome.RetryDecision = trace.DecisionStop
				outcome.RetryReason = trace.RetryReasonSuccess
				recorder.AttemptEnd(attemptSeq, outcome)
				cancelRecord()
				entry.Status = result.Status
				entry.Error = ""
				recorder.Terminate(trace.TerminalCompleted, nil)
			case result.Status == http.StatusUnauthorized || result.Status == http.StatusForbidden:
				coolingUntil, _ := s.Runtime.RecordCommittedFailureWithContext(recordCtx, upstream.ID, result.Usage, result.Metrics, result.RetryAfter,
					runtime.FailureContext{Reason: runtime.CooldownReasonPermission, StartedAt: attemptStarted, CredentialFP: credentialFP})
				outcome.ErrorKind = "response"
				outcome.Cooled = coolingUntil != nil
				outcome.RetryDecision = trace.DecisionStop
				outcome.RetryReason = trace.RetryReasonNotRetryable
				recorder.AttemptEnd(attemptSeq, outcome)
				cancelRecord()
				entry.Status = result.Status
				entry.Error = ""
				recorder.Terminate(trace.TerminalUpstreamError, nil)
			case result.Status == http.StatusPaymentRequired:
				// 未勾选 status_402 重试而透传 402 时：原样透传给客户端，但记欠费长冷却避免后续请求反复撞。
				coolingUntil, _ := s.Runtime.RecordCommittedFailureWithContext(recordCtx, upstream.ID, result.Usage, result.Metrics, result.RetryAfter,
					runtime.FailureContext{Reason: runtime.CooldownReasonRateLimit, StartedAt: attemptStarted, CredentialFP: credentialFP,
						CooldownFloor: failureCooldownFloor(result, retryPolicyCfg)})
				outcome.ErrorKind = "response"
				outcome.Cooled = coolingUntil != nil
				outcome.RetryDecision = trace.DecisionStop
				outcome.RetryReason = trace.RetryReasonNotRetryable
				recorder.AttemptEnd(attemptSeq, outcome)
				cancelRecord()
				entry.Status = result.Status
				entry.Error = ""
				recorder.Terminate(trace.TerminalUpstreamError, nil)
			case result.Status == http.StatusTooManyRequests || result.Status >= 500 || result.Status == http.StatusRequestTimeout:
				coolingUntil, _ := s.Runtime.RecordCommittedFailureWithContext(recordCtx, upstream.ID, result.Usage, result.Metrics, result.RetryAfter,
					runtime.FailureContext{Reason: runtime.CooldownReasonForStatus(result.Status, false), StartedAt: attemptStarted, CredentialFP: credentialFP,
						CooldownFloor: failureCooldownFloor(result, retryPolicyCfg)})
				outcome.ErrorKind = "response"
				outcome.Cooled = coolingUntil != nil
				outcome.RetryDecision = trace.DecisionStop
				outcome.RetryReason = trace.RetryReasonNotRetryable
				recorder.AttemptEnd(attemptSeq, outcome)
				cancelRecord()
				entry.Status = result.Status
				entry.Error = ""
				recorder.Terminate(trace.TerminalUpstreamError, nil)
			default:
				// 普通 4xx 透传：只计消耗，不触发冷却。
				_ = s.Runtime.RecordUsageOnly(recordCtx, upstream.ID, result.Usage, result.Metrics)
				if probeClaimed {
					_ = s.Runtime.ReleaseHalfOpenProbe(recordCtx, upstream.ID)
				}
				outcome.RetryDecision = trace.DecisionStop
				outcome.RetryReason = trace.RetryReasonNotRetryable
				recorder.AttemptEnd(attemptSeq, outcome)
				cancelRecord()
				entry.Status = result.Status
				entry.Error = ""
				recorder.Terminate(trace.TerminalCompleted, nil)
			}
			return
		}

		// 未提交失败：冷却/健康记账与 retry_on 解耦，无论是否切换都先记失败。
		responded := result.Status != 0
		retryAllowed := (result.Transport && retryPolicy.Transport) || (responded && retryPolicy.RetryStatus(result.Status))
		if result.BadBody {
			retryAllowed = retryPolicy.BadBody
		}
		if result.ForceRetry != nil {
			retryAllowed = *result.ForceRetry
		}
		var retryAfter *time.Time
		if responded {
			retryAfter = result.RetryAfter
		}
		effStatus := result.Status
		if result.BadBody && result.BadBodyStatus != 0 {
			effStatus = result.BadBodyStatus
		}
		cooldownReason := runtime.CooldownReasonForStatus(effStatus, result.Transport || !responded)
		clientBadBody := result.BadBody && isClientErrorSemanticStatus(result.BadBodyStatus)
		if result.Billing {
			cooldownReason = runtime.CooldownReasonRateLimit
		} else if result.BadBody && !clientBadBody && cooldownReason == "" {
			cooldownReason = runtime.CooldownReasonUpstream5xx
		}
		var coolingUntil *time.Time
		if clientBadBody {
			// 200 内嵌客户端请求错误（如上下文超长）：仍允许切换到其它上游（不同供应商上下文上限可能不同），
			// 但对当前上游健康中立——不计失败、不冷却。
			_ = s.Runtime.RecordUsageOnly(recordCtx, upstream.ID, result.Usage, result.Metrics)
			if probeClaimed {
				_ = s.Runtime.ReleaseHalfOpenProbe(recordCtx, upstream.ID)
			}
		} else {
			coolingUntil, _ = s.Runtime.RecordFailureWithContext(recordCtx, upstream.ID, result.Usage, result.Metrics, retryAfter, responded,
				runtime.FailureContext{Reason: cooldownReason, StartedAt: attemptStarted, CredentialFP: credentialFP,
					CooldownFloor: failureCooldownFloor(result, retryPolicyCfg)})
		}
		cancelRecord()
		outcome.Cooled = coolingUntil != nil
		outcome.ErrorKind = "response"
		if result.Transport || !responded {
			outcome.ErrorKind = "transport"
		} else if result.BadBody {
			outcome.ErrorKind = "bad_body"
		}
		permanentFailure := effStatus == http.StatusUnauthorized || effStatus == http.StatusForbidden ||
			effStatus == http.StatusPaymentRequired || result.Billing
		if permanentFailure {
			permanentExcluded[upstream.ID] = true
		}
		atCap := maxAttempts > 0 && entry.Attempts >= maxAttempts
		remainingCount := 0
		for _, candidate := range selected.Candidates {
			if candidate.Upstream.ID != upstream.ID && !tried[candidate.Upstream.ID] && !unavailable[candidate.Upstream.ID] {
				remainingCount++
			}
		}
		hasNext := remainingCount > 0
		failureReason := trace.RetryReasonTransport
		if result.BadBody {
			failureReason = "bad_response_body"
		} else if result.Status >= 500 {
			failureReason = trace.RetryReasonStatus5xx
		} else if result.Status != 0 {
			failureReason = "status_" + strconv.Itoa(result.Status)
		}

		failureCategory := domain.RetryConditionCategory(result.Transport || !responded, effStatus)
		if result.Billing {
			failureCategory = domain.RetryCategoryRateLimit
		} else if result.BadBody && !clientBadBody && failureCategory == "" {
			failureCategory = domain.RetryCategoryServerError
		}
		conditionAllowed := retryPolicyCfg == nil ||
			retryPolicyCfg.ConditionRetryAllowed(failureCategory, conditionRetries[failureCategory])
		isRateLimitLike := failureCategory == domain.RetryCategoryRateLimit
		if isRateLimitLike {
			consecutiveRateLimits++
		} else {
			consecutiveRateLimits = 0
		}

		// Second pass: only transient failures (429/408/5xx/transport/bad body) may
		// revisit already-tried non-permanent upstreams once all candidates were
		// tried, strictly within max_attempts and per-condition budgets. 401/402/403
		// and billing failures are never revisited.
		if !hasNext && maxAttempts > 0 && retryAllowed && conditionAllowed && !atCap &&
			retryPolicyCfg.AllowSecondPassEnabled() && !permanentFailure &&
			failureCategory != "" && failureCategory != domain.RetryCategoryAuth {
			secondPassExcluded := make(map[string]bool, len(permanentExcluded)+len(unavailable))
			for id := range permanentExcluded {
				secondPassExcluded[id] = true
			}
			for id := range unavailable {
				secondPassExcluded[id] = true
			}
			probe := router.Select(route, states, adapter.Protocol(), secondPassExcluded, options)
			if probe.Err == nil && len(probe.Candidates) > 0 {
				tried = make(map[string]bool, len(permanentExcluded))
				for id := range permanentExcluded {
					tried[id] = true
				}
				hasNext = true
			}
		}

		switch {
		case retryAllowed && conditionAllowed && !atCap && hasNext:
			outcome.RetryDecision = trace.DecisionRetry
			outcome.RetryReason = failureReason
			recorder.AttemptEnd(attemptSeq, outcome)
			if retryPolicyCfg != nil && failureCategory != "" {
				conditionRetries[failureCategory]++
			}
			backoffMS := policy.EffectiveStrategy().Config.RetryBackoffMS * entry.Attempts
			if backoffMS > 5000 {
				backoffMS = 5000
			}
			backoff := time.Duration(backoffMS) * time.Millisecond
			if retryPolicyCfg != nil {
				backoff = retryPolicyCfg.NextBackoff(backoffMS, entry.Attempts, failureCategory, retryAfter, time.Now(), mathrand.Float64())
			}
			// Anti-thundering-herd guard: the first rate-limit switch stays fast
			// (zero delay to an independent healthy vendor), but consecutive
			// rate-limit failures (shared quota or all-pool saturation) enforce a
			// bounded progressive minimum wait instead of 0ms storming candidates.
			if backoff == 0 && isRateLimitLike && consecutiveRateLimits >= 2 {
				maxWaitMS := domain.DefaultRetryMaxWaitMS
				if retryPolicyCfg != nil && retryPolicyCfg.MaxWaitMS > 0 {
					maxWaitMS = retryPolicyCfg.MaxWaitMS
				}
				waitMS := 300 * (consecutiveRateLimits - 1)
				if waitMS > maxWaitMS {
					waitMS = maxWaitMS
				}
				backoff = time.Duration(waitMS) * time.Millisecond
			}
			s.pushRetryDecision(route.Downstream.Name, upName, policy.Name, entry.Attempts+1, maxAttempts, backoff, responded, result.Status, failureReason, requestID)
			if backoff > 0 {
				timer := time.NewTimer(backoff)
				select {
				case <-timer.C:
				case <-r.Context().Done():
					timer.Stop()
					entry.Status = 0
					entry.Error = "client_canceled"
					recorder.Terminate(trace.TerminalClientCanceled, nil)
					return
				}
			}
			continue
		case !retryAllowed:
			outcome.RetryDecision = trace.DecisionStop
			outcome.RetryReason = trace.RetryReasonNotRetryable
			recorder.AttemptEnd(attemptSeq, outcome)
			writeError(http.StatusServiceUnavailable, string(apperr.NoAvailableUpstream), "no available upstream for this protocol")
			return
		case !conditionAllowed:
			outcome.RetryDecision = trace.DecisionStop
			outcome.RetryReason = trace.RetryReasonConditionMaxRetry
			recorder.AttemptEnd(attemptSeq, outcome)
			recorder.Terminate(trace.TerminalMaxAttempts, nil)
			writeError(http.StatusServiceUnavailable, string(apperr.NoAvailableUpstream), "no available upstream for this protocol")
			return
		case atCap:
			outcome.RetryDecision = trace.DecisionStop
			outcome.RetryReason = trace.RetryReasonMaxAttempts
			recorder.AttemptEnd(attemptSeq, outcome)
			recorder.Terminate(trace.TerminalMaxAttempts, nil)
			writeError(http.StatusServiceUnavailable, string(apperr.NoAvailableUpstream), "no available upstream for this protocol")
			return
		default:
			outcome.RetryDecision = trace.DecisionStop
			outcome.RetryReason = trace.RetryReasonNoCandidates
			recorder.AttemptEnd(attemptSeq, outcome)
			recorder.Terminate(trace.TerminalNoCandidates, nil)
			writeError(http.StatusServiceUnavailable, string(apperr.NoAvailableUpstream), "no available upstream for this protocol")
			return
		}
	}
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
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

// failureCooldownFloor computes the immediate minimum cooldown override for
// billing/quota exhaustion (HTTP 402 or billing keywords) and explicit minimum
// 429 cooldown windows. A zero duration means no floor override.
// isClientErrorSemanticStatus reports semantic error codes caused by the client's
// own request input (e.g. context_length_exceeded, oversized request) rather than
// upstream health. Auth (401/403) and rate/billing (429/402) statuses are excluded.
func isClientErrorSemanticStatus(status int) bool {
	return status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge || status == http.StatusUnprocessableEntity
}

func failureCooldownFloor(result proxy.Result, rp *domain.RetryPolicyConfig) time.Duration {
	var floor time.Duration
	effStatus := result.Status
	if result.BadBody && result.BadBodyStatus != 0 {
		effStatus = result.BadBodyStatus
	}
	if result.Billing || effStatus == http.StatusPaymentRequired {
		floor = rp.BillingCooldownDuration()
	}
	if effStatus == http.StatusTooManyRequests {
		if rl := rp.RateLimitMinCooldown(); rl > floor {
			floor = rl
		}
	}
	return floor
}

func retryPolicyFor(policy domain.Policy) proxy.RetryPolicy {
	retry := proxy.RetryPolicy{Statuses: make(map[int]bool), BadBody: true, XShouldRetry: true}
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
		case domain.RetryStatus402:
			retry.Statuses[http.StatusPaymentRequired] = true
		case domain.RetryStatus409:
			retry.Statuses[http.StatusConflict] = true
		case domain.RetryStatus404:
			retry.Statuses[http.StatusNotFound] = true
		case domain.RetryStatus5xx:
			retry.Status5xx = true
		}
	}
	if ranges, err := domain.ParseStatusCodeRanges(policy.EffectiveStrategy().Config.RetryStatusRanges); err == nil {
		retry.StatusRanges = ranges
	}
	return retry
}

func maxAttemptsFor(policy domain.Policy) int {
	return policy.EffectiveStrategy().Config.MaxAttempts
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
