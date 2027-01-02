package adminapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/chat"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	"github.com/aceaura/model-surge-relay/backend/settings"
)

func (s *Server) registerSystemRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/settings", s.getSettings)
	mux.HandleFunc("PUT /admin/settings", s.putSettings)
	mux.HandleFunc("GET /admin/logs/requests", s.listLogs)
	mux.HandleFunc("GET /admin/logs/service", s.listServiceLogs)
	mux.HandleFunc("DELETE /admin/logs/service", s.clearServiceLogs)
	mux.HandleFunc("DELETE /admin/logs/requests", s.clearLogs)
	mux.HandleFunc("GET /admin/logs/requests/{request_id}", s.getLog)
	mux.HandleFunc("GET /admin/usage/summary", s.usageSummary)
	mux.HandleFunc("GET /admin/usage/trend", s.usageTrend)
	mux.HandleFunc("GET /admin/usage/breakdown", s.usageBreakdown)
	mux.HandleFunc("GET /admin/usage/policy-comparison", s.usagePolicyComparison)
	mux.HandleFunc("GET /admin/chat/sessions", s.listChatSessions)
	mux.HandleFunc("POST /admin/chat/sessions", s.createChatSession)
	mux.HandleFunc("PATCH /admin/chat/sessions/{id}", s.renameChatSession)
	mux.HandleFunc("DELETE /admin/chat/sessions/{id}", s.deleteChatSession)
	mux.HandleFunc("GET /admin/chat/sessions/{id}/messages", s.listChatMessages)
	mux.HandleFunc("POST /admin/chat/sessions/{id}/messages", s.sendChatMessage)
	mux.HandleFunc("DELETE /admin/chat/sessions/{id}/messages", s.clearChatMessages)
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	if s.Settings == nil {
		writeError(w, apperr.New(apperr.Internal, "settings unavailable"))
		return
	}
	current := s.Settings.Current()
	type environmentEntry struct {
		Name   string  `json:"name"`
		Value  *string `json:"value,omitempty"`
		Secret bool    `json:"secret"`
		Set    bool    `json:"set"`
	}
	entries := make([]environmentEntry, 0, 12)
	for _, item := range []struct {
		name   string
		secret bool
	}{
		{"MSR_PG_DSN", true}, {"MSR_ADMIN_KEY", true}, {"MSR_REDIS_PASSWORD", true},
		{"MSR_REDIS_ADDR", false}, {"MSR_REDIS_DB", false}, {"MSR_CACHE_TTL", false},
		{"MSR_ADMIN_LISTEN", false}, {"MSR_GATEWAY_LISTEN", false},
		{"MSR_PG_MAX_CONNS", false}, {"MSR_PG_MIN_CONNS", false},
	} {
		value, present := os.LookupEnv(item.name)
		entry := environmentEntry{Name: item.name, Secret: item.secret, Set: present && value != ""}
		if !item.secret && entry.Set {
			entry.Value = &value
		}
		entries = append(entries, entry)
	}
	var gatewayListen, adminListen string
	redisEnabled := false
	cacheTTL := 0
	if s.Config != nil {
		gatewayListen, adminListen = s.Config.GatewayListen, s.Config.AdminListen
		redisEnabled = s.Config.RedisAddr != ""
		cacheTTL = int(s.Config.CacheTTL.Seconds())
	}
	var logWriterStats reqlog.WriterStats
	if s.LogWriter != nil {
		logWriterStats = s.LogWriter.Stats()
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": current, "env": entries,
		"derived": map[string]any{"gateway_listen": gatewayListen, "admin_listen": adminListen,
			"redis": map[string]any{"enabled": redisEnabled, "cache_ttl_seconds": cacheTTL}},
		"log_writer": logWriterStats})
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	if s.Settings == nil {
		writeError(w, apperr.New(apperr.Internal, "settings unavailable"))
		return
	}
	var input settings.Input
	if !decode(w, r, &input) {
		return
	}
	updated, err := s.Settings.Apply(r.Context(), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func logFilter(r *http.Request) (reqlog.Filter, bool, error) {
	filter, err := reqlog.ParseFilter(r.URL.Query())
	return filter, err == nil, err
}

func (s *Server) listLogs(w http.ResponseWriter, r *http.Request) {
	filter, _, err := logFilter(r)
	if err != nil {
		writeError(w, apperr.New(apperr.InvalidRequest, err.Error()))
		return
	}
	cursor, err := reqlog.DecodeCursor(r.URL.Query().Get("cursor"))
	if r.URL.Query().Get("cursor") == "" {
		cursor = reqlog.Cursor{}
		err = nil
	}
	if err != nil {
		writeError(w, apperr.New(apperr.InvalidRequest, err.Error()))
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	logs, next, err := s.Logs.List(r.Context(), filter, cursor, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	var nextCursor any
	if next != nil {
		nextCursor = next.Encode()
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs, "items": logs, "next_cursor": nextCursor})
}

func (s *Server) getLog(w http.ResponseWriter, r *http.Request) {
	log, err := s.Logs.Get(r.Context(), r.PathValue("request_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, log)
}

func (s *Server) clearLogs(w http.ResponseWriter, r *http.Request) {
	// 先同步排空异步写入再 TRUNCATE：已入队但尚未落库的日志否则会在清空之后被
	// 写回。排空失败（ctx 取消/超时）时不清空，宁可保留日志也不制造「清了又回来」。
	if drainer, ok := s.LogWriter.(LogDrainer); ok {
		if err := drainer.Drain(r.Context()); err != nil {
			writeError(w, err)
			return
		}
	}
	if err := s.Logs.Truncate(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listServiceLogs(w http.ResponseWriter, r *http.Request) {
	if s.ServiceLogs == nil {
		writeJSON(w, http.StatusOK, map[string]any{"entries": []any{}, "next": 0, "reset": false})
		return
	}
	since, _ := strconv.ParseUint(r.URL.Query().Get("since"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	entries, next, reset := s.ServiceLogs.Since(since, limit)
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "next": next, "reset": reset})
}

func (s *Server) clearServiceLogs(w http.ResponseWriter, r *http.Request) {
	if s.ServiceLogs != nil {
		s.ServiceLogs.Clear()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) usageSummary(w http.ResponseWriter, r *http.Request) {
	filter, _, err := logFilter(r)
	if err != nil {
		writeError(w, apperr.New(apperr.InvalidRequest, err.Error()))
		return
	}
	result, err := s.Logs.Summary(r.Context(), filter)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) usageTrend(w http.ResponseWriter, r *http.Request) {
	filter, _, err := logFilter(r)
	if err != nil {
		writeError(w, apperr.New(apperr.InvalidRequest, err.Error()))
		return
	}
	result, err := s.Logs.Trend(r.Context(), filter, reqlog.Bucket(r.URL.Query().Get("bucket")))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"points": result})
}

func (s *Server) usageBreakdown(w http.ResponseWriter, r *http.Request) {
	filter, _, err := logFilter(r)
	if err != nil {
		writeError(w, apperr.New(apperr.InvalidRequest, err.Error()))
		return
	}
	result, err := s.Logs.Breakdown(r.Context(), filter, reqlog.Dimension(r.URL.Query().Get("by")))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rows": result})
}

func (s *Server) usagePolicyComparison(w http.ResponseWriter, r *http.Request) {
	filter, _, err := logFilter(r)
	if err != nil {
		writeError(w, apperr.New(apperr.InvalidRequest, err.Error()))
		return
	}
	rows, err := s.Logs.PolicyComparison(r.Context(), filter)
	if err != nil {
		writeError(w, err)
		return
	}
	if rows == nil {
		rows = []reqlog.PolicyComparisonRow{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rows": rows})
}

func (s *Server) listChatSessions(w http.ResponseWriter, r *http.Request) {
	sessions, err := s.Chat.Sessions(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions})
}

func (s *Server) createChatSession(w http.ResponseWriter, r *http.Request) {
	session, err := s.Chat.CreateSession(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, session)
}

func (s *Server) renameChatSession(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Title string `json:"title"`
	}
	if !decode(w, r, &input) {
		return
	}
	if err := s.Chat.RenameSession(r.Context(), r.PathValue("id"), input.Title); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteChatSession(w http.ResponseWriter, r *http.Request) {
	if err := s.Chat.DeleteSession(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listChatMessages(w http.ResponseWriter, r *http.Request) {
	messages, err := s.Chat.Messages(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": messages})
}

func (s *Server) sendChatMessage(w http.ResponseWriter, r *http.Request) {
	var input chat.SendInput
	// Four 4 MiB images expand to ~21.34 MiB of base64, which exceeds the
	// generic 8 MiB admin body limit. Attachment count and decoded size are
	// enforced per image by chat.Service.Send.
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 24<<20))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&input); err != nil {
		writeError(w, apperr.Field(apperr.InvalidRequest, "body", "malformed or invalid JSON body"))
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeError(w, apperr.Field(apperr.InvalidRequest, "body", "body must contain one JSON value"))
		return
	}
	messages, err := s.Chat.Send(r.Context(), r.PathValue("id"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": messages})
}

func (s *Server) clearChatMessages(w http.ResponseWriter, r *http.Request) {
	if err := s.Chat.ClearMessages(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
