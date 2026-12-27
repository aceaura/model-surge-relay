package sqlitemigrate

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/aceaura/model-surge-relay/backend/domain"
)

// Snapshot is the new PostgreSQL representation of one validated offline
// SQLite backup. Every legacy public group becomes a same-ID Policy and
// Downstream, with the Downstream directly referencing that Policy.
type Snapshot struct {
	Policies        []domain.Policy
	Upstreams       []domain.Upstream
	PolicyUpstreams []PolicyUpstreamBinding
	Downstreams     []domain.Downstream
	Runtime         []domain.Runtime
}

// PolicyUpstreamBinding includes the parent ID omitted by the domain edge.
type PolicyUpstreamBinding struct {
	PolicyID   string
	UpstreamID string
	Enabled    bool
	Weight     int
	Position   int
}

// legacyMember retains only the source-only ownership fields needed to build
// independent Upstreams and their Policy bindings.
type legacyMember struct {
	ID       string
	GroupID  string
	Position int
	Upstream domain.Upstream
}

func newSnapshot() *Snapshot {
	return &Snapshot{
		Policies:        make([]domain.Policy, 0),
		Upstreams:       make([]domain.Upstream, 0),
		PolicyUpstreams: make([]PolicyUpstreamBinding, 0),
		Downstreams:     make([]domain.Downstream, 0),
		Runtime:         make([]domain.Runtime, 0),
	}
}

// Backup creates a consistent SQLite snapshot without opening the source for
// writes. The destination must be new; existing backups are never overwritten.
func Backup(ctx context.Context, source, destination string) error {
	if strings.TrimSpace(destination) == "" {
		return errors.New("SQLite backup destination is required")
	}
	if _, err := os.Stat(destination); err == nil {
		return errors.New("SQLite backup destination already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("inspect SQLite backup destination")
	}
	db, err := openSQLite(source)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, destination); err != nil {
		return errors.New("create consistent SQLite backup")
	}
	return nil
}

// ReadSnapshot performs read-only integrity, foreign-key, JSON and timestamp
// validation before PostgreSQL is opened or modified.
func ReadSnapshot(ctx context.Context, path string) (*Snapshot, error) {
	db, err := openSQLite(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if err := checkIntegrity(ctx, db); err != nil {
		return nil, err
	}
	snapshot := newSnapshot()
	if err := readPolicies(ctx, db, snapshot); err != nil {
		return nil, err
	}
	members, err := readMembers(ctx, db)
	if err != nil {
		return nil, err
	}
	for _, policy := range snapshot.Policies {
		snapshot.Downstreams = append(snapshot.Downstreams, domain.Downstream{
			ID: policy.ID, Name: policy.Name, Note: policy.Note, Enabled: policy.Enabled, PolicyID: policy.ID,
			CreatedAt: policy.CreatedAt, UpdatedAt: policy.UpdatedAt,
		})
	}
	for _, member := range members {
		snapshot.Upstreams = append(snapshot.Upstreams, member.Upstream)
		snapshot.PolicyUpstreams = append(snapshot.PolicyUpstreams, PolicyUpstreamBinding{
			PolicyID: member.GroupID, UpstreamID: member.ID, Enabled: true, Weight: 1, Position: member.Position,
		})
	}
	if err := readRuntime(ctx, db, snapshot); err != nil {
		return nil, err
	}
	return snapshot, nil
}

func openSQLite(path string) (*sql.DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("SQLite backup path is required")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, errors.New("resolve SQLite backup path")
	}
	u := &url.URL{Scheme: "file", Opaque: filepath.ToSlash(absolute)}
	query := u.Query()
	query.Set("mode", "ro")
	u.RawQuery = query.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, errors.New("open SQLite backup")
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, errors.New("open SQLite backup read-only")
	}
	return db, nil
}

func checkIntegrity(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return errors.New("check SQLite integrity")
	}
	ok := false
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			rows.Close()
			return errors.New("read SQLite integrity result")
		}
		if result != "ok" {
			rows.Close()
			return errors.New("SQLite integrity check failed")
		}
		ok = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if !ok {
		return errors.New("SQLite integrity check returned no result")
	}
	rows, err = db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return errors.New("check SQLite foreign keys")
	}
	defer rows.Close()
	if rows.Next() {
		return errors.New("SQLite foreign key check failed")
	}
	return rows.Err()
}

func readPolicies(ctx context.Context, db *sql.DB, snapshot *Snapshot) error {
	columns, err := sqliteGroupColumns(ctx, db)
	if err != nil {
		return err
	}
	selected := []string{"id", "name", "note", "enabled", "created_at", "updated_at"}
	if columns["mode"] {
		selected = append(selected, "mode")
	}
	if columns["custom"] {
		selected = append(selected, "custom")
	}
	rows, err := db.QueryContext(ctx, `SELECT `+strings.Join(selected, ", ")+` FROM groups ORDER BY id`)
	if err != nil {
		return errors.New("read SQLite groups")
	}
	defer rows.Close()
	ids, names := make(map[string]struct{}), make(map[string]struct{})
	for rows.Next() {
		policy := domain.Policy{Mode: domain.OrderFailover}
		var created, updated string
		var mode, custom sql.NullString
		destinations := []any{&policy.ID, &policy.Name, &policy.Note, &policy.Enabled, &created, &updated}
		if columns["mode"] {
			destinations = append(destinations, &mode)
		}
		if columns["custom"] {
			destinations = append(destinations, &custom)
		}
		if err := rows.Scan(destinations...); err != nil {
			return errors.New("scan SQLite group")
		}
		if _, exists := ids[policy.ID]; exists {
			return errors.New("duplicate SQLite group id")
		}
		if _, exists := names[policy.Name]; exists {
			return errors.New("duplicate SQLite group name")
		}
		ids[policy.ID], names[policy.Name] = struct{}{}, struct{}{}
		if mode.Valid {
			policy.Mode = domain.SelectionOrder(mode.String)
		}
		var legacyOrder domain.SelectionOrder
		if custom.Valid && strings.TrimSpace(custom.String) != "" {
			var config domain.StrategyConfig
			if err := json.Unmarshal([]byte(custom.String), &config); err != nil {
				return errors.New("invalid SQLite group custom JSON")
			}
			var legacy struct {
				Order domain.SelectionOrder `json:"order"`
			}
			if err := json.Unmarshal([]byte(custom.String), &legacy); err != nil {
				return errors.New("invalid SQLite group custom order")
			}
			legacyOrder = legacy.Order
			config.RetryOn = append([]domain.RetryCondition{}, config.RetryOn...)
			policy.Config = &config
		}
		if policy.Mode == domain.SelectionOrder("custom") {
			policy.Mode = domain.OrderFailover
			if legacyOrder != "" {
				if !legacyOrder.Valid() {
					return errors.New("invalid SQLite group custom order")
				}
				policy.Mode = legacyOrder
			}
		}
		if !policy.Mode.Valid() {
			return errors.New("invalid SQLite group mode")
		}
		if policy.CreatedAt, err = sqliteTime(created); err != nil {
			return fmt.Errorf("invalid SQLite group timestamp: %w", err)
		}
		if policy.UpdatedAt, err = sqliteTime(updated); err != nil {
			return fmt.Errorf("invalid SQLite group timestamp: %w", err)
		}
		snapshot.Policies = append(snapshot.Policies, policy)
	}
	return rows.Err()
}

func readMembers(ctx context.Context, db *sql.DB) ([]legacyMember, error) {
	columns, err := sqliteMemberColumns(ctx, db)
	if err != nil {
		return nil, err
	}
	selected := []string{"id", "group_id", "name", "protocol", "base_url", "api_key",
		"native_model", "headers_json", "enabled", "position", "created_at", "updated_at"}
	for _, column := range []string{"defaults", "overrides", "strip"} {
		if columns[column] {
			selected = append(selected, column)
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT `+strings.Join(selected, ", ")+` FROM members ORDER BY id`)
	if err != nil {
		return nil, errors.New("read SQLite members")
	}
	defer rows.Close()
	members := make([]legacyMember, 0)
	ids := make(map[string]struct{})
	for rows.Next() {
		var member legacyMember
		upstream := &member.Upstream
		var protocol, headers, created, updated string
		var defaults, overrides, strip sql.NullString
		upstream.Defaults, upstream.Overrides, upstream.Strip = make(map[string]any), make(map[string]any), make([]string, 0)
		destinations := []any{&member.ID, &member.GroupID, &upstream.Name, &protocol, &upstream.BaseURL, &upstream.APIKey,
			&upstream.NativeModel, &headers, &upstream.Enabled, &member.Position, &created, &updated}
		if columns["defaults"] {
			destinations = append(destinations, &defaults)
		}
		if columns["overrides"] {
			destinations = append(destinations, &overrides)
		}
		if columns["strip"] {
			destinations = append(destinations, &strip)
		}
		if err := rows.Scan(destinations...); err != nil {
			return nil, errors.New("scan SQLite member")
		}
		if _, exists := ids[member.ID]; exists {
			return nil, errors.New("duplicate SQLite member id")
		}
		ids[member.ID] = struct{}{}
		upstream.ID = member.ID
		upstream.Protocol = domain.NormalizeProtocol(domain.Protocol(protocol))
		if !upstream.Protocol.Valid() {
			return nil, errors.New("invalid SQLite member protocol")
		}
		upstream.Headers, err = sqliteHeaders(headers)
		if err != nil {
			return nil, err
		}
		if columns["defaults"] {
			if !defaults.Valid || decodeJSONUseNumber([]byte(defaults.String), &upstream.Defaults) != nil {
				return nil, errors.New("invalid SQLite member defaults JSON")
			}
		}
		if columns["overrides"] {
			if !overrides.Valid || decodeJSONUseNumber([]byte(overrides.String), &upstream.Overrides) != nil {
				return nil, errors.New("invalid SQLite member overrides JSON")
			}
		}
		if columns["strip"] {
			if !strip.Valid || decodeJSONUseNumber([]byte(strip.String), &upstream.Strip) != nil {
				return nil, errors.New("invalid SQLite member strip JSON")
			}
		}
		upstream.Defaults = nonNilObject(upstream.Defaults)
		upstream.Overrides = nonNilObject(upstream.Overrides)
		upstream.Strip = nonNilStrip(upstream.Strip)
		if upstream.CreatedAt, err = sqliteTime(created); err != nil {
			return nil, fmt.Errorf("invalid SQLite member timestamp: %w", err)
		}
		if upstream.UpdatedAt, err = sqliteTime(updated); err != nil {
			return nil, fmt.Errorf("invalid SQLite member timestamp: %w", err)
		}
		members = append(members, member)
	}
	return members, rows.Err()
}

func sqliteGroupColumns(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(groups)`)
	if err != nil {
		return nil, errors.New("read SQLite group columns")
	}
	columns := make(map[string]bool)
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, kind string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primaryKey); err != nil {
			rows.Close()
			return nil, errors.New("scan SQLite group columns")
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return columns, nil
}

func sqliteMemberColumns(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(members)`)
	if err != nil {
		return nil, errors.New("read SQLite member columns")
	}
	columns := make(map[string]bool)
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, kind string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primaryKey); err != nil {
			rows.Close()
			return nil, errors.New("scan SQLite member columns")
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return columns, nil
}

func decodeJSONUseNumber(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("multiple JSON values")
	}
	return nil
}

func readRuntime(ctx context.Context, db *sql.DB, snapshot *Snapshot) error {
	rows, err := db.QueryContext(ctx, `SELECT member_id, cooling_until, consecutive_failures,
		input_tokens, output_tokens, cache_read_tokens, request_count, updated_at FROM member_runtime ORDER BY member_id`)
	if err != nil {
		return errors.New("read SQLite member runtime")
	}
	defer rows.Close()
	ids := make(map[string]struct{})
	for rows.Next() {
		var state domain.Runtime
		var cooling sql.NullString
		var updated string
		if err := rows.Scan(&state.UpstreamID, &cooling, &state.ConsecutiveFailures, &state.Usage.InputTokens,
			&state.Usage.OutputTokens, &state.Usage.CacheReadTokens, &state.Usage.RequestCount, &updated); err != nil {
			return errors.New("scan SQLite member runtime")
		}
		if _, exists := ids[state.UpstreamID]; exists {
			return errors.New("duplicate SQLite member runtime id")
		}
		ids[state.UpstreamID] = struct{}{}
		var err error
		if cooling.Valid {
			value, err := sqliteTime(cooling.String)
			if err != nil {
				return fmt.Errorf("invalid SQLite runtime cooling timestamp: %w", err)
			}
			state.CoolingUntil = &value
		}
		if state.UpdatedAt, err = sqliteTime(updated); err != nil {
			return fmt.Errorf("invalid SQLite runtime update timestamp: %w", err)
		}
		snapshot.Runtime = append(snapshot.Runtime, state)
	}
	return rows.Err()
}

func sqliteHeaders(raw string) (map[string]string, error) {
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return nil, errors.New("invalid SQLite member headers JSON")
	}
	if _, ok := value.(map[string]any); !ok {
		return nil, errors.New("SQLite member headers must be a JSON object")
	}
	headers := make(map[string]string)
	if err := json.Unmarshal([]byte(raw), &headers); err != nil {
		return nil, errors.New("SQLite member headers must contain string values")
	}
	return headers, nil
}

func sqliteTime(raw string) (time.Time, error) {
	value, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, errors.New("timestamp must be RFC3339")
	}
	value = value.UTC().Truncate(time.Microsecond)
	return value, nil
}
