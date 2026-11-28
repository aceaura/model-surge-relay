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

// Open pings PostgreSQL before returning and idempotently initializes the
// schema under a transaction-scoped advisory lock.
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
	var c *cache.Cache
	if len(caches) > 0 {
		c = caches[0]
	}
	s := &Store{pool: pool, cache: c}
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

func (s *Store) invalidate(ctx context.Context, keys ...string) {
	// A committed write must still invalidate when the caller disconnects.
	s.cache.Invalidate(context.WithoutCancel(ctx), keys...)
}

func validateGroupName(name string) error {
	if name == "" {
		return apperr.Field(apperr.InvalidRequest, "name", "name is required")
	}
	if !publicModelName.MatchString(name) {
		return apperr.Field(apperr.InvalidRequest, "name", "name may contain only letters, digits, dot, underscore and hyphen")
	}
	return nil
}

func (s *Store) CreateGroup(ctx context.Context, name, note string, enabled bool) (domain.Group, error) {
	if err := validateGroupName(name); err != nil {
		return domain.Group{}, err
	}
	id, err := domain.NewID()
	if err != nil {
		return domain.Group{}, err
	}
	now := pgTime(time.Now())
	g, err := scanGroup(s.pool.QueryRow(ctx, `INSERT INTO groups
		(id, name, note, enabled, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, name, note, enabled, created_at, updated_at`,
		id, name, note, enabled, now, now))
	if isUnique(err) {
		return domain.Group{}, apperr.Field(apperr.Conflict, "name", "a group with this name already exists")
	}
	if err != nil {
		return domain.Group{}, err
	}
	s.invalidate(ctx, cache.GroupIDKey(id), cache.GroupNameKey(name), cache.RouteKey(id))
	return g, nil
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
		g, err := scanGroup(rows)
		if err != nil {
			return nil, err
		}
		groups = append(groups, g)
	}
	return groups, rows.Err()
}

func (s *Store) loadGroupByID(ctx context.Context, id string) (domain.Group, error) {
	g, err := scanGroup(s.pool.QueryRow(ctx, `SELECT id, name, note, enabled, created_at, updated_at FROM groups WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Group{}, apperr.New(apperr.NotFound, "group not found")
	}
	return g, err
}

func (s *Store) GetGroup(ctx context.Context, id string) (domain.Group, error) {
	return cache.ReadThrough(ctx, s.cache, cache.GroupIDKey(id), func() (domain.Group, error) {
		return s.loadGroupByID(ctx, id)
	})
}

func (s *Store) GetGroupByName(ctx context.Context, name string) (domain.Group, error) {
	return cache.ReadThrough(ctx, s.cache, cache.GroupNameKey(name), func() (domain.Group, error) {
		g, err := scanGroup(s.pool.QueryRow(ctx, `SELECT id, name, note, enabled, created_at, updated_at FROM groups WHERE name = $1`, name))
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Group{}, apperr.New(apperr.NotFound, "model group not found")
		}
		return g, err
	})
}

func (s *Store) UpdateGroup(ctx context.Context, id, name, note string, enabled bool) (domain.Group, error) {
	if err := validateGroupName(name); err != nil {
		return domain.Group{}, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.Group{}, err
	}
	defer tx.Rollback(ctx)
	current, err := scanGroup(tx.QueryRow(ctx, `SELECT id, name, note, enabled, created_at, updated_at FROM groups WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Group{}, apperr.New(apperr.NotFound, "group not found")
	}
	if err != nil {
		return domain.Group{}, err
	}
	now := pgTime(time.Now())
	_, err = tx.Exec(ctx, `UPDATE groups SET name = $1, note = $2, enabled = $3, updated_at = $4 WHERE id = $5`,
		name, note, enabled, now, id)
	if isUnique(err) {
		return domain.Group{}, apperr.Field(apperr.Conflict, "name", "a group with this name already exists")
	}
	if err != nil {
		return domain.Group{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Group{}, err
	}
	s.invalidate(ctx, cache.GroupIDKey(id), cache.GroupNameKey(current.Name), cache.GroupNameKey(name), cache.RouteKey(id))
	current.Name, current.Note, current.Enabled, current.UpdatedAt = name, note, enabled, now
	return current, nil
}

func (s *Store) DeleteGroup(ctx context.Context, id string) error {
	var name string
	err := s.pool.QueryRow(ctx, `DELETE FROM groups WHERE id = $1 RETURNING name`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.New(apperr.NotFound, "group not found")
	}
	if err != nil {
		return err
	}
	s.invalidate(ctx, cache.GroupIDKey(id), cache.GroupNameKey(name), cache.RouteKey(id))
	return nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanGroup(row scanner) (domain.Group, error) {
	var g domain.Group
	if err := row.Scan(&g.ID, &g.Name, &g.Note, &g.Enabled, &g.CreatedAt, &g.UpdatedAt); err != nil {
		return domain.Group{}, err
	}
	g.CreatedAt = g.CreatedAt.UTC()
	g.UpdatedAt = g.UpdatedAt.UTC()
	return g, nil
}

const memberColumns = `id, group_id, name, protocol, base_url, api_key,
	native_model, headers_json, defaults, overrides, strip, enabled, position, created_at, updated_at`

func (s *Store) ListMembers(ctx context.Context, groupID string) ([]domain.Member, error) {
	if _, err := s.GetGroup(ctx, groupID); err != nil {
		return nil, err
	}
	return s.listMembers(ctx, groupID)
}

func (s *Store) listMembers(ctx context.Context, groupID string) ([]domain.Member, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+memberColumns+`
		FROM members WHERE group_id = $1 ORDER BY position, translate(name, 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', 'abcdefghijklmnopqrstuvwxyz'), id`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMembers(rows)
}

func scanMembers(rows pgx.Rows) ([]domain.Member, error) {
	members := make([]domain.Member, 0)
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		members = append(members, m)
	}
	return members, rows.Err()
}

func scanMember(row scanner) (domain.Member, error) {
	var m domain.Member
	var protocol string
	var headers, defaults, overrides, strip []byte
	if err := row.Scan(&m.ID, &m.GroupID, &m.Name, &protocol, &m.BaseURL, &m.APIKey,
		&m.NativeModel, &headers, &defaults, &overrides, &strip, &m.Enabled, &m.Position, &m.CreatedAt, &m.UpdatedAt); err != nil {
		return domain.Member{}, err
	}
	m.Protocol = domain.Protocol(protocol)
	m.Headers = make(map[string]string)
	if err := json.Unmarshal(headers, &m.Headers); err != nil {
		return domain.Member{}, errors.New("decode member headers")
	}
	if err := decodeMemberParams(&m, defaults, overrides, strip); err != nil {
		return domain.Member{}, err
	}
	m.CreatedAt = m.CreatedAt.UTC()
	m.UpdatedAt = m.UpdatedAt.UTC()
	return m, nil
}

func decodeMemberParams(m *domain.Member, defaults, overrides, strip []byte) error {
	if err := decodeJSONObject(defaults, &m.Defaults); err != nil {
		return errors.New("decode member defaults")
	}
	if err := decodeJSONObject(overrides, &m.Overrides); err != nil {
		return errors.New("decode member overrides")
	}
	m.Strip = make([]string, 0)
	if err := json.Unmarshal(strip, &m.Strip); err != nil {
		return errors.New("decode member strip")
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

func (s *Store) GetMember(ctx context.Context, id string) (domain.Member, error) {
	m, err := scanMember(s.pool.QueryRow(ctx, `SELECT `+memberColumns+` FROM members WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Member{}, apperr.New(apperr.NotFound, "member not found")
	}
	return m, err
}

func (s *Store) ListMembersWithGroups(ctx context.Context) ([]domain.MemberLocation, error) {
	rows, err := s.pool.Query(ctx, `SELECT m.id, m.group_id, m.name, m.protocol, m.base_url, m.api_key,
		m.native_model, m.headers_json, m.defaults, m.overrides, m.strip, m.enabled, m.position, m.created_at, m.updated_at, g.name
		FROM members m JOIN groups g ON g.id = m.group_id
		ORDER BY lower(g.name), m.position, translate(m.name, 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', 'abcdefghijklmnopqrstuvwxyz'), m.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.MemberLocation, 0)
	for rows.Next() {
		var m domain.Member
		var protocol, groupName string
		var headers, defaults, overrides, strip []byte
		if err := rows.Scan(&m.ID, &m.GroupID, &m.Name, &protocol, &m.BaseURL, &m.APIKey,
			&m.NativeModel, &headers, &defaults, &overrides, &strip, &m.Enabled, &m.Position, &m.CreatedAt, &m.UpdatedAt, &groupName); err != nil {
			return nil, err
		}
		m.Protocol = domain.Protocol(protocol)
		m.Headers = make(map[string]string)
		if err := json.Unmarshal(headers, &m.Headers); err != nil {
			return nil, errors.New("decode member headers")
		}
		if err := decodeMemberParams(&m, defaults, overrides, strip); err != nil {
			return nil, err
		}
		m.CreatedAt, m.UpdatedAt = m.CreatedAt.UTC(), m.UpdatedAt.UTC()
		out = append(out, domain.MemberLocation{Member: m, GroupName: groupName})
	}
	return out, rows.Err()
}

// routeMember is deliberately private to the trusted PG/Redis boundary. Unlike
// domain.MemberRead it retains every credential needed to contact an upstream.
type routeMember struct {
	ID          string            `json:"id"`
	GroupID     string            `json:"group_id"`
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
	Position    int               `json:"position"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

func toRouteMember(m domain.Member) routeMember {
	return routeMember{ID: m.ID, GroupID: m.GroupID, Name: m.Name, Protocol: m.Protocol,
		BaseURL: m.BaseURL, APIKey: m.APIKey, NativeModel: m.NativeModel, Headers: nonNilHeaders(m.Headers),
		Defaults: nonNilObject(m.Defaults), Overrides: nonNilObject(m.Overrides), Strip: nonNilStrip(m.Strip),
		Enabled: m.Enabled, Position: m.Position, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt}
}

func (m routeMember) member() domain.Member {
	return domain.Member{ID: m.ID, GroupID: m.GroupID, Name: m.Name, Protocol: m.Protocol,
		BaseURL: m.BaseURL, APIKey: m.APIKey, NativeModel: m.NativeModel, Headers: nonNilHeaders(m.Headers),
		Defaults: nonNilObject(m.Defaults), Overrides: nonNilObject(m.Overrides), Strip: nonNilStrip(m.Strip),
		Enabled: m.Enabled, Position: m.Position, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt}
}

// Route returns the full private routing snapshot, including upstream secrets.
func (s *Store) Route(ctx context.Context, groupID string) ([]domain.Member, error) {
	cached, err := cache.ReadThrough(ctx, s.cache, cache.RouteKey(groupID), func() ([]routeMember, error) {
		if _, err := s.loadGroupByID(ctx, groupID); err != nil {
			return nil, err
		}
		members, err := s.listMembers(ctx, groupID)
		if err != nil {
			return nil, err
		}
		out := make([]routeMember, 0, len(members))
		for _, member := range members {
			out = append(out, toRouteMember(member))
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	members := make([]domain.Member, 0, len(cached))
	for _, member := range cached {
		members = append(members, member.member())
	}
	return members, nil
}

// ReplaceMembers atomically applies additions, updates, deletions and ordering.
func (s *Store) ReplaceMembers(ctx context.Context, groupID string, inputs []domain.MemberInput) ([]domain.Member, error) {
	if inputs == nil {
		return nil, apperr.Field(apperr.InvalidRequest, "members", "members must be an array")
	}
	for i, input := range inputs {
		if err := validateMember(input); err != nil {
			var e *apperr.Error
			if errors.As(err, &e) {
				prefixed := *e
				prefixed.Field = fmt.Sprintf("members[%d].%s", i, e.Field)
				return nil, &prefixed
			}
			return nil, err
		}
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var groupName string
	if err := tx.QueryRow(ctx, `SELECT name FROM groups WHERE id = $1 FOR UPDATE`, groupID).Scan(&groupName); errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.New(apperr.NotFound, "group not found")
	} else if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT `+memberColumns+` FROM members WHERE group_id = $1`, groupID)
	if err != nil {
		return nil, err
	}
	existing := make(map[string]domain.Member)
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		existing[m.ID] = m
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	seenIDs := make(map[string]bool, len(inputs))
	seenNames := make(map[string]bool, len(inputs))
	retained := make(map[string]bool)
	for i, input := range inputs {
		if seenNames[input.Name] {
			return nil, apperr.Field(apperr.Conflict, fmt.Sprintf("members[%d].name", i), "member names must be unique within a group")
		}
		seenNames[input.Name] = true
		if input.ID != "" {
			if seenIDs[input.ID] {
				return nil, apperr.Field(apperr.InvalidRequest, fmt.Sprintf("members[%d].id", i), "member id is duplicated")
			}
			seenIDs[input.ID] = true
			if _, ok := existing[input.ID]; !ok {
				return nil, apperr.Field(apperr.InvalidRequest, fmt.Sprintf("members[%d].id", i), "member id does not belong to this group")
			}
			retained[input.ID] = true
		}
	}
	for id := range existing {
		if !retained[id] {
			if _, err := tx.Exec(ctx, `DELETE FROM members WHERE id = $1 AND group_id = $2`, id, groupID); err != nil {
				return nil, err
			}
		}
	}
	// Temporary names make atomic name swaps possible without UNIQUE collisions.
	for id := range retained {
		if _, err := tx.Exec(ctx, `UPDATE members SET name = $1 WHERE id = $2`, "__relay_updating_"+id, id); err != nil {
			return nil, err
		}
	}
	now := pgTime(time.Now())
	for position, input := range inputs {
		headers, _ := json.Marshal(nonNilHeaders(input.Headers))
		defaults, _ := json.Marshal(nonNilObject(input.Defaults))
		overrides, _ := json.Marshal(nonNilObject(input.Overrides))
		strip, _ := json.Marshal(nonNilStrip(input.Strip))
		baseURL := strings.TrimRight(strings.TrimSpace(input.BaseURL), "/")
		if input.ID == "" {
			id, err := domain.NewID()
			if err != nil {
				return nil, err
			}
			key := ""
			if input.APIKey != nil {
				key = *input.APIKey
			}
			_, err = tx.Exec(ctx, `INSERT INTO members
				(id, group_id, name, protocol, base_url, api_key, native_model, headers_json, defaults, overrides, strip, enabled, position, created_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9::jsonb, $10::jsonb, $11::jsonb, $12, $13, $14, $15)`,
				id, groupID, input.Name, input.Protocol, baseURL, key, input.NativeModel, string(headers), string(defaults), string(overrides), string(strip), input.Enabled, position, now, now)
			if isUnique(err) {
				return nil, apperr.Field(apperr.Conflict, fmt.Sprintf("members[%d].name", position), "member names must be unique within a group")
			}
			if err != nil {
				return nil, err
			}
			continue
		}
		previous := existing[input.ID]
		key := previous.APIKey
		if input.APIKey != nil {
			key = *input.APIKey
		}
		_, err := tx.Exec(ctx, `UPDATE members SET name = $1, protocol = $2, base_url = $3, api_key = $4,
			native_model = $5, headers_json = $6::jsonb, defaults = $7::jsonb, overrides = $8::jsonb, strip = $9::jsonb,
			enabled = $10, position = $11, updated_at = $12 WHERE id = $13 AND group_id = $14`,
			input.Name, input.Protocol, baseURL, key, input.NativeModel, string(headers), string(defaults), string(overrides), string(strip), input.Enabled, position, now, input.ID, groupID)
		if isUnique(err) {
			return nil, apperr.Field(apperr.Conflict, fmt.Sprintf("members[%d].name", position), "member names must be unique within a group")
		}
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	s.invalidate(ctx, cache.GroupIDKey(groupID), cache.GroupNameKey(groupName), cache.RouteKey(groupID))
	return s.listMembers(ctx, groupID)
}

func validateMember(input domain.MemberInput) error {
	if strings.TrimSpace(input.Name) == "" {
		return apperr.Field(apperr.InvalidRequest, "name", "name is required")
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
