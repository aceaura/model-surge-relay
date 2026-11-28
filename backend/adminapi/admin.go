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

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/router"
	"github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/store"
)

type Server struct {
	Store    *store.Store
	Runtime  *runtime.Manager
	AdminKey string
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/upstreams", s.listUpstreams)
	mux.HandleFunc("POST /admin/upstreams", s.createUpstream)
	mux.HandleFunc("GET /admin/upstreams/{id}", s.getUpstream)
	mux.HandleFunc("PUT /admin/upstreams/{id}", s.updateUpstream)
	mux.HandleFunc("DELETE /admin/upstreams/{id}", s.deleteUpstream)

	mux.HandleFunc("GET /admin/groups", s.listGroups)
	mux.HandleFunc("POST /admin/groups", s.createGroup)
	mux.HandleFunc("GET /admin/groups/{id}", s.getGroup)
	mux.HandleFunc("PUT /admin/groups/{id}", s.updateGroup)
	mux.HandleFunc("DELETE /admin/groups/{id}", s.deleteGroup)
	mux.HandleFunc("GET /admin/groups/{id}/upstreams", s.listGroupUpstreams)
	mux.HandleFunc("PUT /admin/groups/{id}/upstreams", s.replaceGroupUpstreams)

	mux.HandleFunc("GET /admin/downstreams", s.listDownstreams)
	mux.HandleFunc("POST /admin/downstreams", s.createDownstream)
	mux.HandleFunc("GET /admin/downstreams/{id}", s.getDownstream)
	mux.HandleFunc("PUT /admin/downstreams/{id}", s.updateDownstream)
	mux.HandleFunc("DELETE /admin/downstreams/{id}", s.deleteDownstream)
	mux.HandleFunc("GET /admin/downstreams/{id}/groups", s.listDownstreamGroups)
	mux.HandleFunc("PUT /admin/downstreams/{id}/groups", s.replaceDownstreamGroups)
	mux.HandleFunc("POST /admin/downstreams/{id}/dry-run", s.dryRun)

	mux.HandleFunc("GET /admin/runtime", s.listRuntime)
	mux.HandleFunc("DELETE /admin/runtime/{upstream_id}", s.resetRuntime)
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

type entityBody struct {
	ID        string    `json:"id,omitempty"`
	Name      string    `json:"name"`
	Note      string    `json:"note"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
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

// Internal group CRUD.
func (s *Server) listGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.Store.ListGroups(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

func (s *Server) createGroup(w http.ResponseWriter, r *http.Request) {
	var body entityBody
	if !decode(w, r, &body) {
		return
	}
	group, err := s.Store.CreateGroup(r.Context(), body.Name, body.Note, body.Enabled)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, group)
}

func (s *Server) getGroup(w http.ResponseWriter, r *http.Request) {
	group, err := s.Store.GetGroup(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, group)
}

func (s *Server) updateGroup(w http.ResponseWriter, r *http.Request) {
	var body entityBody
	if !decode(w, r, &body) {
		return
	}
	group, err := s.Store.UpdateGroup(r.Context(), r.PathValue("id"), body.Name, body.Note, body.Enabled)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, group)
}

func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.DeleteGroup(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listGroupUpstreams(w http.ResponseWriter, r *http.Request) {
	bindings, err := s.Store.ListGroupUpstreams(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": groupUpstreamBindingReads(bindings)})
}

type groupUpstreamsBody struct {
	Bindings []domain.GroupUpstreamBindingInput `json:"bindings"`
}

func (s *Server) replaceGroupUpstreams(w http.ResponseWriter, r *http.Request) {
	var body groupUpstreamsBody
	if !decode(w, r, &body) {
		return
	}
	bindings, err := s.Store.ReplaceGroupUpstreams(r.Context(), r.PathValue("id"), body.Bindings)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": groupUpstreamBindingReads(bindings)})
}

func groupUpstreamBindingReads(bindings []domain.GroupUpstreamBinding) []domain.GroupUpstreamBindingRead {
	out := make([]domain.GroupUpstreamBindingRead, 0, len(bindings))
	for _, binding := range bindings {
		out = append(out, binding.Read())
	}
	return out
}

// Public downstream model CRUD.
func (s *Server) listDownstreams(w http.ResponseWriter, r *http.Request) {
	downstreams, err := s.Store.ListDownstreams(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"downstreams": downstreams})
}

func (s *Server) createDownstream(w http.ResponseWriter, r *http.Request) {
	var body entityBody
	if !decode(w, r, &body) {
		return
	}
	downstream, err := s.Store.CreateDownstream(r.Context(), body.Name, body.Note, body.Enabled)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, downstream)
}

func (s *Server) getDownstream(w http.ResponseWriter, r *http.Request) {
	downstream, err := s.Store.GetDownstream(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, downstream)
}

func (s *Server) updateDownstream(w http.ResponseWriter, r *http.Request) {
	var body entityBody
	if !decode(w, r, &body) {
		return
	}
	downstream, err := s.Store.UpdateDownstream(r.Context(), r.PathValue("id"), body.Name, body.Note, body.Enabled)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, downstream)
}

func (s *Server) deleteDownstream(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.DeleteDownstream(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listDownstreamGroups(w http.ResponseWriter, r *http.Request) {
	bindings, err := s.Store.ListDownstreamGroups(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": bindings})
}

type downstreamGroupsBody struct {
	Bindings []domain.DownstreamGroupBindingInput `json:"bindings"`
}

func (s *Server) replaceDownstreamGroups(w http.ResponseWriter, r *http.Request) {
	var body downstreamGroupsBody
	if !decode(w, r, &body) {
		return
	}
	bindings, err := s.Store.ReplaceDownstreamGroups(r.Context(), r.PathValue("id"), body.Bindings)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": bindings})
}

func (s *Server) dryRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Protocol domain.Protocol `json:"protocol"`
		TriedIDs []string        `json:"tried_ids,omitempty"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !body.Protocol.Valid() {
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
	states, err := s.Runtime.States(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	tried := make(map[string]bool, len(body.TriedIDs))
	for _, id := range body.TriedIDs {
		tried[id] = true
	}
	selection := router.Select(route, states, body.Protocol, tried)
	type candidate struct {
		ID               string          `json:"id"`
		Name             string          `json:"name"`
		Protocol         domain.Protocol `json:"protocol"`
		NativeModel      string          `json:"native_model"`
		Position         int             `json:"position"`
		GroupID          string          `json:"group_id"`
		GroupName        string          `json:"group_name"`
		GroupPosition    int             `json:"group_position"`
		UpstreamPosition int             `json:"upstream_position"`
	}
	candidates := make([]candidate, 0, len(selection.Candidates))
	for _, item := range selection.Candidates {
		upstream := item.Upstream
		candidates = append(candidates, candidate{ID: upstream.ID, Name: upstream.Name,
			Protocol: upstream.Protocol, NativeModel: upstream.NativeModel, Position: item.UpstreamPosition,
			GroupID: item.GroupID, GroupName: item.GroupName, GroupPosition: item.GroupPosition,
			UpstreamPosition: item.UpstreamPosition})
	}
	excluded := append([]router.Excluded{}, selection.Excluded...)
	writeJSON(w, http.StatusOK, map[string]any{"candidates": candidates, "excluded": excluded})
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
