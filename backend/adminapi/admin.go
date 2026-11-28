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
	mux.HandleFunc("GET /admin/groups", s.listGroups)
	mux.HandleFunc("POST /admin/groups", s.createGroup)
	mux.HandleFunc("GET /admin/groups/{id}", s.getGroup)
	mux.HandleFunc("PUT /admin/groups/{id}", s.updateGroup)
	mux.HandleFunc("DELETE /admin/groups/{id}", s.deleteGroup)
	mux.HandleFunc("GET /admin/groups/{id}/members", s.listMembers)
	mux.HandleFunc("PUT /admin/groups/{id}/members", s.replaceMembers)
	mux.HandleFunc("POST /admin/groups/{id}/dry-run", s.dryRun)
	mux.HandleFunc("GET /admin/runtime", s.listRuntime)
	mux.HandleFunc("DELETE /admin/runtime/{member_id}", s.resetRuntime)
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
	return strings.TrimSpace(raw[len(prefix):])
}

type groupBody struct {
	ID        string    `json:"id,omitempty"`
	Name      string    `json:"name"`
	Note      string    `json:"note"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

func (s *Server) listGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.Store.ListGroups(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

func (s *Server) createGroup(w http.ResponseWriter, r *http.Request) {
	var body groupBody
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
	var body groupBody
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

func (s *Server) listMembers(w http.ResponseWriter, r *http.Request) {
	members, err := s.Store.ListMembers(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": memberReads(members)})
}

type membersBody struct {
	Members []domain.MemberInput `json:"members"`
}

func (s *Server) replaceMembers(w http.ResponseWriter, r *http.Request) {
	var body membersBody
	if !decode(w, r, &body) {
		return
	}
	members, err := s.Store.ReplaceMembers(r.Context(), r.PathValue("id"), body.Members)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": memberReads(members)})
}

func memberReads(members []domain.Member) []domain.MemberRead {
	out := make([]domain.MemberRead, 0, len(members))
	for _, member := range members {
		out = append(out, member.Read())
	}
	return out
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
	group, err := s.Store.GetGroup(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !group.Enabled {
		writeError(w, apperr.New(apperr.Disabled, "group is disabled"))
		return
	}
	members, err := s.Store.ListMembers(r.Context(), group.ID)
	if err != nil {
		writeError(w, err)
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
	selection := router.Select(group, members, states, body.Protocol, tried)
	type candidate struct {
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		Protocol    domain.Protocol `json:"protocol"`
		NativeModel string          `json:"native_model"`
		Position    int             `json:"position"`
	}
	candidates := make([]candidate, 0, len(selection.Candidates))
	for _, item := range selection.Candidates {
		m := item.Member
		candidates = append(candidates, candidate{ID: m.ID, Name: m.Name, Protocol: m.Protocol, NativeModel: m.NativeModel, Position: m.Position})
	}
	excluded := make([]router.Excluded, 0, len(selection.Excluded))
	excluded = append(excluded, selection.Excluded...)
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
	if err := s.Runtime.ResetHealth(r.Context(), r.PathValue("member_id")); err != nil {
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
