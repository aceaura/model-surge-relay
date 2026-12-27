package settings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

// Service publishes immutable snapshots while serializing administrative writes.
type Service struct {
	repo          *Repo
	managementKey string
	current       atomic.Pointer[Settings]
	applyMu       sync.Mutex
	syncFailing   atomic.Bool
}

// Load initializes an absent row from seed, then always reads the authoritative
// database value. managementKey is optional to keep the small package API used
// by non-administrative callers; Apply still performs all other validation.
func Load(ctx context.Context, repo *Repo, seed Settings, managementKey ...string) (*Service, error) {
	if repo == nil {
		return nil, errors.New("settings repository is required")
	}
	s := &Service{repo: repo}
	if len(managementKey) > 0 {
		s.managementKey = managementKey[0]
	}
	current, err := repo.Get(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		if validationErr := Validate(seed.Input(), s.managementKey); validationErr != nil {
			return nil, validationErr
		}
		if err = repo.InsertSeed(ctx, seed); err != nil {
			return nil, err
		}
		current, err = repo.Get(ctx)
	}
	if err != nil {
		return nil, err
	}
	s.current.Store(&current)
	return s, nil
}

// Current returns a point-in-time copy safe for concurrent readers.
func (s *Service) Current() Settings {
	current := s.current.Load()
	if current == nil {
		return Settings{}
	}
	return *current
}

// Apply validates, publishes, and persists a replacement. If persistence fails,
// the previous snapshot is restored and the database error is returned.
func (s *Service) Apply(ctx context.Context, in Input) (Settings, error) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	if err := Validate(in, s.managementKey); err != nil {
		slog.Warn("apply settings failed", "component", "proxy", "error", safeLogText(err), "stage", "validate")
		return Settings{}, err
	}
	previous := s.Current()
	next := settingsFromInput(in, previous.UpdatedAt)
	s.current.Store(&next)
	updatedAt, err := s.repo.Update(ctx, next)
	if err != nil {
		s.current.Store(&previous)
		slog.Warn("apply settings failed", "component", "proxy", "error", safeLogText(err), "stage", "persist")
		return Settings{}, err
	}
	next.UpdatedAt = updatedAt.UTC()
	s.current.Store(&next)
	logAppliedSettings("local", previous, next)
	return next, nil
}

// SyncOnce reloads the database row and publishes it when its timestamp changed
// since this instance's last known snapshot.
func (s *Service) SyncOnce(ctx context.Context) error {
	next, err := s.repo.Get(ctx)
	if err != nil {
		if s.syncFailing.CompareAndSwap(false, true) {
			slog.Warn("settings sync deferred", "component", "server", "error", safeLogText(err))
		}
		return err
	}
	if s.syncFailing.CompareAndSwap(true, false) {
		slog.Info("settings sync recovered", "component", "server")
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	current := s.Current()
	// Every UpdatedAt originates from PostgreSQL clock_timestamp(); comparing
	// inside applyMu prevents a pre-Apply Get from overwriting a newer local write.
	if next.UpdatedAt.After(current.UpdatedAt) {
		s.current.Store(&next)
		logAppliedSettings("sync", current, next)
	}
	return nil
}

// StartSync polls PostgreSQL on interval (default 3s when <= 0) until ctx ends.
// Transient database errors keep the last known in-memory snapshot.
func (s *Service) StartSync(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 3 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pollCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_ = s.SyncOnce(pollCtx)
			cancel()
		}
	}
}

func logAppliedSettings(origin string, prev, next Settings) {
	gwKeyState := "unchanged"
	if next.GatewayKey != prev.GatewayKey {
		gwKeyState = "changed"
	}
	cooldownSec := int(next.CooldownDuration / time.Second)
	headerSec := int(next.ResponseHeaderTimeout / time.Second)
	idleSec := streamIdleSeconds(next.StreamIdleTimeout)
	msg := fmt.Sprintf(
		"applied settings capture_bodies=%t cooldown_duration_seconds=%d cooldown_threshold=%d gateway_key=%s log_retention_days=%d origin=%s response_header_timeout_seconds=%d stream_idle_timeout_seconds=%d",
		next.CaptureBodies, cooldownSec, next.CooldownThreshold, gwKeyState, next.LogRetentionDays, origin, headerSec, idleSec,
	)
	slog.Info(msg,
		"component", "proxy",
		"capture_bodies", next.CaptureBodies,
		"cooldown_duration_seconds", cooldownSec,
		"cooldown_threshold", next.CooldownThreshold,
		"gateway_key", gwKeyState,
		"log_retention_days", next.LogRetentionDays,
		"origin", origin,
		"response_header_timeout_seconds", headerSec,
		"stream_idle_timeout_seconds", idleSec,
		"_svclog_raw", true,
	)
}

func safeLogText(err error) string {
	if err == nil {
		return ""
	}
	s := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(err.Error())
	runes := []rune(s)
	if len(runes) > 200 {
		runes = runes[:200]
	}
	return string(runes)
}
