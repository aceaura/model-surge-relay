// Package httpapi assembles the standalone gateway, management API and health check.
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/store"
)

type Server struct {
	Gateway            http.Handler
	Admin              http.Handler
	Store              *store.Store
	Cache              *cache.Cache
	ConfigurationReady bool
	Metrics            http.Handler
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/v1/", s.Gateway)
	mux.Handle("/admin/", s.Admin)
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /livez", s.livez)
	if s.Metrics != nil {
		mux.Handle("GET /metrics", s.Metrics)
	}
	return mux
}

// AdminHandler exposes only the management plane and its health check. Metrics
// follows healthz in being unauthenticated on the management listener.
func (s *Server) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/admin/", s.Admin)
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /livez", s.livez)
	if s.Metrics != nil {
		mux.Handle("GET /metrics", s.Metrics)
	}
	return mux
}

// GatewayHandler exposes only the client protocol plane and its health check.
func (s *Server) GatewayHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/v1/", s.Gateway)
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /livez", s.livez)
	return mux
}

// livez reports process liveness only and never queries PostgreSQL or Redis.
func (s *Server) livez(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "process": true})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	database := false
	if s.Store != nil {
		dbCtx, cancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
		database = s.Store.Ping(dbCtx) == nil
		cancel()
	}
	cacheCtx, cacheCancel := context.WithTimeout(r.Context(), time.Second)
	cacheReady := s.Cache.Ready(cacheCtx)
	cacheCancel()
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
