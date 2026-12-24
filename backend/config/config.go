// Package config loads and validates standalone Relay configuration.
package config

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAdminListen           = ":12346"
	defaultGatewayListen         = ":12347"
	defaultCooldownThreshold     = 3
	defaultCooldownDuration      = time.Minute
	defaultResponseHeaderTimeout = 60 * time.Second
	defaultCacheTTL              = 5 * time.Minute
)

type Config struct {
	AdminListen           string
	GatewayListen         string
	PGDSN                 string
	GatewayKey            string
	AdminKey              string
	RedisAddr             string
	RedisPassword         string
	RedisDB               int
	CacheTTL              time.Duration
	CooldownThreshold     int
	CooldownDuration      time.Duration
	ResponseHeaderTimeout time.Duration
	PGMaxConns            int
	PGMinConns            int
}

// Load aggregates every configuration error so deployment can be fixed in one pass.
func Load() (Config, error) {
	cfg := Config{
		AdminListen:   valueOr("MSR_ADMIN_LISTEN", defaultAdminListen),
		GatewayListen: valueOr("MSR_GATEWAY_LISTEN", defaultGatewayListen),
		PGDSN:         strings.TrimSpace(os.Getenv("MSR_PG_DSN")),
		GatewayKey:    os.Getenv("MSR_GATEWAY_KEY"),
		AdminKey:      os.Getenv("MSR_ADMIN_KEY"),
		RedisAddr:     strings.TrimSpace(os.Getenv("MSR_REDIS_ADDR")),
		RedisPassword: os.Getenv("MSR_REDIS_PASSWORD"),
		CacheTTL:      defaultCacheTTL,
	}
	var errs []string
	if cfg.PGDSN == "" {
		errs = append(errs, "MSR_PG_DSN is required")
	}
	if strings.TrimSpace(cfg.AdminKey) == "" {
		errs = append(errs, "MSR_ADMIN_KEY is required")
	}
	if cfg.GatewayKey != "" && cfg.GatewayKey == cfg.AdminKey {
		errs = append(errs, "MSR_GATEWAY_KEY and MSR_ADMIN_KEY must differ")
	}
	if cfg.AdminListen == "" {
		errs = append(errs, "MSR_ADMIN_LISTEN must not be empty")
	}
	if cfg.GatewayListen == "" {
		errs = append(errs, "MSR_GATEWAY_LISTEN must not be empty")
	}
	if cfg.AdminListen == cfg.GatewayListen {
		errs = append(errs, "MSR_ADMIN_LISTEN and MSR_GATEWAY_LISTEN must differ")
	}

	var err error
	if cfg.CooldownThreshold, err = integer("MSR_COOLDOWN_THRESHOLD", defaultCooldownThreshold); err != nil {
		errs = append(errs, err.Error())
	}
	if cfg.RedisDB, err = nonNegativeInteger("MSR_REDIS_DB", 0); err != nil {
		errs = append(errs, err.Error())
	}
	if cfg.CooldownDuration, err = duration("MSR_COOLDOWN_DURATION", defaultCooldownDuration, false); err != nil {
		errs = append(errs, err.Error())
	}
	if cfg.ResponseHeaderTimeout, err = duration("MSR_RESPONSE_HEADER_TIMEOUT", defaultResponseHeaderTimeout, false); err != nil {
		errs = append(errs, err.Error())
	}
	if cfg.CacheTTL, err = positiveDuration("MSR_CACHE_TTL", defaultCacheTTL); err != nil {
		errs = append(errs, err.Error())
	}
	if cfg.PGMaxConns, err = integer("MSR_PG_MAX_CONNS", 32); err != nil {
		errs = append(errs, err.Error())
	}
	if cfg.PGMinConns, err = integer("MSR_PG_MIN_CONNS", 4); err != nil {
		errs = append(errs, err.Error())
	}
	if cfg.PGMaxConns < 1 {
		errs = append(errs, "MSR_PG_MAX_CONNS must be at least 1")
	}
	if cfg.PGMinConns < 0 || cfg.PGMinConns > cfg.PGMaxConns {
		errs = append(errs, "MSR_PG_MIN_CONNS must be between 0 and MSR_PG_MAX_CONNS")
	}
	if len(errs) != 0 {
		sort.Strings(errs)
		return Config{}, fmt.Errorf("invalid configuration: %s", strings.Join(errs, "; "))
	}
	return cfg, nil
}

func valueOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func positiveDuration(name string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration", name)
	}
	if value <= 0 {
		return 0, fmt.Errorf("%s must be positive", name)
	}
	return value, nil
}

func duration(name string, fallback time.Duration, allowNegative bool) (time.Duration, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration", name)
	}
	if !allowNegative && value < 0 {
		return 0, fmt.Errorf("%s must not be negative", name)
	}
	return value, nil
}

func integer(name string, fallback int) (int, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", name)
	}
	return value, nil
}

func nonNegativeInteger(name string, fallback int) (int, error) {
	value, err := integer(name, fallback)
	if err != nil {
		return 0, err
	}
	if value < 0 {
		return 0, fmt.Errorf("%s must not be negative", name)
	}
	return value, nil
}
