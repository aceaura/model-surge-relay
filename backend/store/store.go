// Package store persists gateway configuration in PostgreSQL. Redis, when
// configured, is only a cache-aside projection and never the authority.
package store

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

//go:embed schema.sql
var schemaFS embed.FS

var publicModelName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

const schemaLock int64 = 0x4d53525f53434845

type Store struct {
	pool  *pgxpool.Pool
	cache *cache.Cache

	// Process-local degraded snapshots used only while PostgreSQL is unreachable.
	// Maps are lazily initialized under fallbackMu so zero-value Stores never panic.
	fallbackMu      sync.Mutex
	localRoutes     []domain.Route
	localNextOffset map[string]int64
	localPins       map[string]string

	// pgCircuitUntil holds a UnixNano deadline while PG is treated as unreachable
	// (blackhole packets dropped, not RST). CAS-advanced without extension so a
	// fixed window always allows the next post-outage attempt to probe PG.
	pgCircuitUntil atomic.Int64
}

const (
	pgDataQueryTimeout = 1200 * time.Millisecond
	pgCircuitCooldown  = 2 * time.Second
)

// PGCircuitOpen reports whether PG reads/writes on degraded data paths should
// short-circuit to local snapshots for this cooldown window.
func (s *Store) PGCircuitOpen() bool {
	return time.Now().UnixNano() < s.pgCircuitUntil.Load()
}

// NotePGFailure opens the shared data-plane circuit for a fixed cooldown after
// a non-benign PG error (timeouts, network failures; ignores ErrNoRows and caller cancel).
func (s *Store) NotePGFailure(err error) {
	if err == nil || errors.Is(err, pgx.ErrNoRows) || errors.Is(err, context.Canceled) || isUpstreamFKConflict(err) {
		return
	}
	now := time.Now().UnixNano()
	until := now + int64(pgCircuitCooldown)
	for {
		cur := s.pgCircuitUntil.Load()
		if now < cur {
			return
		}
		if s.pgCircuitUntil.CompareAndSwap(cur, until) {
			slog.Warn("pg circuit open; using local snapshots", "component", "misc", "cooldown_ms", int64(pgCircuitCooldown/time.Millisecond), "error", pgLogError(err))
			return
		}
	}
}

// isUpstreamFKConflict reports SQLSTATE 23503 on a foreign key referencing upstreams(id).
// Concurrent upstream deletion between a snapshot read and the FK trigger is a benign
// race, not evidence of a PostgreSQL outage.
func isUpstreamFKConflict(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
		return false
	}
	return strings.HasSuffix(pgErr.ConstraintName, "_upstream_id_fkey")
}

// NotePGSuccess closes the circuit as soon as any authoritative PG operation succeeds.
func (s *Store) NotePGSuccess() {
	if s.pgCircuitUntil.Swap(0) != 0 {
		slog.Info("pg circuit closed; primary store recovered", "component", "misc")
	}
}

// Open pings PostgreSQL before returning and idempotently initializes or
// upgrades the schema under a transaction-scoped advisory lock.
func Open(ctx context.Context, dsn string, caches ...*cache.Cache) (*Store, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("postgres DSN is required")
	}
	poolConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("open postgres connection pool")
	}
	maxConns := envInt("MSR_PG_MAX_CONNS", 32)
	if maxConns < 1 {
		maxConns = 32
	}
	minConns := envInt("MSR_PG_MIN_CONNS", 4)
	if minConns < 0 {
		minConns = 4
	}
	if minConns > maxConns {
		minConns = maxConns
	}
	poolConfig.MaxConns = int32(maxConns)
	poolConfig.MinConns = int32(minConns)
	if poolConfig.ConnConfig.ConnectTimeout <= 0 || poolConfig.ConnConfig.ConnectTimeout > 2*time.Second {
		poolConfig.ConnConfig.ConnectTimeout = 2 * time.Second
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, errors.New("open postgres connection pool")
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	var configuredCache *cache.Cache
	if len(caches) > 0 {
		configuredCache = caches[0]
	}
	s := &Store{pool: pool, cache: configuredCache}
	if err := s.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate(ctx context.Context) error {
	ddl, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		return errors.New("read postgres schema")
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, schemaLock); err != nil {
		return fmt.Errorf("lock postgres schema: %w", err)
	}
	if _, err := tx.Exec(ctx, string(ddl)); err != nil {
		return fmt.Errorf("apply postgres schema: %w", err)
	}
	return tx.Commit(ctx)
}

func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Ping checks PostgreSQL directly with a bounded timeout and never degrades to a
// local snapshot, so /healthz accurately reports database outages.
func (s *Store) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err := s.pool.Ping(ctx)
	if err == nil {
		s.NotePGSuccess()
	}
	return err
}

func (s *Store) Close() error { s.pool.Close(); return nil }

func (s *Store) invalidateRoutes(ctx context.Context) {
	// A committed write must still invalidate when the caller disconnects. The
	// same advisory lock as route refills makes this DEL ordered after any old SET.
	// Bound the total time so a slow/unavailable PG never hangs admin handlers.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = s.routeCacheLock(ctx, func(pgx.Tx) error {
		// Invalidation remains best effort; PostgreSQL is still the authority.
		s.cache.Invalidate(ctx, RoutesCacheKey)
		return nil
	})
}

func envInt(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

type scanner interface {
	Scan(dest ...any) error
}

func requiredName(name string) error {
	if strings.TrimSpace(name) == "" {
		return apperr.Field(apperr.InvalidRequest, "name", "name is required")
	}
	return nil
}

func validateDownstreamName(name string) error {
	if err := requiredName(name); err != nil {
		return err
	}
	if !publicModelName.MatchString(name) {
		return apperr.Field(apperr.InvalidRequest, "name", "name may contain only letters, digits, dot, underscore and hyphen")
	}
	return nil
}

// Upstream CRUD. Upstreams remain independent of every Policy.
const upstreamColumns = `id, name, protocol, base_url, api_key, native_model, logo, routing,
	headers_json, defaults, overrides, efforts, effort_format, effort_in, effort_off,
	effort_budgets, effort_enabled, capabilities, strip, enabled, created_at, updated_at, compat_report`

func (s *Store) CreateUpstream(ctx context.Context, input domain.UpstreamInput) (domain.Upstream, error) {
	input.Protocol = domain.NormalizeProtocol(input.Protocol)
	input, err := domain.NormalizeUpstreamEffort(input)
	if err != nil {
		return domain.Upstream{}, err
	}
	input.Routing, err = domain.NormalizeUpstreamRouting(input.Routing)
	if err != nil {
		return domain.Upstream{}, err
	}
	input.Capabilities, err = domain.NormalizeCapabilities(input.Capabilities)
	if err != nil {
		return domain.Upstream{}, apperr.Field(apperr.InvalidRequest, "capabilities", err.Error())
	}
	if err := validateUpstream(input); err != nil {
		return domain.Upstream{}, err
	}
	id, err := domain.NewID()
	if err != nil {
		return domain.Upstream{}, err
	}
	now := pgTime(time.Now())
	logo, _ := json.Marshal(input.Logo.Normalized())
	routing, _ := json.Marshal(input.Routing)
	headers, _ := json.Marshal(nonNilHeaders(input.Headers))
	defaults, _ := json.Marshal(nonNilObject(input.Defaults))
	overrides, _ := json.Marshal(nonNilObject(input.Overrides))
	efforts, _ := json.Marshal(input.Efforts)
	effortBudgets, _ := json.Marshal(input.EffortBudgets)
	capabilities, _ := json.Marshal(input.Capabilities)
	strip, _ := json.Marshal(nonNilStrip(input.Strip))
	upstream, err := scanUpstream(s.pool.QueryRow(ctx, `INSERT INTO upstreams
		(id, name, protocol, base_url, api_key, native_model, logo, routing, headers_json, defaults, overrides,
		 efforts, effort_format, effort_in, effort_off, effort_budgets, effort_enabled, capabilities, strip, enabled, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9::jsonb, $10::jsonb, $11::jsonb,
			$12::jsonb, $13, $14, $15, $16::jsonb, $17, $18::jsonb, $19::jsonb, $20, $21, $22)
		RETURNING `+upstreamColumns, id, strings.TrimSpace(input.Name), input.Protocol, cleanBaseURL(input.BaseURL), *input.APIKey,
		strings.TrimSpace(input.NativeModel), string(logo), string(routing), string(headers), string(defaults), string(overrides),
		string(efforts), input.EffortFormat, input.EffortIn, input.EffortOff, string(effortBudgets), input.EffortEnabled,
		string(capabilities), string(strip), input.Enabled, now, now))
	if err != nil {
		return domain.Upstream{}, err
	}
	s.invalidateRoutes(ctx)
	return upstream, nil
}

func (s *Store) ListUpstreams(ctx context.Context) ([]domain.Upstream, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+upstreamColumns+` FROM upstreams
		ORDER BY lower(name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanUpstreams(rows)
}

func (s *Store) GetUpstream(ctx context.Context, id string) (domain.Upstream, error) {
	upstream, err := scanUpstream(s.pool.QueryRow(ctx, `SELECT `+upstreamColumns+` FROM upstreams WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Upstream{}, apperr.New(apperr.NotFound, "upstream not found")
	}
	return upstream, err
}

func (s *Store) UpdateUpstream(ctx context.Context, id string, input domain.UpstreamInput) (domain.Upstream, error) {
	input.Protocol = domain.NormalizeProtocol(input.Protocol)
	input, err := domain.NormalizeUpstreamEffort(input)
	if err != nil {
		return domain.Upstream{}, err
	}
	input.Routing, err = domain.NormalizeUpstreamRouting(input.Routing)
	if err != nil {
		return domain.Upstream{}, err
	}
	input.Capabilities, err = domain.NormalizeCapabilities(input.Capabilities)
	if err != nil {
		return domain.Upstream{}, apperr.Field(apperr.InvalidRequest, "capabilities", err.Error())
	}
	if err := validateUpstream(input); err != nil {
		return domain.Upstream{}, err
	}
	now := pgTime(time.Now())
	logo, _ := json.Marshal(input.Logo.Normalized())
	routing, _ := json.Marshal(input.Routing)
	headers, _ := json.Marshal(nonNilHeaders(input.Headers))
	defaults, _ := json.Marshal(nonNilObject(input.Defaults))
	overrides, _ := json.Marshal(nonNilObject(input.Overrides))
	efforts, _ := json.Marshal(input.Efforts)
	effortBudgets, _ := json.Marshal(input.EffortBudgets)
	capabilities, _ := json.Marshal(input.Capabilities)
	strip, _ := json.Marshal(nonNilStrip(input.Strip))

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.Upstream{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := lockReferencingPoliciesTx(ctx, tx, id); err != nil {
		return domain.Upstream{}, err
	}
	var oldAPIKey, oldBaseURL, oldNativeModel string
	var oldProtocol domain.Protocol
	if err := tx.QueryRow(ctx, `SELECT api_key, protocol, base_url, native_model FROM upstreams WHERE id = $1 FOR UPDATE`, id).Scan(&oldAPIKey, &oldProtocol, &oldBaseURL, &oldNativeModel); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Upstream{}, apperr.New(apperr.NotFound, "upstream not found")
		}
		return domain.Upstream{}, err
	}
	if oldProtocol != input.Protocol {
		if err := assertUpstreamProtocolKeepsPoliciesSingle(ctx, tx, id, input.Protocol); err != nil {
			return domain.Upstream{}, err
		}
	}
	newAPIKey := *input.APIKey
	oldFP := domain.CredentialFingerprint(oldAPIKey)
	newFP := domain.CredentialFingerprint(newAPIKey)
	storedFP := ""
	var runtimeID string
	err = tx.QueryRow(ctx, `SELECT upstream_id, credential_fingerprint FROM upstream_runtime WHERE upstream_id = $1`, id).
		Scan(&runtimeID, &storedFP)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return domain.Upstream{}, err
	}
	credentialChanged := oldFP != newFP || (storedFP != "" && storedFP != newFP)
	switch {
	case credentialChanged:
		// Never insert a runtime row here so untouched upstreams keep HasRecord=false.
		if _, err := tx.Exec(ctx, `UPDATE upstream_runtime SET cooling_until = NULL, probe_until = NULL,
			consecutive_failures = 0, success_ewma = NULL, cooldown_level = 0, cooldown_reason = '',
			cooldown_base_seconds = 0, credential_fingerprint = $2 WHERE upstream_id = $1`, id, newFP); err != nil {
			return domain.Upstream{}, err
		}
	case storedFP == "" && runtimeID != "":
		if _, err := tx.Exec(ctx, `UPDATE upstream_runtime SET credential_fingerprint = $2
			WHERE upstream_id = $1 AND credential_fingerprint = ''`, id, newFP); err != nil {
			return domain.Upstream{}, err
		}
	}

	cleanURL := cleanBaseURL(input.BaseURL)
	cleanModel := strings.TrimSpace(input.NativeModel)
	invalidateReport := oldProtocol != input.Protocol || oldBaseURL != cleanURL || oldAPIKey != newAPIKey || oldNativeModel != cleanModel
	upstream, err := scanUpstream(tx.QueryRow(ctx, `UPDATE upstreams SET name = $1, protocol = $2, base_url = $3,
		api_key = $4, native_model = $5, logo = $6::jsonb, routing = $7::jsonb, headers_json = $8::jsonb, defaults = $9::jsonb,
		overrides = $10::jsonb, efforts = $11::jsonb, effort_format = $12, effort_in = $13, effort_off = $14,
		effort_budgets = $15::jsonb, effort_enabled = $16, capabilities = $17::jsonb, strip = $18::jsonb, enabled = $19, updated_at = $20,
		compat_report = CASE WHEN $22 THEN '{}'::jsonb ELSE compat_report END
		WHERE id = $21
		RETURNING `+upstreamColumns, strings.TrimSpace(input.Name), input.Protocol, cleanURL, newAPIKey,
		cleanModel, string(logo), string(routing), string(headers), string(defaults), string(overrides),
		string(efforts), input.EffortFormat, input.EffortIn, input.EffortOff, string(effortBudgets), input.EffortEnabled,
		string(capabilities), string(strip), input.Enabled, now, id, invalidateReport))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Upstream{}, apperr.New(apperr.NotFound, "upstream not found")
	}
	if err != nil {
		return domain.Upstream{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Upstream{}, err
	}
	s.invalidateRoutes(ctx)
	return upstream, nil
}

// SetUpstreamEnabled changes only the administrative enable switch. It never
// validates or rewrites the stored credential, including legacy empty values.
func (s *Store) SetUpstreamEnabled(ctx context.Context, id string, enabled bool) (domain.Upstream, error) {
	upstream, err := scanUpstream(s.pool.QueryRow(ctx, `UPDATE upstreams SET enabled = $1, updated_at = $2
		WHERE id = $3 RETURNING `+upstreamColumns, enabled, pgTime(time.Now()), id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Upstream{}, apperr.New(apperr.NotFound, "upstream not found")
	}
	if err != nil {
		return domain.Upstream{}, err
	}
	s.invalidateRoutes(ctx)
	return upstream, nil
}

func (s *Store) DeleteUpstream(ctx context.Context, id string) error {
	result, err := s.pool.Exec(ctx, `DELETE FROM upstreams WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, "upstream not found")
	}
	s.invalidateRoutes(ctx)
	return nil
}

func scanUpstreams(rows pgx.Rows) ([]domain.Upstream, error) {
	upstreams := make([]domain.Upstream, 0)
	for rows.Next() {
		upstream, err := scanUpstream(rows)
		if err != nil {
			return nil, err
		}
		upstreams = append(upstreams, upstream)
	}
	return upstreams, rows.Err()
}

func scanUpstream(row scanner) (domain.Upstream, error) {
	var upstream domain.Upstream
	var protocol string
	var headers, defaults, overrides, efforts, effortBudgets, capabilities, strip, logo, routing, compatReport []byte
	if err := row.Scan(&upstream.ID, &upstream.Name, &protocol, &upstream.BaseURL, &upstream.APIKey,
		&upstream.NativeModel, &logo, &routing, &headers, &defaults, &overrides, &efforts,
		&upstream.EffortFormat, &upstream.EffortIn, &upstream.EffortOff, &effortBudgets, &upstream.EffortEnabled,
		&capabilities, &strip, &upstream.Enabled, &upstream.CreatedAt, &upstream.UpdatedAt, &compatReport); err != nil {
		return domain.Upstream{}, err
	}
	if len(compatReport) > 0 {
		var trimmed = strings.TrimSpace(string(compatReport))
		if trimmed != "" && trimmed != "{}" {
			report := &domain.CompatibilityReport{}
			if err := json.Unmarshal(compatReport, report); err == nil && !report.CheckedAt.IsZero() {
				upstream.CompatReport = report
			}
		}
	}
	upstream.Protocol = domain.Protocol(protocol)
	if err := decodeUpstreamJSON(&upstream, logo, routing, headers, defaults, overrides, efforts, effortBudgets, capabilities, strip); err != nil {
		return domain.Upstream{}, err
	}
	upstream.CreatedAt = upstream.CreatedAt.UTC()
	upstream.UpdatedAt = upstream.UpdatedAt.UTC()
	return upstream, nil
}

func decodeUpstreamJSON(upstream *domain.Upstream, logo, routing, headers, defaults, overrides, efforts, effortBudgets, capabilities, strip []byte) error {
	if err := json.Unmarshal(logo, &upstream.Logo); err != nil {
		return errors.New("decode upstream logo")
	}
	upstream.Logo = upstream.Logo.Normalized()
	if err := json.Unmarshal(routing, &upstream.Routing); err != nil {
		return errors.New("decode upstream routing")
	}
	normalizedRouting, err := domain.NormalizeUpstreamRouting(upstream.Routing)
	if err != nil {
		return errors.New("decode upstream routing")
	}
	upstream.Routing = normalizedRouting
	upstream.Headers = make(map[string]string)
	if err := json.Unmarshal(headers, &upstream.Headers); err != nil {
		return errors.New("decode upstream headers")
	}
	if err := decodeJSONObject(defaults, &upstream.Defaults); err != nil {
		return errors.New("decode upstream defaults")
	}
	if err := decodeJSONObject(overrides, &upstream.Overrides); err != nil {
		return errors.New("decode upstream overrides")
	}
	upstream.Efforts = make([]domain.EffortEntry, 0)
	if err := json.Unmarshal(efforts, &upstream.Efforts); err != nil {
		return errors.New("decode upstream efforts")
	}
	if upstream.Efforts == nil {
		upstream.Efforts = make([]domain.EffortEntry, 0)
	}
	upstream.EffortBudgets = make(map[string]int)
	if err := json.Unmarshal(effortBudgets, &upstream.EffortBudgets); err != nil {
		return errors.New("decode upstream effort budgets")
	}
	if upstream.EffortBudgets == nil {
		upstream.EffortBudgets = make(map[string]int)
	}
	if err := json.Unmarshal(capabilities, &upstream.Capabilities); err != nil {
		return errors.New("decode upstream capabilities")
	}
	normalizedCapabilities, err := domain.NormalizeCapabilities(upstream.Capabilities)
	if err != nil {
		return errors.New("decode upstream capabilities")
	}
	upstream.Capabilities = normalizedCapabilities
	upstream.Strip = make([]string, 0)
	if err := json.Unmarshal(strip, &upstream.Strip); err != nil {
		return errors.New("decode upstream strip")
	}
	return nil
}

func decodeJSONObject(raw []byte, target *map[string]any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if *target == nil {
		*target = make(map[string]any)
	}
	return nil
}

func ValidateUpstreamInput(input domain.UpstreamInput) error {
	input.Protocol = domain.NormalizeProtocol(input.Protocol)
	return validateUpstream(input)
}

func (s *Store) SaveUpstreamCompatibilityReport(ctx context.Context, id string, report domain.CompatibilityReport) error {
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	result, err := s.pool.Exec(ctx, `UPDATE upstreams SET compat_report = $2::jsonb WHERE id = $1`, id, string(raw))
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, "upstream not found")
	}
	return nil
}

// SaveUpstreamCompatibilityReportIfTargetMatches atomically stores the report only
// while the probed target columns still equal the probed upstream snapshot. It
// returns false without error when the probe target changed or the row was deleted,
// closing the check-then-act window before an unconditional UPDATE.
func (s *Store) SaveUpstreamCompatibilityReportIfTargetMatches(ctx context.Context, id string, target domain.Upstream, report domain.CompatibilityReport) (bool, error) {
	raw, err := json.Marshal(report)
	if err != nil {
		return false, err
	}
	res, err := s.pool.Exec(ctx, `UPDATE upstreams SET compat_report = $2::jsonb
		WHERE id = $1 AND protocol = $3 AND base_url = $4 AND api_key = $5 AND native_model = $6
		  AND effort_enabled = $7 AND effort_format = $8`,
		id, string(raw), target.Protocol, target.BaseURL, target.APIKey, target.NativeModel, target.EffortEnabled, target.EffortFormat)
	if err != nil {
		return false, err
	}
	return res.RowsAffected() == 1, nil
}

func validateUpstream(input domain.UpstreamInput) error {
	if err := requiredName(input.Name); err != nil {
		return err
	}
	if input.APIKey == nil || strings.TrimSpace(*input.APIKey) == "" {
		return apperr.Field(apperr.InvalidRequest, "api_key", "api_key is required")
	}
	if !input.Protocol.Valid() {
		return apperr.Field(apperr.InvalidRequest, "protocol", "protocol must be chat_completions, responses or anthropic")
	}
	rawURL := strings.TrimSpace(input.BaseURL)
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return apperr.Field(apperr.InvalidRequest, "base_url", "base_url must be an absolute HTTP(S) URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return apperr.Field(apperr.InvalidRequest, "base_url", "base_url must not contain credentials, query or fragment")
	}
	if strings.TrimSpace(input.NativeModel) == "" {
		return apperr.Field(apperr.InvalidRequest, "native_model", "native_model is required")
	}
	if err := domain.ValidateLogo(input.Logo); err != nil {
		return err
	}
	if err := domain.ValidateUpstreamRouting(input.Routing); err != nil {
		return err
	}
	for name, value := range input.Headers {
		lower := strings.ToLower(name)
		if lower == "authorization" || lower == "x-api-key" {
			return apperr.Field(apperr.InvalidRequest, "headers", "custom headers cannot override Authorization or x-api-key")
		}
		if !validHeaderName(name) || !validHeaderValue(value) {
			return apperr.Field(apperr.InvalidRequest, "headers", "invalid custom header")
		}
	}
	if _, err := json.Marshal(nonNilObject(input.Defaults)); err != nil {
		return apperr.Field(apperr.InvalidRequest, "defaults", "defaults must contain only JSON values")
	}
	if _, err := json.Marshal(nonNilObject(input.Overrides)); err != nil {
		return apperr.Field(apperr.InvalidRequest, "overrides", "overrides must contain only JSON values")
	}
	for _, path := range input.Strip {
		if !validStripPath(path) {
			return apperr.Field(apperr.InvalidRequest, "strip", "strip paths must have non-empty dot-separated segments")
		}
	}
	return nil
}

// validHeaderValue implements RFC 7230 field-value: HTAB, visible ASCII and obs-text
// are allowed; NUL, other C0 controls and DEL are rejected before persistence.
func validHeaderValue(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c == '\t' || (c >= 0x20 && c != 0x7f) {
			continue
		}
		return false
	}
	return true
}

func cleanBaseURL(value string) string {
	return strings.TrimRight(strings.TrimSpace(value), "/")
}

func validStripPath(path string) bool {
	if path == "" {
		return false
	}
	for _, segment := range strings.Split(path, ".") {
		if segment == "" {
			return false
		}
	}
	return true
}

func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", r) {
			continue
		}
		return false
	}
	return true
}

func nonNilHeaders(headers map[string]string) map[string]string {
	if headers == nil {
		return map[string]string{}
	}
	return headers
}

func nonNilObject(object map[string]any) map[string]any {
	if object == nil {
		return map[string]any{}
	}
	return object
}

func nonNilStrip(strip []string) []string {
	if strip == nil {
		return []string{}
	}
	return strip
}

func nonNilEfforts(efforts []domain.EffortEntry) []domain.EffortEntry {
	return append([]domain.EffortEntry{}, efforts...)
}

func nonNilEffortBudgets(budgets map[string]int) map[string]int {
	out := make(map[string]int, len(budgets))
	for name, value := range budgets {
		out[name] = value
	}
	return out
}

func pgTime(value time.Time) time.Time { return value.UTC().Truncate(time.Microsecond) }

func isUnique(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func isForeignKey(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

func pgLogError(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(err.Error())
	runes := []rune(msg)
	if len(runes) > 200 {
		runes = runes[:200]
	}
	return string(runes)
}
