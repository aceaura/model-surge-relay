// Package config loads and validates standalone Relay configuration.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultListen                = ":8080"
	defaultCooldownThreshold     = 3
	defaultCooldownDuration      = time.Minute
	defaultResponseHeaderTimeout = 60 * time.Second
)

type Config struct {
	Listen                string
	DBPath                string
	GatewayKey            string
	AdminKey              string
	CooldownThreshold     int
	CooldownDuration      time.Duration
	ResponseHeaderTimeout time.Duration
	SQLiteJournal         string
}

func DefaultDBPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate program data directory")
	}
	return filepath.Join(dir, "ModelSurgeRelay", "relay.db"), nil
}

// Load aggregates every configuration error so deployment can be fixed in one pass.
func Load() (Config, error) {
	cfg := Config{
		Listen:        valueOr("MSR_LISTEN", defaultListen),
		DBPath:        strings.TrimSpace(os.Getenv("MSR_DB_PATH")),
		GatewayKey:    os.Getenv("MSR_GATEWAY_KEY"),
		AdminKey:      os.Getenv("MSR_ADMIN_KEY"),
		SQLiteJournal: strings.ToUpper(valueOr("MSR_SQLITE_JOURNAL", "WAL")),
	}
	var errs []string
	if strings.TrimSpace(cfg.GatewayKey) == "" {
		errs = append(errs, "MSR_GATEWAY_KEY is required")
	}
	if strings.TrimSpace(cfg.AdminKey) == "" {
		errs = append(errs, "MSR_ADMIN_KEY is required")
	}
	if cfg.GatewayKey != "" && cfg.GatewayKey == cfg.AdminKey {
		errs = append(errs, "MSR_GATEWAY_KEY and MSR_ADMIN_KEY must differ")
	}
	if cfg.DBPath == "" {
		path, err := DefaultDBPath()
		if err != nil {
			errs = append(errs, "MSR_DB_PATH default is unavailable")
		} else {
			cfg.DBPath = path
		}
	}
	if cfg.Listen == "" {
		errs = append(errs, "MSR_LISTEN must not be empty")
	}
	if cfg.SQLiteJournal != "WAL" && cfg.SQLiteJournal != "DELETE" {
		errs = append(errs, "MSR_SQLITE_JOURNAL must be WAL or DELETE")
	}

	var err error
	if cfg.CooldownThreshold, err = integer("MSR_COOLDOWN_THRESHOLD", defaultCooldownThreshold); err != nil {
		errs = append(errs, err.Error())
	}
	if cfg.CooldownDuration, err = duration("MSR_COOLDOWN_DURATION", defaultCooldownDuration, false); err != nil {
		errs = append(errs, err.Error())
	}
	if cfg.ResponseHeaderTimeout, err = duration("MSR_RESPONSE_HEADER_TIMEOUT", defaultResponseHeaderTimeout, false); err != nil {
		errs = append(errs, err.Error())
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
