package httpapi

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// RequestLogger records secret-free management request metadata for the service log.
func RequestLogger(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logger := log
		if logger == nil {
			logger = slog.Default()
		}
		switch r.URL.Path {
		case "/healthz", "/livez", "/metrics", "/admin/logs/service":
			next.ServeHTTP(w, r)
			return
		}
		started := time.Now()
		writer := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(writer, r)
		level := slog.LevelInfo
		if writer.status >= http.StatusBadRequest {
			level = slog.LevelWarn
		}
		cleanPath := strings.NewReplacer("\r", "", "\n", "").Replace(r.URL.Path)
		elapsed := time.Since(started)
		msg := fmt.Sprintf("%s %s → %d (%s)", r.Method, cleanPath, writer.status, elapsed.Round(time.Millisecond))
		logger.LogAttrs(r.Context(), level, msg,
			slog.String("component", "http"),
			slog.Bool("_svclog_raw", true),
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", writer.status),
			slog.Int64("duration_ms", elapsed.Milliseconds()),
		)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}
