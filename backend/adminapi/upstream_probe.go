package adminapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/compatcheck"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/settings"
)

type UpstreamProbeRunner interface {
	CheckDraft(ctx context.Context, input domain.UpstreamInput, timeout time.Duration, probeCapabilities bool) (domain.CompatibilityReport, error)
	CheckSaved(ctx context.Context, upstreamID string, timeout time.Duration, probeCapabilities bool) (domain.CompatibilityReport, error)
	ConnectivitySaved(ctx context.Context, upstreamID string, timeout time.Duration) (domain.ConnectivityResult, error)
	StartAutoCheck(upstreamID string, timeout time.Duration)
}

type probeOptions struct {
	TimeoutMS         *int64 `json:"timeout_ms"`
	ProbeCapabilities *bool  `json:"probe_capabilities"`
}

type probeDraftRequest struct {
	Draft *domain.UpstreamInput `json:"draft"`
	probeOptions
}

func (s *Server) probeRunner() UpstreamProbeRunner {
	if s.ProbeRunner != nil {
		return s.ProbeRunner
	}
	s.probeOnce.Do(func() {
		s.probeFallback = compatcheck.NewRunner(s.Store, s.ServiceLogs)
	})
	return s.probeFallback
}

func (s *Server) defaultProbeTimeout() time.Duration {
	if s.Settings != nil {
		if d := s.Settings.Current().UpstreamCheckTimeout; d > 0 {
			return d
		}
	}
	return settings.DefaultUpstreamCheckTimeout
}

func (s *Server) resolveProbeArgs(opt probeOptions) (time.Duration, bool, error) {
	timeout := s.defaultProbeTimeout()
	if opt.TimeoutMS != nil {
		if *opt.TimeoutMS < 1 || *opt.TimeoutMS > 60000 {
			return 0, false, apperr.Field(apperr.InvalidRequest, "timeout_ms", "timeout_ms must be between 1 and 60000")
		}
		timeout = time.Duration(*opt.TimeoutMS) * time.Millisecond
	}
	probeCaps := true
	if opt.ProbeCapabilities != nil {
		probeCaps = *opt.ProbeCapabilities
	}
	return timeout, probeCaps, nil
}

func (s *Server) maybeStartUpstreamAutoCheck(upstreamID string) {
	if s.Settings == nil || !s.Settings.Current().UpstreamAutoCheck {
		return
	}
	s.probeRunner().StartAutoCheck(upstreamID, s.defaultProbeTimeout())
}

func (s *Server) probeUpstreamDraft(w http.ResponseWriter, r *http.Request) {
	var req probeDraftRequest
	if !decode(w, r, &req) {
		return
	}
	if req.Draft == nil {
		writeError(w, apperr.Field(apperr.InvalidRequest, "draft", "draft is required"))
		return
	}
	timeout, probeCaps, err := s.resolveProbeArgs(req.probeOptions)
	if err != nil {
		writeError(w, err)
		return
	}
	report, err := s.probeRunner().CheckDraft(r.Context(), *req.Draft, timeout, probeCaps)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) connectivitySavedUpstream(w http.ResponseWriter, r *http.Request) {
	timeout := s.defaultProbeTimeout()
	if timeout > 15*time.Second {
		timeout = 15 * time.Second
	}
	result, err := s.probeRunner().ConnectivitySaved(r.Context(), r.PathValue("id"), timeout)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) probeSavedUpstream(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, apperr.Field(apperr.InvalidRequest, "body", "unable to read request body"))
		return
	}
	var opt probeOptions
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(trimmed))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&opt); err != nil {
			writeError(w, apperr.Field(apperr.InvalidRequest, "body", "malformed or invalid JSON body"))
			return
		}
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			writeError(w, apperr.Field(apperr.InvalidRequest, "body", "body must contain one JSON value"))
			return
		}
	}
	timeout, probeCaps, err := s.resolveProbeArgs(opt)
	if err != nil {
		writeError(w, err)
		return
	}
	report, err := s.probeRunner().CheckSaved(r.Context(), r.PathValue("id"), timeout, probeCaps)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}
