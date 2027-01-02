// Package adminapi serves the authenticated Relay management contract.
package adminapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/aceaura/model-surge-relay/backend/affinitypin"
	"github.com/aceaura/model-surge-relay/backend/chat"
	"github.com/aceaura/model-surge-relay/backend/config"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	"github.com/aceaura/model-surge-relay/backend/settings"
	"github.com/aceaura/model-surge-relay/backend/svclog"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/store"
)

type WriterStatsProvider interface {
	Stats() reqlog.WriterStats
}

// LogDrainer 是清空请求日志前的同步排空能力，*reqlog.Writer 满足它。只实现
// WriterStatsProvider 的替身（测试 stub、未接入写入器）不满足，按原样直接清空。
type LogDrainer interface {
	Drain(context.Context) error
}

type Server struct {
	Store       *store.Store
	Runtime     *runtime.Manager
	AdminKey    string
	Settings    *settings.Service
	Config      *config.Config
	Logs        *reqlog.Repo
	LogWriter   WriterStatsProvider
	ServiceLogs *svclog.Ring
	Chat        *chat.Service
	ProbeRunner UpstreamProbeRunner

	probeOnce            sync.Once
	probeFallback        UpstreamProbeRunner
	AffinityPins         *affinitypin.Store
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

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/upstreams", s.listUpstreams)
	mux.HandleFunc("POST /admin/upstreams", s.createUpstream)
	mux.HandleFunc("POST /admin/upstreams/compatibility-check", s.probeUpstreamDraft)
	mux.HandleFunc("GET /admin/upstreams/{id}", s.getUpstream)
	mux.HandleFunc("PUT /admin/upstreams/{id}", s.updateUpstream)
	mux.HandleFunc("POST /admin/upstreams/{id}/compatibility-check", s.probeSavedUpstream)
	mux.HandleFunc("POST /admin/upstreams/{id}/connectivity-check", s.connectivitySavedUpstream)
	mux.HandleFunc("PATCH /admin/upstreams/{id}/enabled", s.setUpstreamEnabled)
	mux.HandleFunc("DELETE /admin/upstreams/{id}", s.deleteUpstream)

	mux.HandleFunc("GET /admin/policies", s.listPolicies)
	mux.HandleFunc("POST /admin/policies", s.createPolicy)
	mux.HandleFunc("POST /admin/policies/dry-run", s.dryRunPolicy)
	mux.HandleFunc("POST /admin/policies/dry-run-compare", s.dryRunPolicyCompare)
	mux.HandleFunc("POST /admin/policies/dry-run-replay", s.dryRunPolicyReplay)
	mux.HandleFunc("GET /admin/policies/{id}/revisions", s.listPolicyRevisions)
	mux.HandleFunc("GET /admin/policies/{id}/revisions/{revision}", s.getPolicyRevision)
	mux.HandleFunc("POST /admin/policies/{id}/revisions/{revision}/rollback", s.rollbackPolicy)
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
	s.maybeStartUpstreamAutoCheck(upstream.ID)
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
	id := r.PathValue("id")
	prevKnown := false
	prevFP := ""
	if s.Runtime != nil {
		if prev, err := s.Store.GetUpstream(r.Context(), id); err == nil {
			prevKnown = true
			prevFP = domain.CredentialFingerprint(prev.APIKey)
		}
	}
	upstream, err := s.Store.UpdateUpstream(r.Context(), id, input)
	if err != nil {
		writeError(w, err)
		return
	}
	if s.Runtime != nil {
		newFP := domain.CredentialFingerprint(upstream.APIKey)
		if !prevKnown || prevFP != newFP {
			s.Runtime.NoteCredentialChanged(upstream.ID, newFP)
		}
	}
	s.maybeStartUpstreamAutoCheck(upstream.ID)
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
	id := r.PathValue("id")
	if err := s.Store.DeleteUpstream(r.Context(), id); err != nil {
		writeError(w, err)
		return
	}
	// Immediately drop unflushed/pending window queues so a just-deleted upstream
	// cannot turn into permanent FK-failing poison rows tripping the PG breaker.
	if s.Runtime != nil {
		s.Runtime.NoteUpstreamDeleted(id)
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
		if writePolicyError(w, err) {
			return
		}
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
		if writePolicyError(w, err) {
			return
		}
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writePolicyError renders PolicyReferenceError with the downstream references
// list attached under error.details.downstreams.
func writePolicyError(w http.ResponseWriter, err error) bool {
	var referenceError *store.PolicyReferenceError
	if !errors.As(err, &referenceError) {
		return false
	}
	references := make([]downstreamReference, 0, len(referenceError.Downstreams))
	for _, downstream := range referenceError.Downstreams {
		references = append(references, downstreamReference{ID: downstream.ID, Name: downstream.Name})
	}
	e := apperr.From(err)
	writeJSON(w, apperr.Status(e.Code), map[string]any{"error": adminError{
		Error: e, Details: &policyDeleteDetails{Downstreams: references},
	}})
	return true
}

// Public downstream model CRUD with exactly one policy reference.
type downstreamBody struct {
	Name           string `json:"name"`
	Note           string `json:"note"`
	Enabled        bool   `json:"enabled"`
	PolicyID       string `json:"policy_id"`
	RPM            int    `json:"rpm"`
	MaxConcurrency int    `json:"max_concurrency"`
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
	downstream, err := s.Store.CreateDownstreamWithLimits(r.Context(), domain.DownstreamInput{
		Name: body.Name, Note: body.Note, Enabled: body.Enabled, PolicyID: body.PolicyID,
		RPM: body.RPM, MaxConcurrency: body.MaxConcurrency,
	})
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
	downstream, err := s.Store.UpdateDownstreamWithLimits(r.Context(), r.PathValue("id"), domain.DownstreamInput{
		Name: body.Name, Note: body.Note, Enabled: body.Enabled, PolicyID: body.PolicyID,
		RPM: body.RPM, MaxConcurrency: body.MaxConcurrency,
	})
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
