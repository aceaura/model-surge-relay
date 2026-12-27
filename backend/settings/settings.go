// Package settings owns validated, hot-reloadable server system settings.
package settings

import (
	"encoding/json"
	"strings"
	"time"
	"unicode"

	"github.com/aceaura/model-surge-relay/backend/apperr"
)

// Settings is an immutable service snapshot. Durations are represented as
// seconds in PostgreSQL and JSON, and as time.Duration inside the backend.
const DefaultStreamIdleTimeout = 120 * time.Second
const DefaultUpstreamCheckTimeout = 15 * time.Second

type Settings struct {
	GatewayKey            string        `json:"gateway_key"`
	CooldownThreshold     int           `json:"cooldown_threshold"`
	CooldownDuration      time.Duration `json:"-"`
	ResponseHeaderTimeout time.Duration `json:"-"`
	StreamIdleTimeout     time.Duration `json:"-"`
	LogRetentionDays      int           `json:"log_retention_days"`
	CaptureBodies         bool          `json:"capture_bodies"`
	UpstreamAutoCheck     bool          `json:"upstream_auto_check"`
	UpstreamCheckTimeout  time.Duration `json:"-"`
	UpdatedAt             time.Time     `json:"updated_at"`
}

// Input is the administrative settings update payload.
type Input struct {
	GatewayKey                   string `json:"gateway_key"`
	CooldownThreshold            int    `json:"cooldown_threshold"`
	CooldownDurationSeconds      int    `json:"cooldown_duration_seconds"`
	ResponseHeaderTimeoutSeconds int    `json:"response_header_timeout_seconds"`
	StreamIdleTimeoutSeconds     int    `json:"stream_idle_timeout_seconds"`
	LogRetentionDays             int    `json:"log_retention_days"`
	CaptureBodies                bool   `json:"capture_bodies"`
	UpstreamAutoCheck            bool   `json:"upstream_auto_check"`
	UpstreamCheckTimeoutSeconds  int    `json:"upstream_check_timeout_seconds"`
}

// Input converts a snapshot to its administrative representation.
func (s Settings) Input() Input {
	return Input{
		GatewayKey:                   s.GatewayKey,
		CooldownThreshold:            s.CooldownThreshold,
		CooldownDurationSeconds:      int(s.CooldownDuration / time.Second),
		ResponseHeaderTimeoutSeconds: int(s.ResponseHeaderTimeout / time.Second),
		StreamIdleTimeoutSeconds:     streamIdleSeconds(s.StreamIdleTimeout),
		LogRetentionDays:             s.LogRetentionDays,
		CaptureBodies:                s.CaptureBodies,
		UpstreamAutoCheck:            s.UpstreamAutoCheck,
		UpstreamCheckTimeoutSeconds:  upstreamCheckSeconds(s.UpstreamCheckTimeout),
	}
}

func streamIdleSeconds(value time.Duration) int {
	seconds := int(value / time.Second)
	if seconds == 0 {
		return int(DefaultStreamIdleTimeout / time.Second)
	}
	return seconds
}

// MarshalJSON exposes durations using the public seconds-based API shape.
func (s Settings) MarshalJSON() ([]byte, error) {
	in := s.Input()
	return json.Marshal(struct {
		Input
		UpdatedAt time.Time `json:"updated_at"`
	}{Input: in, UpdatedAt: s.UpdatedAt})
}

func upstreamCheckSeconds(value time.Duration) int {
	seconds := int(value / time.Second)
	if seconds == 0 {
		return int(DefaultUpstreamCheckTimeout / time.Second)
	}
	return seconds
}

// Validate rejects invalid fields without changing any runtime or stored state.
func Validate(in Input, managementKey string) error {
	if in.GatewayKey == "" {
		return apperr.Field(apperr.InvalidRequest, "gateway_key", "gateway_key is required")
	}
	if strings.IndexFunc(in.GatewayKey, unicode.IsSpace) >= 0 {
		return apperr.Field(apperr.InvalidRequest, "gateway_key", "gateway_key must not contain whitespace")
	}
	if in.GatewayKey == managementKey {
		return apperr.Field(apperr.InvalidRequest, "gateway_key", "gateway_key must differ from the management key")
	}
	if in.CooldownThreshold < 1 || in.CooldownThreshold > 100 {
		return apperr.Field(apperr.InvalidRequest, "cooldown_threshold", "cooldown_threshold must be between 1 and 100")
	}
	if in.CooldownDurationSeconds < 1 || in.CooldownDurationSeconds > 3600 {
		return apperr.Field(apperr.InvalidRequest, "cooldown_duration_seconds", "cooldown_duration_seconds must be between 1 and 3600")
	}
	if in.ResponseHeaderTimeoutSeconds < 1 || in.ResponseHeaderTimeoutSeconds > 600 {
		return apperr.Field(apperr.InvalidRequest, "response_header_timeout_seconds", "response_header_timeout_seconds must be between 1 and 600")
	}
	if in.StreamIdleTimeoutSeconds != 0 && (in.StreamIdleTimeoutSeconds < 5 || in.StreamIdleTimeoutSeconds > 3600) {
		return apperr.Field(apperr.InvalidRequest, "stream_idle_timeout_seconds", "stream_idle_timeout_seconds must be between 5 and 3600")
	}
	if in.LogRetentionDays < 1 || in.LogRetentionDays > 90 {
		return apperr.Field(apperr.InvalidRequest, "log_retention_days", "log_retention_days must be between 1 and 90")
	}
	if in.UpstreamCheckTimeoutSeconds != 0 && (in.UpstreamCheckTimeoutSeconds < 1 || in.UpstreamCheckTimeoutSeconds > 60) {
		return apperr.Field(apperr.InvalidRequest, "upstream_check_timeout_seconds", "upstream_check_timeout_seconds must be between 1 and 60")
	}
	return nil
}

func settingsFromInput(in Input, updatedAt time.Time) Settings {
	idleSeconds := in.StreamIdleTimeoutSeconds
	if idleSeconds == 0 {
		idleSeconds = int(DefaultStreamIdleTimeout / time.Second)
	}
	probeSeconds := in.UpstreamCheckTimeoutSeconds
	if probeSeconds == 0 {
		probeSeconds = int(DefaultUpstreamCheckTimeout / time.Second)
	}
	return Settings{
		GatewayKey:            in.GatewayKey,
		CooldownThreshold:     in.CooldownThreshold,
		CooldownDuration:      time.Duration(in.CooldownDurationSeconds) * time.Second,
		ResponseHeaderTimeout: time.Duration(in.ResponseHeaderTimeoutSeconds) * time.Second,
		StreamIdleTimeout:     time.Duration(idleSeconds) * time.Second,
		LogRetentionDays:      in.LogRetentionDays,
		CaptureBodies:         in.CaptureBodies,
		UpstreamAutoCheck:     in.UpstreamAutoCheck,
		UpstreamCheckTimeout:  time.Duration(probeSeconds) * time.Second,
		UpdatedAt:             updatedAt,
	}
}
