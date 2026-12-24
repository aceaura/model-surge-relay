package settings

import (
	"context"
	"errors"
	"log/slog"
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
		return Settings{}, err
	}
	previous := s.Current()
	next := settingsFromInput(in, previous.UpdatedAt)
	s.current.Store(&next)
	updatedAt, err := s.repo.Update(ctx, next)
	if err != nil {
		s.current.Store(&previous)
		return Settings{}, err
	}
	next.UpdatedAt = updatedAt.UTC()
	s.current.Store(&next)
	return next, nil
}

// SyncOnce reloads the database row and publishes it when its timestamp changed
// since this instance's last known snapshot.
func (s *Service) SyncOnce(ctx context.Context) error {
	next, err := s.repo.Get(ctx)
	if err != nil {
		return err
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	current := s.Current()
	// Every UpdatedAt originates from PostgreSQL clock_timestamp(); comparing
	// inside applyMu prevents a pre-Apply Get from overwriting a newer local write.
	if next.UpdatedAt.After(current.UpdatedAt) {
		s.current.Store(&next)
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
			err := s.SyncOnce(pollCtx)
			cancel()
			if err != nil {
				slog.Debug("settings sync deferred", "error", err)
			}
		}
	}
}
