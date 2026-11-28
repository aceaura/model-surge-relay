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
	"net/url"
	"regexp"
	"strings"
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
}

// Open pings PostgreSQL before returning and idempotently initializes or
// upgrades the schema under a transaction-scoped advisory lock.
func Open(ctx context.Context, dsn string, caches ...*cache.Cache) (*Store, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("postgres DSN is required")
	}
	pool, err := pgxpool.New(ctx, dsn)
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

func (s *Store) Pool() *pgxpool.Pool            { return s.pool }
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }
func (s *Store) Close() error                   { s.pool.Close(); return nil }

func (s *Store) invalidateRoutes(ctx context.Context) {
	// A committed write must still invalidate when the caller disconnects. All
	// topology changes share one snapshot key so indirect N:N effects cannot be
	// left stale in Redis.
	s.cache.Invalidate(context.WithoutCancel(ctx), cache.RoutesKey())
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

// Group CRUD. Groups are internal and may be shared by any downstreams.
func (s *Store) CreateGroup(ctx context.Context, name, note string, enabled bool) (domain.Group, error) {
	name = strings.TrimSpace(name)
	if err := requiredName(name); err != nil {
		return domain.Group{}, err
	}
	id, err := domain.NewID()
	if err != nil {
		return domain.Group{}, err
	}
	now := pgTime(time.Now())
	group, err := scanGroup(s.pool.QueryRow(ctx, `INSERT INTO groups
		(id, name, note, enabled, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, name, note, enabled, created_at, updated_at`, id, name, note, enabled, now, now))
	if isUnique(err) {
		return domain.Group{}, apperr.Field(apperr.Conflict, "name", "a group with this name already exists")
	}
	if err != nil {
		return domain.Group{}, err
	}
	s.invalidateRoutes(ctx)
	return group, nil
}

func (s *Store) ListGroups(ctx context.Context) ([]domain.Group, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, note, enabled, created_at, updated_at
		FROM groups ORDER BY lower(name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := make([]domain.Group, 0)
	for rows.Next() {
		group, err := scanGroup(rows)
		if err != nil {
			return nil, err
		}
		groups = append(groups, group)
	}
	return groups, rows.Err()
}

func (s *Store) GetGroup(ctx context.Context, id string) (domain.Group, error) {
	group, err := scanGroup(s.pool.QueryRow(ctx, `SELECT id, name, note, enabled, created_at, updated_at FROM groups WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Group{}, apperr.New(apperr.NotFound, "group not found")
	}
	return group, err
}

func (s *Store) UpdateGroup(ctx context.Context, id, name, note string, enabled bool) (domain.Group, error) {
	name = strings.TrimSpace(name)
	if err := requiredName(name); err != nil {
		return domain.Group{}, err
	}
	now := pgTime(time.Now())
	group, err := scanGroup(s.pool.QueryRow(ctx, `UPDATE groups SET name = $1, note = $2, enabled = $3, updated_at = $4
		WHERE id = $5 RETURNING id, name, note, enabled, created_at, updated_at`, name, note, enabled, now, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Group{}, apperr.New(apperr.NotFound, "group not found")
	}
	if isUnique(err) {
		return domain.Group{}, apperr.Field(apperr.Conflict, "name", "a group with this name already exists")
	}
	if err != nil {
		return domain.Group{}, err
	}
	s.invalidateRoutes(ctx)
	return group, nil
}

func (s *Store) DeleteGroup(ctx context.Context, id string) error {
	result, err := s.pool.Exec(ctx, `DELETE FROM groups WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, "group not found")
	}
	s.invalidateRoutes(ctx)
	return nil
}

func scanGroup(row scanner) (domain.Group, error) {
	var group domain.Group
	if err := row.Scan(&group.ID, &group.Name, &group.Note, &group.Enabled, &group.CreatedAt, &group.UpdatedAt); err != nil {
		return domain.Group{}, err
	}
	group.CreatedAt = group.CreatedAt.UTC()
	group.UpdatedAt = group.UpdatedAt.UTC()
	return group, nil
}

// Upstream CRUD. Upstreams have no group_id or position columns.
const upstreamColumns = `id, name, protocol, base_url, api_key, native_model,
	headers_json, defaults, overrides, strip, enabled, created_at, updated_at`

func (s *Store) CreateUpstream(ctx context.Context, input domain.UpstreamInput) (domain.Upstream, error) {
	if err := validateUpstream(input); err != nil {
		return domain.Upstream{}, err
	}
	id, err := domain.NewID()
	if err != nil {
		return domain.Upstream{}, err
	}
	key := ""
	if input.APIKey != nil {
		key = *input.APIKey
	}
	now := pgTime(time.Now())
	headers, _ := json.Marshal(nonNilHeaders(input.Headers))
	defaults, _ := json.Marshal(nonNilObject(input.Defaults))
	overrides, _ := json.Marshal(nonNilObject(input.Overrides))
	strip, _ := json.Marshal(nonNilStrip(input.Strip))
	upstream, err := scanUpstream(s.pool.QueryRow(ctx, `INSERT INTO upstreams
		(id, name, protocol, base_url, api_key, native_model, headers_json, defaults, overrides, strip, enabled, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9::jsonb, $10::jsonb, $11, $12, $13)
		RETURNING `+upstreamColumns, id, strings.TrimSpace(input.Name), input.Protocol, cleanBaseURL(input.BaseURL), key,
		strings.TrimSpace(input.NativeModel), string(headers), string(defaults), string(overrides), string(strip), input.Enabled, now, now))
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
	if err := validateUpstream(input); err != nil {
		return domain.Upstream{}, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.Upstream{}, err
	}
	defer tx.Rollback(ctx)
	previous, err := scanUpstream(tx.QueryRow(ctx, `SELECT `+upstreamColumns+` FROM upstreams WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Upstream{}, apperr.New(apperr.NotFound, "upstream not found")
	}
	if err != nil {
		return domain.Upstream{}, err
	}
	key := previous.APIKey
	if input.APIKey != nil {
		key = *input.APIKey
	}
	now := pgTime(time.Now())
	headers, _ := json.Marshal(nonNilHeaders(input.Headers))
	defaults, _ := json.Marshal(nonNilObject(input.Defaults))
	overrides, _ := json.Marshal(nonNilObject(input.Overrides))
	strip, _ := json.Marshal(nonNilStrip(input.Strip))
	upstream, err := scanUpstream(tx.QueryRow(ctx, `UPDATE upstreams SET name = $1, protocol = $2, base_url = $3,
		api_key = $4, native_model = $5, headers_json = $6::jsonb, defaults = $7::jsonb,
		overrides = $8::jsonb, strip = $9::jsonb, enabled = $10, updated_at = $11 WHERE id = $12
		RETURNING `+upstreamColumns, strings.TrimSpace(input.Name), input.Protocol, cleanBaseURL(input.BaseURL), key,
		strings.TrimSpace(input.NativeModel), string(headers), string(defaults), string(overrides), string(strip), input.Enabled, now, id))
	if err != nil {
		return domain.Upstream{}, err
	}
	if err := tx.Commit(ctx); err != nil {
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
	var headers, defaults, overrides, strip []byte
	if err := row.Scan(&upstream.ID, &upstream.Name, &protocol, &upstream.BaseURL, &upstream.APIKey,
		&upstream.NativeModel, &headers, &defaults, &overrides, &strip, &upstream.Enabled,
		&upstream.CreatedAt, &upstream.UpdatedAt); err != nil {
		return domain.Upstream{}, err
	}
	upstream.Protocol = domain.Protocol(protocol)
	if err := decodeUpstreamJSON(&upstream, headers, defaults, overrides, strip); err != nil {
		return domain.Upstream{}, err
	}
	upstream.CreatedAt = upstream.CreatedAt.UTC()
	upstream.UpdatedAt = upstream.UpdatedAt.UTC()
	return upstream, nil
}

func decodeUpstreamJSON(upstream *domain.Upstream, headers, defaults, overrides, strip []byte) error {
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

// Group ↔ Upstream N:N binding API. Replacing edges never deletes an upstream.
func (s *Store) ListGroupUpstreams(ctx context.Context, groupID string) ([]domain.GroupUpstreamBinding, error) {
	if _, err := s.GetGroup(ctx, groupID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT gu.enabled, gu.position, u.id, u.name, u.protocol,
		u.base_url, u.api_key, u.native_model, u.headers_json, u.defaults, u.overrides,
		u.strip, u.enabled, u.created_at, u.updated_at
		FROM group_upstreams gu JOIN upstreams u ON u.id = gu.upstream_id
		WHERE gu.group_id = $1 ORDER BY gu.position, lower(u.name), u.id`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bindings := make([]domain.GroupUpstreamBinding, 0)
	for rows.Next() {
		var binding domain.GroupUpstreamBinding
		var protocol string
		var headers, defaults, overrides, strip []byte
		upstream := &binding.Upstream
		if err := rows.Scan(&binding.Enabled, &binding.Position, &upstream.ID, &upstream.Name,
			&protocol, &upstream.BaseURL, &upstream.APIKey, &upstream.NativeModel, &headers,
			&defaults, &overrides, &strip, &upstream.Enabled, &upstream.CreatedAt, &upstream.UpdatedAt); err != nil {
			return nil, err
		}
		binding.UpstreamID = upstream.ID
		upstream.Protocol = domain.Protocol(protocol)
		if err := decodeUpstreamJSON(upstream, headers, defaults, overrides, strip); err != nil {
			return nil, err
		}
		upstream.CreatedAt = upstream.CreatedAt.UTC()
		upstream.UpdatedAt = upstream.UpdatedAt.UTC()
		bindings = append(bindings, binding)
	}
	return bindings, rows.Err()
}

func (s *Store) ReplaceGroupUpstreams(ctx context.Context, groupID string, inputs []domain.GroupUpstreamBindingInput) ([]domain.GroupUpstreamBinding, error) {
	if inputs == nil {
		return nil, apperr.Field(apperr.InvalidRequest, "bindings", "bindings must be an array")
	}
	seen := make(map[string]bool, len(inputs))
	for index, input := range inputs {
		if input.UpstreamID == "" {
			return nil, apperr.Field(apperr.InvalidRequest, fmt.Sprintf("bindings[%d].upstream_id", index), "upstream_id is required")
		}
		if seen[input.UpstreamID] {
			return nil, apperr.Field(apperr.InvalidRequest, fmt.Sprintf("bindings[%d].upstream_id", index), "upstream binding is duplicated")
		}
		seen[input.UpstreamID] = true
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM groups WHERE id = $1)`, groupID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, apperr.New(apperr.NotFound, "group not found")
	}
	for index, input := range inputs {
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM upstreams WHERE id = $1)`, input.UpstreamID).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return nil, apperr.Field(apperr.InvalidRequest, fmt.Sprintf("bindings[%d].upstream_id", index), "upstream does not exist")
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM group_upstreams WHERE group_id = $1`, groupID); err != nil {
		return nil, err
	}
	for position, input := range inputs {
		if _, err := tx.Exec(ctx, `INSERT INTO group_upstreams (group_id, upstream_id, enabled, position)
			VALUES ($1, $2, $3, $4)`, groupID, input.UpstreamID, input.Enabled, position); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	s.invalidateRoutes(ctx)
	return s.ListGroupUpstreams(ctx, groupID)
}

// Downstream CRUD. Downstream names are the only public model names.
func (s *Store) CreateDownstream(ctx context.Context, name, note string, enabled bool) (domain.Downstream, error) {
	name = strings.TrimSpace(name)
	if err := validateDownstreamName(name); err != nil {
		return domain.Downstream{}, err
	}
	id, err := domain.NewID()
	if err != nil {
		return domain.Downstream{}, err
	}
	now := pgTime(time.Now())
	downstream, err := scanDownstream(s.pool.QueryRow(ctx, `INSERT INTO downstreams
		(id, name, note, enabled, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, name, note, enabled, created_at, updated_at`, id, name, note, enabled, now, now))
	if isUnique(err) {
		return domain.Downstream{}, apperr.Field(apperr.Conflict, "name", "a downstream with this name already exists")
	}
	if err != nil {
		return domain.Downstream{}, err
	}
	s.invalidateRoutes(ctx)
	return downstream, nil
}

func (s *Store) ListDownstreams(ctx context.Context) ([]domain.Downstream, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, note, enabled, created_at, updated_at
		FROM downstreams ORDER BY lower(name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	downstreams := make([]domain.Downstream, 0)
	for rows.Next() {
		downstream, err := scanDownstream(rows)
		if err != nil {
			return nil, err
		}
		downstreams = append(downstreams, downstream)
	}
	return downstreams, rows.Err()
}

func (s *Store) GetDownstream(ctx context.Context, id string) (domain.Downstream, error) {
	downstream, err := scanDownstream(s.pool.QueryRow(ctx, `SELECT id, name, note, enabled, created_at, updated_at FROM downstreams WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Downstream{}, apperr.New(apperr.NotFound, "downstream not found")
	}
	return downstream, err
}

func (s *Store) UpdateDownstream(ctx context.Context, id, name, note string, enabled bool) (domain.Downstream, error) {
	name = strings.TrimSpace(name)
	if err := validateDownstreamName(name); err != nil {
		return domain.Downstream{}, err
	}
	now := pgTime(time.Now())
	downstream, err := scanDownstream(s.pool.QueryRow(ctx, `UPDATE downstreams SET name = $1, note = $2, enabled = $3, updated_at = $4
		WHERE id = $5 RETURNING id, name, note, enabled, created_at, updated_at`, name, note, enabled, now, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Downstream{}, apperr.New(apperr.NotFound, "downstream not found")
	}
	if isUnique(err) {
		return domain.Downstream{}, apperr.Field(apperr.Conflict, "name", "a downstream with this name already exists")
	}
	if err != nil {
		return domain.Downstream{}, err
	}
	s.invalidateRoutes(ctx)
	return downstream, nil
}

func (s *Store) DeleteDownstream(ctx context.Context, id string) error {
	result, err := s.pool.Exec(ctx, `DELETE FROM downstreams WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, "downstream not found")
	}
	s.invalidateRoutes(ctx)
	return nil
}

func scanDownstream(row scanner) (domain.Downstream, error) {
	var downstream domain.Downstream
	if err := row.Scan(&downstream.ID, &downstream.Name, &downstream.Note, &downstream.Enabled,
		&downstream.CreatedAt, &downstream.UpdatedAt); err != nil {
		return domain.Downstream{}, err
	}
	downstream.CreatedAt = downstream.CreatedAt.UTC()
	downstream.UpdatedAt = downstream.UpdatedAt.UTC()
	return downstream, nil
}

// Downstream ↔ Group N:N binding API. Replacing edges never deletes a group.
func (s *Store) ListDownstreamGroups(ctx context.Context, downstreamID string) ([]domain.DownstreamGroupBinding, error) {
	if _, err := s.GetDownstream(ctx, downstreamID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT dg.enabled, dg.position, g.id, g.name, g.note,
		g.enabled, g.created_at, g.updated_at FROM downstream_groups dg
		JOIN groups g ON g.id = dg.group_id WHERE dg.downstream_id = $1
		ORDER BY dg.position, lower(g.name), g.id`, downstreamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bindings := make([]domain.DownstreamGroupBinding, 0)
	for rows.Next() {
		var binding domain.DownstreamGroupBinding
		if err := rows.Scan(&binding.Enabled, &binding.Position, &binding.Group.ID, &binding.Group.Name,
			&binding.Group.Note, &binding.Group.Enabled, &binding.Group.CreatedAt, &binding.Group.UpdatedAt); err != nil {
			return nil, err
		}
		binding.GroupID = binding.Group.ID
		binding.Group.CreatedAt = binding.Group.CreatedAt.UTC()
		binding.Group.UpdatedAt = binding.Group.UpdatedAt.UTC()
		bindings = append(bindings, binding)
	}
	return bindings, rows.Err()
}

func (s *Store) ReplaceDownstreamGroups(ctx context.Context, downstreamID string, inputs []domain.DownstreamGroupBindingInput) ([]domain.DownstreamGroupBinding, error) {
	if inputs == nil {
		return nil, apperr.Field(apperr.InvalidRequest, "bindings", "bindings must be an array")
	}
	seen := make(map[string]bool, len(inputs))
	for index, input := range inputs {
		if input.GroupID == "" {
			return nil, apperr.Field(apperr.InvalidRequest, fmt.Sprintf("bindings[%d].group_id", index), "group_id is required")
		}
		if seen[input.GroupID] {
			return nil, apperr.Field(apperr.InvalidRequest, fmt.Sprintf("bindings[%d].group_id", index), "group binding is duplicated")
		}
		seen[input.GroupID] = true
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM downstreams WHERE id = $1)`, downstreamID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, apperr.New(apperr.NotFound, "downstream not found")
	}
	for index, input := range inputs {
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM groups WHERE id = $1)`, input.GroupID).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return nil, apperr.Field(apperr.InvalidRequest, fmt.Sprintf("bindings[%d].group_id", index), "group does not exist")
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM downstream_groups WHERE downstream_id = $1`, downstreamID); err != nil {
		return nil, err
	}
	for position, input := range inputs {
		if _, err := tx.Exec(ctx, `INSERT INTO downstream_groups (downstream_id, group_id, enabled, position)
			VALUES ($1, $2, $3, $4)`, downstreamID, input.GroupID, input.Enabled, position); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	s.invalidateRoutes(ctx)
	return s.ListDownstreamGroups(ctx, downstreamID)
}

// UpstreamGroups returns every current N:N location for runtime display.
func (s *Store) UpstreamGroups(ctx context.Context) (map[string][]domain.Group, error) {
	upstreams, err := s.ListUpstreams(ctx)
	if err != nil {
		return nil, err
	}
	locations := make(map[string][]domain.Group, len(upstreams))
	for _, upstream := range upstreams {
		locations[upstream.ID] = make([]domain.Group, 0)
	}
	rows, err := s.pool.Query(ctx, `SELECT gu.upstream_id, g.id, g.name, g.note, g.enabled,
		g.created_at, g.updated_at FROM group_upstreams gu JOIN groups g ON g.id = gu.group_id
		ORDER BY lower(g.name), g.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var upstreamID string
		group, err := scanGroupWithPrefix(rows, &upstreamID)
		if err != nil {
			return nil, err
		}
		locations[upstreamID] = append(locations[upstreamID], group)
	}
	return locations, rows.Err()
}

func scanGroupWithPrefix(row scanner, prefix *string) (domain.Group, error) {
	var group domain.Group
	if err := row.Scan(prefix, &group.ID, &group.Name, &group.Note, &group.Enabled,
		&group.CreatedAt, &group.UpdatedAt); err != nil {
		return domain.Group{}, err
	}
	group.CreatedAt = group.CreatedAt.UTC()
	group.UpdatedAt = group.UpdatedAt.UTC()
	return group, nil
}

// Private cached route DTOs retain credentials inside the trusted PG/Redis
// boundary. Public admin DTOs always use domain.UpstreamRead.
type routeDownstream struct {
	Downstream domain.Downstream `json:"downstream"`
	Groups     []routeGroup      `json:"groups"`
}

type routeGroup struct {
	Group     domain.Group    `json:"group"`
	Enabled   bool            `json:"enabled"`
	Position  int             `json:"position"`
	Upstreams []routeUpstream `json:"upstreams"`
}

type routeUpstream struct {
	Upstream routeUpstreamConfig `json:"upstream"`
	Enabled  bool                `json:"enabled"`
	Position int                 `json:"position"`
}

type routeUpstreamConfig struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Protocol    domain.Protocol   `json:"protocol"`
	BaseURL     string            `json:"base_url"`
	APIKey      string            `json:"api_key"`
	NativeModel string            `json:"native_model"`
	Headers     map[string]string `json:"headers"`
	Defaults    map[string]any    `json:"defaults"`
	Overrides   map[string]any    `json:"overrides"`
	Strip       []string          `json:"strip"`
	Enabled     bool              `json:"enabled"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

func newRouteUpstreamConfig(upstream domain.Upstream) routeUpstreamConfig {
	return routeUpstreamConfig{ID: upstream.ID, Name: upstream.Name, Protocol: upstream.Protocol,
		BaseURL: upstream.BaseURL, APIKey: upstream.APIKey, NativeModel: upstream.NativeModel,
		Headers: nonNilHeaders(upstream.Headers), Defaults: nonNilObject(upstream.Defaults),
		Overrides: nonNilObject(upstream.Overrides), Strip: nonNilStrip(upstream.Strip),
		Enabled: upstream.Enabled, CreatedAt: upstream.CreatedAt, UpdatedAt: upstream.UpdatedAt}
}

func (config routeUpstreamConfig) upstream() domain.Upstream {
	return domain.Upstream{ID: config.ID, Name: config.Name, Protocol: config.Protocol,
		BaseURL: config.BaseURL, APIKey: config.APIKey, NativeModel: config.NativeModel,
		Headers: nonNilHeaders(config.Headers), Defaults: nonNilObject(config.Defaults),
		Overrides: nonNilObject(config.Overrides), Strip: nonNilStrip(config.Strip),
		Enabled: config.Enabled, CreatedAt: config.CreatedAt, UpdatedAt: config.UpdatedAt}
}

func (s *Store) cachedRoutes(ctx context.Context) ([]routeDownstream, error) {
	return cache.ReadThrough(ctx, s.cache, cache.RoutesKey(), func() ([]routeDownstream, error) {
		return s.loadRoutes(ctx)
	})
}

func (s *Store) loadRoutes(ctx context.Context) ([]routeDownstream, error) {
	downstreams, err := s.ListDownstreams(ctx)
	if err != nil {
		return nil, err
	}
	routes := make([]routeDownstream, len(downstreams))
	indices := make(map[string]int, len(downstreams))
	for index, downstream := range downstreams {
		routes[index] = routeDownstream{Downstream: downstream, Groups: make([]routeGroup, 0)}
		indices[downstream.ID] = index
	}

	// Load each Group → Upstream ordered template once, then reuse it in every
	// downstream bound to that group.
	groupUpstreams := make(map[string][]routeUpstream)
	rows, err := s.pool.Query(ctx, `SELECT gu.group_id, gu.enabled, gu.position, u.id, u.name,
		u.protocol, u.base_url, u.api_key, u.native_model, u.headers_json, u.defaults,
		u.overrides, u.strip, u.enabled, u.created_at, u.updated_at
		FROM group_upstreams gu JOIN upstreams u ON u.id = gu.upstream_id
		ORDER BY gu.group_id, gu.position, lower(u.name), u.id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var groupID string
		var edge routeUpstream
		var upstream domain.Upstream
		var protocol string
		var headers, defaults, overrides, strip []byte
		if err := rows.Scan(&groupID, &edge.Enabled, &edge.Position, &upstream.ID, &upstream.Name,
			&protocol, &upstream.BaseURL, &upstream.APIKey, &upstream.NativeModel, &headers,
			&defaults, &overrides, &strip, &upstream.Enabled, &upstream.CreatedAt, &upstream.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		upstream.Protocol = domain.Protocol(protocol)
		if err := decodeUpstreamJSON(&upstream, headers, defaults, overrides, strip); err != nil {
			rows.Close()
			return nil, err
		}
		upstream.CreatedAt = upstream.CreatedAt.UTC()
		upstream.UpdatedAt = upstream.UpdatedAt.UTC()
		edge.Upstream = newRouteUpstreamConfig(upstream)
		groupUpstreams[groupID] = append(groupUpstreams[groupID], edge)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = s.pool.Query(ctx, `SELECT dg.downstream_id, dg.enabled, dg.position,
		g.id, g.name, g.note, g.enabled, g.created_at, g.updated_at
		FROM downstream_groups dg JOIN groups g ON g.id = dg.group_id
		ORDER BY dg.downstream_id, dg.position, lower(g.name), g.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var downstreamID string
		var edge routeGroup
		if err := rows.Scan(&downstreamID, &edge.Enabled, &edge.Position, &edge.Group.ID,
			&edge.Group.Name, &edge.Group.Note, &edge.Group.Enabled, &edge.Group.CreatedAt, &edge.Group.UpdatedAt); err != nil {
			return nil, err
		}
		edge.Group.CreatedAt = edge.Group.CreatedAt.UTC()
		edge.Group.UpdatedAt = edge.Group.UpdatedAt.UTC()
		edge.Upstreams = append([]routeUpstream{}, groupUpstreams[edge.Group.ID]...)
		if index, ok := indices[downstreamID]; ok {
			routes[index].Groups = append(routes[index].Groups, edge)
		}
	}
	return routes, rows.Err()
}

// Route resolves one public downstream model through both N:N layers.
func (s *Store) Route(ctx context.Context, downstreamName string) (domain.Route, error) {
	routes, err := s.cachedRoutes(ctx)
	if err != nil {
		return domain.Route{}, err
	}
	for _, route := range routes {
		if route.Downstream.Name == downstreamName {
			return publicRoute(route), nil
		}
	}
	return domain.Route{}, apperr.New(apperr.NotFound, "downstream model not found")
}

// Routes returns all snapshots for model discovery and administration dry-runs.
func (s *Store) Routes(ctx context.Context) ([]domain.Route, error) {
	routes, err := s.cachedRoutes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Route, 0, len(routes))
	for _, route := range routes {
		out = append(out, publicRoute(route))
	}
	return out, nil
}

// RouteByID resolves an administrative dry-run without trusting a public name.
func (s *Store) RouteByID(ctx context.Context, downstreamID string) (domain.Route, error) {
	routes, err := s.cachedRoutes(ctx)
	if err != nil {
		return domain.Route{}, err
	}
	for _, route := range routes {
		if route.Downstream.ID == downstreamID {
			return publicRoute(route), nil
		}
	}
	return domain.Route{}, apperr.New(apperr.NotFound, "downstream not found")
}

func publicRoute(route routeDownstream) domain.Route {
	out := domain.Route{Downstream: route.Downstream, Groups: make([]domain.RouteGroup, 0, len(route.Groups))}
	for _, group := range route.Groups {
		publicGroup := domain.RouteGroup{Group: group.Group, Enabled: group.Enabled,
			Position: group.Position, Upstreams: make([]domain.RouteUpstream, 0, len(group.Upstreams))}
		for _, upstream := range group.Upstreams {
			publicGroup.Upstreams = append(publicGroup.Upstreams, domain.RouteUpstream{
				Upstream: upstream.Upstream.upstream(), Enabled: upstream.Enabled, Position: upstream.Position,
			})
		}
		out.Groups = append(out.Groups, publicGroup)
	}
	return out
}

func validateUpstream(input domain.UpstreamInput) error {
	if err := requiredName(input.Name); err != nil {
		return err
	}
	if !input.Protocol.Valid() {
		return apperr.Field(apperr.InvalidRequest, "protocol", "protocol must be openai_chat, openai_responses or anthropic")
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
	for name, value := range input.Headers {
		lower := strings.ToLower(name)
		if lower == "authorization" || lower == "x-api-key" {
			return apperr.Field(apperr.InvalidRequest, "headers", "custom headers cannot override Authorization or x-api-key")
		}
		if !validHeaderName(name) || strings.ContainsAny(value, "\r\n") {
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

func pgTime(value time.Time) time.Time { return value.UTC().Truncate(time.Microsecond) }

func isUnique(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
