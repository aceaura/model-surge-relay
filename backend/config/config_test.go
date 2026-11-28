package config

import (
	"strings"
	"testing"
	"time"
)

func required(t *testing.T) {
	t.Helper()
	t.Setenv("MSR_GATEWAY_KEY", "gateway-secret")
	t.Setenv("MSR_ADMIN_KEY", "admin-secret")
	t.Setenv("MSR_DB_PATH", t.TempDir()+"/relay.db")
	for _, name := range []string{"MSR_LISTEN", "MSR_COOLDOWN_THRESHOLD", "MSR_COOLDOWN_DURATION", "MSR_RESPONSE_HEADER_TIMEOUT", "MSR_SQLITE_JOURNAL"} {
		t.Setenv(name, "")
	}
}

func TestLoadDefaultsAndOverrides(t *testing.T) {
	required(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":8080" || cfg.CooldownThreshold != 3 || cfg.CooldownDuration != time.Minute || cfg.ResponseHeaderTimeout != time.Minute || cfg.SQLiteJournal != "WAL" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	t.Setenv("MSR_LISTEN", ":9090")
	t.Setenv("MSR_COOLDOWN_THRESHOLD", "-1")
	t.Setenv("MSR_COOLDOWN_DURATION", "2m")
	t.Setenv("MSR_RESPONSE_HEADER_TIMEOUT", "5s")
	t.Setenv("MSR_SQLITE_JOURNAL", "delete")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":9090" || cfg.CooldownThreshold != -1 || cfg.CooldownDuration != 2*time.Minute || cfg.ResponseHeaderTimeout != 5*time.Second || cfg.SQLiteJournal != "DELETE" {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
}

func TestLoadAggregatesErrorsWithoutSecretValues(t *testing.T) {
	required(t)
	t.Setenv("MSR_GATEWAY_KEY", "same-sensitive-value")
	t.Setenv("MSR_ADMIN_KEY", "same-sensitive-value")
	t.Setenv("MSR_COOLDOWN_THRESHOLD", "three")
	t.Setenv("MSR_COOLDOWN_DURATION", "soon")
	t.Setenv("MSR_RESPONSE_HEADER_TIMEOUT", "later")
	t.Setenv("MSR_SQLITE_JOURNAL", "OFF")
	_, err := Load()
	if err == nil {
		t.Fatal("expected errors")
	}
	for _, name := range []string{"MSR_GATEWAY_KEY", "MSR_COOLDOWN_THRESHOLD", "MSR_COOLDOWN_DURATION", "MSR_RESPONSE_HEADER_TIMEOUT", "MSR_SQLITE_JOURNAL"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not name %s", err, name)
		}
	}
	if strings.Contains(err.Error(), "same-sensitive-value") {
		t.Fatalf("configuration error leaks key: %v", err)
	}
}

func TestLoadListsBothMissingKeys(t *testing.T) {
	required(t)
	t.Setenv("MSR_GATEWAY_KEY", " ")
	t.Setenv("MSR_ADMIN_KEY", "")
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "MSR_GATEWAY_KEY") || !strings.Contains(err.Error(), "MSR_ADMIN_KEY") {
		t.Fatalf("missing keys not aggregated: %v", err)
	}
}
