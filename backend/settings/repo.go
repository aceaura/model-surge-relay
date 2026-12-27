package settings

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Repo persists the single system_settings row.
type Repo struct {
	pool *pgxpool.Pool
}

func NewRepo(pool *pgxpool.Pool) *Repo { return &Repo{pool: pool} }

const settingsColumns = `gateway_key, cooldown_threshold, cooldown_duration_seconds,
	response_header_timeout_seconds, stream_idle_timeout_seconds, log_retention_days, capture_bodies,
	upstream_auto_check, upstream_check_timeout_seconds, updated_at`

// Get returns pgx.ErrNoRows when first-start initialization is required.
func (r *Repo) Get(ctx context.Context) (Settings, error) {
	var s Settings
	var cooldownSeconds, timeoutSeconds, idleSeconds, probeSeconds int
	err := r.pool.QueryRow(ctx, `SELECT `+settingsColumns+` FROM system_settings WHERE id = 1`).Scan(
		&s.GatewayKey, &s.CooldownThreshold, &cooldownSeconds, &timeoutSeconds, &idleSeconds,
		&s.LogRetentionDays, &s.CaptureBodies, &s.UpstreamAutoCheck, &probeSeconds, &s.UpdatedAt,
	)
	if err != nil {
		return Settings{}, err
	}
	s.CooldownDuration = time.Duration(cooldownSeconds) * time.Second
	s.ResponseHeaderTimeout = time.Duration(timeoutSeconds) * time.Second
	s.StreamIdleTimeout = time.Duration(idleSeconds) * time.Second
	s.UpstreamCheckTimeout = time.Duration(probeSeconds) * time.Second
	s.UpdatedAt = s.UpdatedAt.UTC()
	return s, nil
}

// InsertSeed initializes only an absent row. A concurrent first starter wins.
func (r *Repo) InsertSeed(ctx context.Context, seed Settings) error {
	in := seed.Input()
	_, err := r.pool.Exec(ctx, `INSERT INTO system_settings
		(id, gateway_key, cooldown_threshold, cooldown_duration_seconds,
		 response_header_timeout_seconds, stream_idle_timeout_seconds,
		 log_retention_days, capture_bodies, upstream_auto_check, upstream_check_timeout_seconds)
		VALUES (1, $1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (id) DO NOTHING`, in.GatewayKey, in.CooldownThreshold,
		in.CooldownDurationSeconds, in.ResponseHeaderTimeoutSeconds, in.StreamIdleTimeoutSeconds,
		in.LogRetentionDays, in.CaptureBodies, in.UpstreamAutoCheck, upstreamCheckSecondsFromInput(in))
	return err
}

// Update replaces all mutable fields and returns the database timestamp.
func (r *Repo) Update(ctx context.Context, s Settings) (time.Time, error) {
	in := s.Input()
	var updatedAt time.Time
	err := r.pool.QueryRow(ctx, `UPDATE system_settings SET
		gateway_key = $1, cooldown_threshold = $2, cooldown_duration_seconds = $3,
		response_header_timeout_seconds = $4, stream_idle_timeout_seconds = $5,
		log_retention_days = $6, capture_bodies = $7, upstream_auto_check = $8,
		upstream_check_timeout_seconds = $9, updated_at = clock_timestamp()
		WHERE id = 1 RETURNING updated_at`, in.GatewayKey, in.CooldownThreshold,
		in.CooldownDurationSeconds, in.ResponseHeaderTimeoutSeconds, in.StreamIdleTimeoutSeconds,
		in.LogRetentionDays, in.CaptureBodies, in.UpstreamAutoCheck, upstreamCheckSecondsFromInput(in)).Scan(&updatedAt)
	return updatedAt.UTC(), err
}

func upstreamCheckSecondsFromInput(in Input) int {
	if in.UpstreamCheckTimeoutSeconds == 0 {
		return int(DefaultUpstreamCheckTimeout / time.Second)
	}
	return in.UpstreamCheckTimeoutSeconds
}
