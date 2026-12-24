// Package adminapi serves the authenticated Relay management contract.
package adminapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aceaura/model-surge-relay/backend/chat"
	"github.com/aceaura/model-surge-relay/backend/config"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	"github.com/aceaura/model-surge-relay/backend/settings"
	"github.com/aceaura/model-surge-relay/backend/svclog"
	"github.com/aceaura/model-surge-relay/backend/trace"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/capability"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/router"
	"github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/selection"
	"github.com/aceaura/model-surge-relay/backend/store"
)

type Server struct {
	Store       *store.Store
	Runtime     *runtime.Manager
	AdminKey    string
	Settings    *settings.Service
	Config      *config.Config
	Logs        *reqlog.Repo
	ServiceLogs *svclog.Ring
	Chat        *chat.Service
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/upstreams", s.listUpstreams)
	mux.HandleFunc("POST /admin/upstreams", s.createUpstream)
	mux.HandleFunc("GET /admin/upstreams/{id}", s.getUpstream)
	mux.HandleFunc("PUT /admin/upstreams/{id}", s.updateUpstream)
	mux.HandleFunc("PATCH /admin/upstreams/{id}/enabled", s.setUpstreamEnabled)
	mux.HandleFunc("DELETE /admin/upstreams/{id}", s.deleteUpstream)

	mux.HandleFunc("GET /admin/policies", s.listPolicies)
	mux.HandleFunc("POST /admin/policies", s.createPolicy)
	mux.HandleFunc("GET /admin/policies/{id}", s.getPolicy)
	mux.HandleFunc("PUT /admin/policies/{id}", s.updatePolicy)
	mux.HandleFunc("DELETE /admin/policies/{id}", s.deletePolicy)

	mux.HandleFunc("GET /admin/downstreams", s.listDownstreams)
	mux.HandleFunc("POST /admin/downstreams", s.createDownstream)
	mux.HandleFunc("GET /admin/downstreams/{id}", s.getDownstream)
	mux.HandleFunc("PUT /admin/downstreams/{id}", s.updateDownstream)
	mux.HandleFunc("DELETE /admin/downstreams/{id}", s.deleteDownstream)
	mux.HandleFunc("POST /admin/downstreams/{id}/dry-run", s.dryRun)

	mux.HandleFunc("GET /admin/runtime", s.listRuntime)
	mux.HandleFunc("DELETE /admin/runtime/{upstream_id}", s.resetRuntime)
	s.registerSystemRoutes(mux)
	return requireBearer(s.AdminKey, mux)
}

func requireBearer(key string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		presented := bearer(r)
		valid := key != "" && presented != "" && subtle.ConstantTimeCompare([]byte(key), []byte(presented)) == 1
		if !valid {
			writeError(w, apperr.New(apperr.Unauthorized, "unauthorized"))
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
	return raw[len(prefix):]
}

// Independent upstream CRUD.
func (s *Server) listUpstreams(w http.ResponseWriter, r *http.Request) {
	upstreams, err := s.Store.ListUpstreams(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"upstreams": upstreamReads(upstreams)})
}

func (s *Server) createUpstream(w http.ResponseWriter, r *http.Request) {
	var input domain.UpstreamInput
	if !decode(w, r, &input) {
		return
	}
	upstream, err := s.Store.CreateUpstream(r.Context(), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, upstream.Read())
}

func (s *Server) getUpstream(w http.ResponseWriter, r *http.Request) {
	upstream, err := s.Store.GetUpstream(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, upstream.Read())
}

func (s *Server) updateUpstream(w http.ResponseWriter, r *http.Request) {
	var input domain.UpstreamInput
	if !decode(w, r, &input) {
		return
	}
	upstream, err := s.Store.UpdateUpstream(r.Context(), r.PathValue("id"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, upstream.Read())
}

func (s *Server) setUpstreamEnabled(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if !decode(w, r, &body) {
		return
	}
	upstream, err := s.Store.SetUpstreamEnabled(r.Context(), r.PathValue("id"), body.Enabled)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, upstream.Read())
}

func (s *Server) deleteUpstream(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.DeleteUpstream(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func upstreamReads(upstreams []domain.Upstream) []domain.UpstreamRead {
	out := make([]domain.UpstreamRead, 0, len(upstreams))
	for _, upstream := range upstreams {
		out = append(out, upstream.Read())
	}
	return out
}

// Policy aggregate CRUD. Member order is the upstreams array order.
func (s *Server) listPolicies(w http.ResponseWriter, r *http.Request) {
	policies, err := s.Store.ListPolicies(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"policies": policies})
}

func (s *Server) createPolicy(w http.ResponseWriter, r *http.Request) {
	var input domain.PolicyInput
	if !decode(w, r, &input) {
		return
	}
	policy, err := s.Store.CreatePolicy(r.Context(), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, policy.Read())
}

func (s *Server) getPolicy(w http.ResponseWriter, r *http.Request) {
	policy, err := s.Store.GetPolicy(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, policy.Read())
}

func (s *Server) updatePolicy(w http.ResponseWriter, r *http.Request) {
	var input domain.PolicyInput
	if !decode(w, r, &input) {
		return
	}
	policy, err := s.Store.UpdatePolicy(r.Context(), r.PathValue("id"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, policy.Read())
}

type downstreamReference struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type policyDeleteDetails struct {
	Downstreams []downstreamReference `json:"downstreams"`
}

type adminError struct {
	*apperr.Error
	Details *policyDeleteDetails `json:"details,omitempty"`
}

func (s *Server) deletePolicy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.Store.DeletePolicy(r.Context(), id); err != nil {
		var referenceError *store.PolicyReferenceError
		if errors.As(err, &referenceError) {
			references := make([]downstreamReference, 0, len(referenceError.Downstreams))
			for _, downstream := range referenceError.Downstreams {
				references = append(references, downstreamReference{ID: downstream.ID, Name: downstream.Name})
			}
			e := apperr.From(err)
			writeJSON(w, apperr.Status(e.Code), map[string]any{"error": adminError{
				Error: e, Details: &policyDeleteDetails{Downstreams: references},
			}})
			return
		}
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Public downstream model CRUD with exactly one policy reference.
type downstreamBody struct {
	Name     string `json:"name"`
	Note     string `json:"note"`
	Enabled  bool   `json:"enabled"`
	PolicyID string `json:"policy_id"`
}

type downstreamPolicySummary struct {
	Name          string                `json:"name"`
	Mode          domain.SelectionOrder `json:"mode"`
	UpstreamCount int                   `json:"upstream_count"`
}

type downstreamRead struct {
	domain.Downstream
	Policy downstreamPolicySummary `json:"policy"`
}

func newDownstreamRead(downstream domain.Downstream, route domain.Route) downstreamRead {
	return downstreamRead{
		Downstream: downstream,
		Policy: downstreamPolicySummary{
			Name: route.Policy.Policy.Name, Mode: route.Policy.Policy.Mode,
			UpstreamCount: len(route.Policy.Upstreams),
		},
	}
}

func (s *Server) listDownstreams(w http.ResponseWriter, r *http.Request) {
	downstreams, err := s.Store.ListDownstreams(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	routes, err := s.Store.Routes(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	byID := make(map[string]domain.Route, len(routes))
	for _, route := range routes {
		byID[route.Downstream.ID] = route
	}
	out := make([]downstreamRead, 0, len(downstreams))
	for _, downstream := range downstreams {
		route, ok := byID[downstream.ID]
		if !ok {
			writeError(w, apperr.New(apperr.Internal, "downstream route is unavailable"))
			return
		}
		out = append(out, newDownstreamRead(downstream, route))
	}
	writeJSON(w, http.StatusOK, map[string]any{"downstreams": out})
}

func (s *Server) createDownstream(w http.ResponseWriter, r *http.Request) {
	var body downstreamBody
	if !decode(w, r, &body) {
		return
	}
	downstream, err := s.Store.CreateDownstream(r.Context(), body.Name, body.Note, body.Enabled, body.PolicyID)
	if err != nil {
		writeError(w, err)
		return
	}
	route, err := s.Store.RouteByID(r.Context(), downstream.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, newDownstreamRead(downstream, route))
}

func (s *Server) getDownstream(w http.ResponseWriter, r *http.Request) {
	downstream, err := s.Store.GetDownstream(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	route, err := s.Store.RouteByID(r.Context(), downstream.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, newDownstreamRead(downstream, route))
}

func (s *Server) updateDownstream(w http.ResponseWriter, r *http.Request) {
	var body downstreamBody
	if !decode(w, r, &body) {
		return
	}
	downstream, err := s.Store.UpdateDownstream(r.Context(), r.PathValue("id"), body.Name, body.Note, body.Enabled, body.PolicyID)
	if err != nil {
		writeError(w, err)
		return
	}
	route, err := s.Store.RouteByID(r.Context(), downstream.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, newDownstreamRead(downstream, route))
}

func (s *Server) deleteDownstream(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.DeleteDownstream(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) dryRun(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Protocol domain.Protocol   `json:"protocol"`
		TriedIDs []string          `json:"tried_ids,omitempty"`
		Headers  map[string]string `json:"headers,omitempty"`
		Body     json.RawMessage   `json:"body,omitempty"`
		Seed     int64             `json:"seed,omitempty"`
	}
	if !decode(w, r, &input) {
		return
	}
	if !input.Protocol.Valid() {
		writeError(w, apperr.Field(apperr.InvalidRequest, "protocol", "unknown protocol"))
		return
	}
	route, err := s.Store.RouteByID(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !route.Downstream.Enabled {
		writeError(w, apperr.New(apperr.Disabled, "downstream is disabled"))
		return
	}
	raw := input.Body
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	var bodyMap map[string]any
	if err := json.Unmarshal(raw, &bodyMap); err != nil || bodyMap == nil {
		writeError(w, apperr.Field(apperr.InvalidRequest, "body", "invalid native request body"))
		return
	}
	if model, ok := bodyMap["model"].(string); !ok || model == "" {
		bodyMap["model"] = route.Downstream.Name
	}
	raw, err = json.Marshal(bodyMap)
	if err != nil {
		writeError(w, apperr.New(apperr.Internal, "build dry-run request"))
		return
	}
	_, stream, err := protocol.For(input.Protocol).ParseRequest(raw)
	if err != nil {
		writeError(w, apperr.Field(apperr.InvalidRequest, "body", "invalid native request body"))
		return
	}
	headers := make(http.Header, len(input.Headers))
	for name, value := range input.Headers {
		headers.Set(name, value)
	}
	policy := route.Policy.Policy
	var affinity *selection.AffinityConfig
	if policy.Config != nil {
		affinity = policy.Config.Affinity
	}
	facts, err := gateway.BuildRequestFactsChecked(raw, input.Protocol, stream, headers, affinity)
	if err != nil {
		writeError(w, apperr.Field(apperr.InvalidRequest, "body", "invalid request capability fields"))
		return
	}
	states, err := s.Runtime.States(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	windows, err := s.Runtime.CurrentUsageWindows(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	effective := policy.EffectiveStrategy()
	options := router.SelectionOptions{
		Seed: input.Seed, Request: facts, Inflight: s.Runtime.InflightSnapshot(),
		Usage: dryRunUsageSnapshot(windows), Explain: true,
	}
	if policy.Mode == domain.OrderStickyFailover {
		options.ActiveUpstreamID, err = s.Store.ActiveUpstream(r.Context(), policy.ID, input.Protocol)
		if err != nil {
			writeError(w, err)
			return
		}
	}
	if router.NeedsOffset(policy, facts) {
		// CurrentOffset is deliberately read-only: dry-run never reserves or
		// advances scheduling state and never contacts an upstream.
		options.Offset, err = s.Store.CurrentOffset(r.Context(), policy.ID, input.Protocol)
		if err != nil {
			writeError(w, err)
			return
		}
	}
	tried := make(map[string]bool, len(input.TriedIDs))
	for _, id := range input.TriedIDs {
		tried[id] = true
	}
	_, plans, capableIDs := gateway.StaticCapabilityPlan(route, input.Protocol, facts.Requirements, facts.Body)
	capabilityRejected := gateway.ProtocolEligibleCount(route, input.Protocol) > 0 && len(capableIDs) == 0
	type planPreview struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		PlanStatus string `json:"plan_status"`
		Mode       string `json:"mode,omitempty"`
		Effective  string `json:"effective,omitempty"`
		Adjusted   bool   `json:"adjusted"`
	}
	previews := make([]planPreview, 0, len(route.Policy.Upstreams))
	for _, edge := range route.Policy.Upstreams {
		plan, ok := plans[edge.Upstream.ID]
		status := capability.StatusUnsupported
		if ok {
			status = plan.Status
		}
		previews = append(previews, planPreview{
			ID: edge.Upstream.ID, Name: edge.Upstream.Name, PlanStatus: string(status),
			Mode: plan.Mode, Effective: plan.EffectiveInfo, Adjusted: plan.Adjusted,
		})
	}
	selected := router.Select(route, states, input.Protocol, tried, options)
	if selected.Err != nil {
		writeError(w, apperr.New(apperr.NoAvailableUpstream, "no available upstream for this protocol"))
		return
	}
	type candidate struct {
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		Protocol    domain.Protocol `json:"protocol"`
		NativeModel string          `json:"native_model"`
		Position    int             `json:"position"`
		Active      bool            `json:"active"`
		Weight      int             `json:"weight"`
		Inflight    int64           `json:"inflight"`
		PolicyID    string          `json:"policy_id"`
		PolicyName  string          `json:"policy_name"`
	}
	candidates := make([]candidate, 0, len(selected.Candidates))
	for _, item := range selected.Candidates {
		upstream := item.Upstream
		candidates = append(candidates, candidate{
			ID: upstream.ID, Name: upstream.Name, Protocol: upstream.Protocol,
			NativeModel: upstream.NativeModel, Position: item.UpstreamPosition, Active: item.Active,
			Weight: item.Weight, Inflight: item.Inflight,
			PolicyID: item.PolicyID, PolicyName: item.PolicyName,
		})
	}
	maxAttempts := effective.Config.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = len(candidates)
	}
	excluded := append([]router.Excluded{}, selected.Excluded...)
	traceRecord := trace.RecordDryRun(route, input.Protocol, facts, trace.RetrySummaryFromStrategy(effective.Config),
		effective.Config.MaxAttempts, options.Offset, input.Seed, options.ActiveUpstreamID, router.NeedsOffset(policy, facts), selected, time.Now(), capabilityRejected)
	requirementsSummary := map[string]any{
		"has_images": facts.Requirements.HasImages, "image_count": facts.Requirements.ImageCount,
		"effort_kind": facts.Requirements.EffortKind, "effort_name": facts.Requirements.EffortName,
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"requirements": requirementsSummary, "requirements_satisfied": !capabilityRejected, "plan_preview": previews,
		"policy_id": policy.ID, "policy_name": policy.Name, "mode": policy.Mode,
		"effective_order": effective.Mode, "max_attempts": maxAttempts,
		"offset": options.Offset, "seed": input.Seed, "active_upstream_id": options.ActiveUpstreamID,
		"matched_rule": selected.MatchedRule, "session_key_found": selected.SessionKeyFound,
		"candidates": candidates, "excluded": excluded, "scores": selected.Scores,
		"fallback": selected.Fallback, "trace": traceRecord,
	})
}

func dryRunUsageSnapshot(windows map[string]runtime.UsageWindows) map[string]selection.UsageWindows {
	snapshot := make(map[string]selection.UsageWindows, len(windows))
	for upstreamID, window := range windows {
		usage := selection.UsageWindows{}
		if window.Minute != nil {
			usage.MinuteRequests = window.Minute.RequestCount
			usage.MinuteTokens = dryRunWindowTokens(*window.Minute)
		}
		if window.Day != nil {
			usage.DayRequests = window.Day.RequestCount
			usage.DayTokens = dryRunWindowTokens(*window.Day)
		}
		snapshot[upstreamID] = usage
	}
	return snapshot
}

func dryRunWindowTokens(usage domain.Usage) int64 {
	return usage.InputTokens + usage.OutputTokens
}

func (s *Server) listRuntime(w http.ResponseWriter, r *http.Request) {
	views, err := s.Runtime.List(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runtime": views})
}

func (s *Server) resetRuntime(w http.ResponseWriter, r *http.Request) {
	if err := s.Runtime.ResetHealth(r.Context(), r.PathValue("upstream_id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decode(w http.ResponseWriter, r *http.Request, out any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(out); err != nil {
		writeError(w, apperr.Field(apperr.InvalidRequest, "body", "malformed or invalid JSON body"))
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeError(w, apperr.Field(apperr.InvalidRequest, "body", "body must contain one JSON value"))
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, err error) {
	e := apperr.From(err)
	writeJSON(w, apperr.Status(e.Code), map[string]any{"error": e})
}
