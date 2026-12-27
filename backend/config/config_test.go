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
	t.Setenv("MSR_PG_DSN", "postgres://relay:secret@localhost/relay")
	for _, name := range []string{"MSR_ADMIN_LISTEN", "MSR_GATEWAY_LISTEN", "MSR_COOLDOWN_THRESHOLD", "MSR_COOLDOWN_DURATION", "MSR_RESPONSE_HEADER_TIMEOUT", "MSR_REDIS_ADDR", "MSR_REDIS_PASSWORD", "MSR_REDIS_DB", "MSR_CACHE_TTL"} {
		t.Setenv(name, "")
	}
}

func TestLoadDefaultsAndOverrides(t *testing.T) {
	required(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AdminListen != ":12346" || cfg.GatewayListen != ":12347" || cfg.CooldownThreshold != 3 || cfg.CooldownDuration != time.Minute || cfg.ResponseHeaderTimeout != time.Minute || cfg.CacheTTL != 5*time.Minute || cfg.RedisAddr != "" || cfg.RedisDB != 0 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	t.Setenv("MSR_ADMIN_LISTEN", ":9090")
	t.Setenv("MSR_GATEWAY_LISTEN", ":9091")
	t.Setenv("MSR_COOLDOWN_THRESHOLD", "-1")
	t.Setenv("MSR_COOLDOWN_DURATION", "2m")
	t.Setenv("MSR_RESPONSE_HEADER_TIMEOUT", "5s")
	t.Setenv("MSR_REDIS_ADDR", "localhost:6379")
	t.Setenv("MSR_REDIS_PASSWORD", "redis-secret")
	t.Setenv("MSR_REDIS_DB", "4")
	t.Setenv("MSR_CACHE_TTL", "2m")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AdminListen != ":9090" || cfg.GatewayListen != ":9091" || cfg.CooldownThreshold != -1 || cfg.CooldownDuration != 2*time.Minute || cfg.ResponseHeaderTimeout != 5*time.Second || cfg.CacheTTL != 2*time.Minute || cfg.RedisAddr != "localhost:6379" || cfg.RedisPassword != "redis-secret" || cfg.RedisDB != 4 {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
}

func TestLoadRejectsSharedAdminAndGatewayListener(t *testing.T) {
	required(t)
	t.Setenv("MSR_ADMIN_LISTEN", ":9090")
	t.Setenv("MSR_GATEWAY_LISTEN", ":9090")
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "MSR_ADMIN_LISTEN and MSR_GATEWAY_LISTEN must differ") {
		t.Fatalf("shared listeners not rejected: %v", err)
	}
}

func TestLoadAggregatesErrorsWithoutSecretValues(t *testing.T) {
	required(t)
	t.Setenv("MSR_GATEWAY_KEY", "same-sensitive-value")
	t.Setenv("MSR_ADMIN_KEY", "same-sensitive-value")
	t.Setenv("MSR_COOLDOWN_THRESHOLD", "three")
	t.Setenv("MSR_COOLDOWN_DURATION", "soon")
	t.Setenv("MSR_RESPONSE_HEADER_TIMEOUT", "later")
	t.Setenv("MSR_REDIS_DB", "-1")
	t.Setenv("MSR_CACHE_TTL", "0s")
	_, err := Load()
	if err == nil {
		t.Fatal("expected errors")
	}
	for _, name := range []string{"MSR_GATEWAY_KEY", "MSR_COOLDOWN_THRESHOLD", "MSR_COOLDOWN_DURATION", "MSR_RESPONSE_HEADER_TIMEOUT", "MSR_REDIS_DB", "MSR_CACHE_TTL"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not name %s", err, name)
		}
	}
	if strings.Contains(err.Error(), "same-sensitive-value") || strings.Contains(err.Error(), "postgres://") {
		t.Fatalf("configuration error leaks secret: %v", err)
	}
}

func TestLoadAllowsMissingGatewayKeyForPersistedSettings(t *testing.T) {
	required(t)
	t.Setenv("MSR_GATEWAY_KEY", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GatewayKey != "" {
		t.Fatalf("unexpected gateway key: %q", cfg.GatewayKey)
	}
}

func TestLoadListsMissingPGAndAdminKey(t *testing.T) {
	required(t)
	t.Setenv("MSR_GATEWAY_KEY", " ")
	t.Setenv("MSR_ADMIN_KEY", "")
	t.Setenv("MSR_PG_DSN", "")
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "MSR_ADMIN_KEY") || !strings.Contains(err.Error(), "MSR_PG_DSN") {
		t.Fatalf("missing configuration not aggregated: %v", err)
	}
	if strings.Contains(err.Error(), "MSR_GATEWAY_KEY is required") {
		t.Fatalf("persisted settings must allow an empty gateway key: %v", err)
	}
}
