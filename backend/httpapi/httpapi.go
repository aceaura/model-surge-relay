// Package httpapi assembles the standalone gateway, management API and health check.
package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/store"
)

type Server struct {
	Gateway            http.Handler
	Admin              http.Handler
	Store              *store.Store
	Cache              *cache.Cache
	ConfigurationReady bool
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/v1/", s.Gateway)
	mux.Handle("/admin/", s.Admin)
	mux.HandleFunc("GET /healthz", s.health)
	return mux
}

// AdminHandler exposes only the management plane and its health check.
func (s *Server) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/admin/", s.Admin)
	mux.HandleFunc("GET /healthz", s.health)
	return mux
}

// GatewayHandler exposes only the client protocol plane and its health check.
func (s *Server) GatewayHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/v1/", s.Gateway)
	mux.HandleFunc("GET /healthz", s.health)
	return mux
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	database := s.Store.Ping(r.Context()) == nil
	cacheReady := s.Cache.Ready(r.Context())
	ready := database && s.ConfigurationReady
	status := http.StatusOK
	state := "ok"
	if !ready {
		status = http.StatusServiceUnavailable
		state = "unavailable"
	}
	writeJSON(w, status, map[string]any{
		"status": state, "ready": ready, "process": true,
		"database": database, "configuration": s.ConfigurationReady, "cache": cacheReady,
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
