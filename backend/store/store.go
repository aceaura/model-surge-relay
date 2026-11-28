// Package store persists gateway configuration in embedded, pure-Go SQLite.
package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaFS embed.FS

var publicModelName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

type Store struct {
	db *sql.DB
}

// Open initializes a fresh schema idempotently. A single connection makes
// connection-local PRAGMAs reliable and also keeps :memory: tests consistent.
func Open(ctx context.Context, path, journal string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("database path is required")
	}
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, errors.New("create database directory")
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, errors.New("open sqlite database")
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if journal == "" {
		journal = "WAL"
	}
	journal = strings.ToUpper(journal)
	if journal != "WAL" && journal != "DELETE" {
		db.Close()
		return nil, errors.New("sqlite journal must be WAL or DELETE")
	}
	pragmas := []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
		"PRAGMA journal_mode = " + journal,
	}
	for _, statement := range pragmas {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			db.Close()
			return nil, errors.New("configure sqlite database")
		}
	}
	ddl, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		db.Close()
		return nil, errors.New("read sqlite schema")
	}
	if _, err := db.ExecContext(ctx, string(ddl)); err != nil {
		db.Close()
		return nil, errors.New("initialize sqlite schema")
	}
	s := &Store{db: db}
	if err := s.Ping(ctx); err != nil {
		db.Close()
		return nil, errors.New("ping sqlite database")
	}
	return s, nil
}

func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *Store) Close() error { return s.db.Close() }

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
	now := time.Now().UTC()
	_, err = s.db.ExecContext(ctx, `INSERT INTO groups
		(id, name, note, enabled, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, name, note, enabled, formatTime(now), formatTime(now))
	if isUnique(err) {
		return domain.Group{}, apperr.Field(apperr.Conflict, "name", "a group with this name already exists")
	}
	if err != nil {
		return domain.Group{}, err
	}
	return domain.Group{ID: id, Name: name, Note: note, Enabled: enabled, CreatedAt: now, UpdatedAt: now}, nil
}

func (s *Store) ListGroups(ctx context.Context) ([]domain.Group, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, note, enabled, created_at, updated_at
		FROM groups ORDER BY name COLLATE NOCASE, id`)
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

func (s *Store) GetGroup(ctx context.Context, id string) (domain.Group, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, name, note, enabled, created_at, updated_at FROM groups WHERE id = ?`, id)
	g, err := scanGroup(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Group{}, apperr.New(apperr.NotFound, "group not found")
	}
	return g, err
}

func (s *Store) GetGroupByName(ctx context.Context, name string) (domain.Group, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, name, note, enabled, created_at, updated_at FROM groups WHERE name = ?`, name)
	g, err := scanGroup(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Group{}, apperr.New(apperr.NotFound, "model group not found")
	}
	return g, err
}

func (s *Store) UpdateGroup(ctx context.Context, id, name, note string, enabled bool) (domain.Group, error) {
	if err := validateGroupName(name); err != nil {
		return domain.Group{}, err
	}
	current, err := s.GetGroup(ctx, id)
	if err != nil {
		return domain.Group{}, err
	}
	now := time.Now().UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE groups SET name = ?, note = ?, enabled = ?, updated_at = ? WHERE id = ?`,
		name, note, enabled, formatTime(now), id)
	if isUnique(err) {
		return domain.Group{}, apperr.Field(apperr.Conflict, "name", "a group with this name already exists")
	}
	if err != nil {
		return domain.Group{}, err
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return domain.Group{}, apperr.New(apperr.NotFound, "group not found")
	}
	current.Name, current.Note, current.Enabled, current.UpdatedAt = name, note, enabled, now
	return current, nil
}

func (s *Store) DeleteGroup(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM groups WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return apperr.New(apperr.NotFound, "group not found")
	}
	return nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanGroup(row scanner) (domain.Group, error) {
	var g domain.Group
	var created, updated string
	var enabled int
	if err := row.Scan(&g.ID, &g.Name, &g.Note, &enabled, &created, &updated); err != nil {
		return domain.Group{}, err
	}
	g.Enabled = enabled != 0
	var err error
	if g.CreatedAt, err = parseTime(created); err != nil {
		return domain.Group{}, err
	}
	if g.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.Group{}, err
	}
	return g, nil
}

func (s *Store) ListMembers(ctx context.Context, groupID string) ([]domain.Member, error) {
	if _, err := s.GetGroup(ctx, groupID); err != nil {
		return nil, err
	}
	return s.listMembers(ctx, groupID)
}

func (s *Store) listMembers(ctx context.Context, groupID string) ([]domain.Member, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, group_id, name, protocol, base_url, api_key,
		native_model, headers_json, enabled, position, created_at, updated_at
		FROM members WHERE group_id = ? ORDER BY position, name COLLATE NOCASE, id`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMembers(rows)
}

func scanMembers(rows *sql.Rows) ([]domain.Member, error) {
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
	var protocol, headers, created, updated string
	var enabled int
	if err := row.Scan(&m.ID, &m.GroupID, &m.Name, &protocol, &m.BaseURL, &m.APIKey,
		&m.NativeModel, &headers, &enabled, &m.Position, &created, &updated); err != nil {
		return domain.Member{}, err
	}
	m.Protocol = domain.Protocol(protocol)
	m.Enabled = enabled != 0
	m.Headers = make(map[string]string)
	if err := json.Unmarshal([]byte(headers), &m.Headers); err != nil {
		return domain.Member{}, errors.New("decode member headers")
	}
	var err error
	if m.CreatedAt, err = parseTime(created); err != nil {
		return domain.Member{}, err
	}
	if m.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.Member{}, err
	}
	return m, nil
}

func (s *Store) GetMember(ctx context.Context, id string) (domain.Member, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, group_id, name, protocol, base_url, api_key,
		native_model, headers_json, enabled, position, created_at, updated_at FROM members WHERE id = ?`, id)
	m, err := scanMember(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Member{}, apperr.New(apperr.NotFound, "member not found")
	}
	return m, err
}

func (s *Store) ListMembersWithGroups(ctx context.Context) ([]domain.MemberLocation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.id, m.group_id, m.name, m.protocol, m.base_url, m.api_key,
		m.native_model, m.headers_json, m.enabled, m.position, m.created_at, m.updated_at, g.name
		FROM members m JOIN groups g ON g.id = m.group_id
		ORDER BY g.name COLLATE NOCASE, m.position, m.name COLLATE NOCASE, m.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.MemberLocation, 0)
	for rows.Next() {
		var groupName string
		m, err := scanMemberWithGroup(rows, &groupName)
		if err != nil {
			return nil, err
		}
		out = append(out, domain.MemberLocation{Member: m, GroupName: groupName})
	}
	return out, rows.Err()
}

func scanMemberWithGroup(row scanner, groupName *string) (domain.Member, error) {
	var m domain.Member
	var protocol, headers, created, updated string
	var enabled int
	if err := row.Scan(&m.ID, &m.GroupID, &m.Name, &protocol, &m.BaseURL, &m.APIKey,
		&m.NativeModel, &headers, &enabled, &m.Position, &created, &updated, groupName); err != nil {
		return domain.Member{}, err
	}
	m.Protocol = domain.Protocol(protocol)
	m.Enabled = enabled != 0
	m.Headers = make(map[string]string)
	if err := json.Unmarshal([]byte(headers), &m.Headers); err != nil {
		return domain.Member{}, errors.New("decode member headers")
	}
	var err error
	if m.CreatedAt, err = parseTime(created); err != nil {
		return domain.Member{}, err
	}
	if m.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.Member{}, err
	}
	return m, nil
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

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM groups WHERE id = ?`, groupID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.New(apperr.NotFound, "group not found")
	} else if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, group_id, name, protocol, base_url, api_key,
		native_model, headers_json, enabled, position, created_at, updated_at FROM members WHERE group_id = ?`, groupID)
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
			if _, err := tx.ExecContext(ctx, `DELETE FROM members WHERE id = ? AND group_id = ?`, id, groupID); err != nil {
				return nil, err
			}
		}
	}
	// Temporary names make atomic name swaps possible without UNIQUE collisions.
	for id := range retained {
		if _, err := tx.ExecContext(ctx, `UPDATE members SET name = ? WHERE id = ?`, "__relay_updating_"+id, id); err != nil {
			return nil, err
		}
	}
	now := time.Now().UTC()
	for position, input := range inputs {
		headers, _ := json.Marshal(nonNilHeaders(input.Headers))
		if input.ID == "" {
			id, err := domain.NewID()
			if err != nil {
				return nil, err
			}
			key := ""
			if input.APIKey != nil {
				key = *input.APIKey
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO members
				(id, group_id, name, protocol, base_url, api_key, native_model, headers_json, enabled, position, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, groupID, input.Name, input.Protocol, strings.TrimRight(strings.TrimSpace(input.BaseURL), "/"), key,
				input.NativeModel, string(headers), input.Enabled, position, formatTime(now), formatTime(now))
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
		_, err := tx.ExecContext(ctx, `UPDATE members SET name = ?, protocol = ?, base_url = ?, api_key = ?,
			native_model = ?, headers_json = ?, enabled = ?, position = ?, updated_at = ? WHERE id = ? AND group_id = ?`,
			input.Name, input.Protocol, strings.TrimRight(strings.TrimSpace(input.BaseURL), "/"), key, input.NativeModel,
			string(headers), input.Enabled, position, formatTime(now), input.ID, groupID)
		if isUnique(err) {
			return nil, apperr.Field(apperr.Conflict, fmt.Sprintf("members[%d].name", position), "member names must be unique within a group")
		}
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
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
	return nil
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

func isUnique(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "unique constraint")
}

func formatTime(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) }

func parseTime(value string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, errors.New("decode stored timestamp")
	}
	return parsed.UTC(), nil
}
