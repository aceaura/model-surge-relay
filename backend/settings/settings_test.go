package settings

import (
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
)

func validInput() Input {
	return Input{
		GatewayKey:                   "gateway-secret",
		CooldownThreshold:            3,
		CooldownDurationSeconds:      60,
		ResponseHeaderTimeoutSeconds: 60,
		LogRetentionDays:             7,
	}
}

func requireField(t *testing.T, err error, field string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected field error %q", field)
	}
	got := apperr.From(err)
	if got.Code != apperr.InvalidRequest || got.Field != field {
		t.Fatalf("error = %+v, want invalid_request field %q", got, field)
	}
}

func TestValidateNumericBoundaries(t *testing.T) {
	tests := []struct {
		field string
		min   int
		max   int
		set   func(*Input, int)
	}{
		{"cooldown_threshold", 1, 100, func(in *Input, value int) { in.CooldownThreshold = value }},
		{"cooldown_duration_seconds", 1, 3600, func(in *Input, value int) { in.CooldownDurationSeconds = value }},
		{"response_header_timeout_seconds", 1, 600, func(in *Input, value int) { in.ResponseHeaderTimeoutSeconds = value }},
		{"log_retention_days", 1, 90, func(in *Input, value int) { in.LogRetentionDays = value }},
	}
	for _, test := range tests {
		t.Run(test.field, func(t *testing.T) {
			for _, value := range []int{test.min, test.max} {
				in := validInput()
				test.set(&in, value)
				if err := Validate(in, "management-secret"); err != nil {
					t.Fatalf("valid boundary %d rejected: %v", value, err)
				}
			}
			for _, value := range []int{test.min - 1, test.max + 1} {
				in := validInput()
				test.set(&in, value)
				requireField(t, Validate(in, "management-secret"), test.field)
			}
		})
	}
}

func TestValidateGatewayKey(t *testing.T) {
	for _, test := range []struct {
		name string
		key  string
	}{
		{"empty", ""},
		{"space", "gateway secret"},
		{"tab", "gateway\tsecret"},
		{"newline", "gateway\nsecret"},
		{"unicode whitespace", "gateway\u00a0secret"},
		{"management key", "management-secret"},
	} {
		t.Run(test.name, func(t *testing.T) {
			in := validInput()
			in.GatewayKey = test.key
			requireField(t, Validate(in, "management-secret"), "gateway_key")
		})
	}
	in := validInput()
	in.CaptureBodies = true
	if err := Validate(in, "management-secret"); err != nil {
		t.Fatalf("valid input rejected: %v", err)
	}
}

func TestSettingsJSONUsesSeconds(t *testing.T) {
	s := settingsFromInput(validInput(), time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if s.CooldownDuration != time.Minute || s.ResponseHeaderTimeout != time.Minute {
		t.Fatalf("duration conversion = %+v", s)
	}
	raw, err := s.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !containsAll(text, `"cooldown_duration_seconds":60`, `"response_header_timeout_seconds":60`) {
		t.Fatalf("settings JSON = %s", text)
	}
}

func containsAll(value string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(value, part) {
			return false
		}
	}
	return true
}

func TestUpstreamCheckTimeoutValidationAndDefaults(t *testing.T) {
	for _, okVal := range []int{0, 1, 15, 60} {
		in := validInput()
		in.UpstreamCheckTimeoutSeconds = okVal
		if err := Validate(in, "management-secret"); err != nil {
			t.Fatalf("valid timeout %d rejected: %v", okVal, err)
		}
	}
	for _, bad := range []int{-1, 61, 600} {
		in := validInput()
		in.UpstreamCheckTimeoutSeconds = bad
		requireField(t, Validate(in, "management-secret"), "upstream_check_timeout_seconds")
	}
	s := settingsFromInput(validInput(), time.Now())
	if s.UpstreamCheckTimeout != DefaultUpstreamCheckTimeout {
		t.Fatalf("0 input timeout must normalize to default 15s, got %v", s.UpstreamCheckTimeout)
	}
	if s.Input().UpstreamCheckTimeoutSeconds != 15 {
		t.Fatalf("Input() timeout seconds = %d, want 15", s.Input().UpstreamCheckTimeoutSeconds)
	}
}
