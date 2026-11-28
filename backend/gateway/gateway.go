// Package gateway coordinates authentication, routing, retries and native responses.
package gateway

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/router"
	"github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/store"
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

type Server struct {
	Store      *store.Store
	Runtime    *runtime.Manager
	Client     *http.Client
	GatewayKey string
	Logger     Logger
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	for _, p := range domain.Protocols() {
		adapter := protocol.For(p)
		mux.Handle("POST "+adapter.Path(), requireGatewayKey(s.GatewayKey, adapter, s.Logger,
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				s.serve(w, r, adapter)
			})))
	}
	mux.Handle("GET /v1/models", requireGatewayKey(s.GatewayKey, protocol.For(domain.OpenAIChat), s.Logger, http.HandlerFunc(s.models)))
	return mux
}

func requireGatewayKey(key string, adapter protocol.Adapter, logger Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !matches(key, bearer(r)) {
			started := time.Now()
			adapter.WriteError(w, http.StatusUnauthorized, string(apperr.Unauthorized), "unauthorized")
			if logger != nil {
				requestID, err := domain.NewID()
				if err != nil {
					requestID = "unavailable"
				}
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
	started := time.Now()
	requestID, err := domain.NewID()
	if err != nil {
		requestID = "unavailable"
	}
	entry := LogEntry{RequestID: requestID, Protocol: adapter.Protocol(), Status: http.StatusInternalServerError}
	defer func() {
		entry.Duration = time.Since(started)
		if s.Logger != nil {
			s.Logger.GatewayRequest(entry)
		}
	}()
	writeError := func(status int, code, message string) {
		entry.Status = status
		entry.Error = code
		adapter.WriteError(w, status, code, message)
	}

	raw, err := io.ReadAll(r.Body)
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
	route, err := s.Store.Route(r.Context(), model)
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
	retryPolicy := retryPolicyFor(policy)
	maxAttempts := maxAttemptsFor(policy)
	options := router.SelectionOptions{}
	if router.EffectiveOrder(policy) == domain.OrderRoundRobin {
		// Reserve exactly once for a new client request. Retries reuse this value
		// even though their eligible candidate set shrinks as upstreams are tried.
		options.Offset, err = s.Store.ReserveOffset(r.Context(), policy.ID, adapter.Protocol())
		if err != nil {
			writeError(http.StatusInternalServerError, string(apperr.Internal), "reserve policy offset")
			return
		}
	}

	tried := make(map[string]bool)
	attempt := proxy.Attempt{Client: s.Client, Adapter: adapter, RetryPolicy: retryPolicy}
	for {
		if maxAttempts > 0 && entry.Attempts >= maxAttempts {
			writeError(http.StatusServiceUnavailable, string(apperr.NoAvailableUpstream), "no available upstream for this protocol")
			return
		}
		selection := router.Select(route, states, adapter.Protocol(), tried, options)
		if len(selection.Candidates) == 0 {
			writeError(http.StatusServiceUnavailable, string(apperr.NoAvailableUpstream), "no available upstream for this protocol")
			return
		}
		upstream := selection.Candidates[0].Upstream
		tried[upstream.ID] = true
		entry.Attempts++
		entry.UpstreamID = upstream.ID
		result := attempt.Execute(r.Context(), w, r, upstream, raw, stream)
		if result.Err != nil && !result.Committed {
			if r.Context().Err() != nil {
				entry.Status = 0
				entry.Error = "client_canceled"
				return
			}
			retryAfter := (*time.Time)(nil)
			responded := result.Status != 0
			if responded {
				retryAfter = result.RetryAfter
			}
			if err := s.Runtime.RecordFailure(r.Context(), upstream.ID, retryAfter, responded); err != nil {
				writeError(http.StatusInternalServerError, string(apperr.Internal), "record upstream failure")
				return
			}
			canSwitch := responded || (result.Transport && retryPolicy.Transport)
			if canSwitch {
				continue
			}
			writeError(http.StatusServiceUnavailable, string(apperr.NoAvailableUpstream), "no available upstream for this protocol")
			return
		}
		entry.Status = result.Status
		if result.Committed {
			// The upstream outcome is already real even when the client has gone
			// away. Persist observed usage/count with a short detached context.
			recordCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
			if result.Status >= 200 && result.Status < 300 && result.Complete {
				err = s.Runtime.RecordSuccess(recordCtx, upstream.ID, result.Usage)
			} else {
				err = s.Runtime.RecordFinal(recordCtx, upstream.ID, result.Usage)
			}
			cancel()
			if err != nil {
				entry.Error = "runtime_record_failed"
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

func retryPolicyFor(policy domain.Policy) proxy.RetryPolicy {
	retry := proxy.RetryPolicy{Statuses: make(map[int]bool)}
	for _, condition := range policy.EffectiveStrategy().RetryOn {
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
	return policy.EffectiveStrategy().MaxAttempts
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
		ID        string            `json:"id"`
		Name      string            `json:"name"`
		Object    string            `json:"object"`
		Protocols []domain.Protocol `json:"protocols"`
	}
	out := make([]model, 0)
	for _, route := range routes {
		if !route.Downstream.Enabled {
			continue
		}
		out = append(out, model{ID: route.Downstream.Name, Name: route.Downstream.Name,
			Object: "model", Protocols: router.SupportedProtocols(route)})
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
