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

// Snapshot is a fully validated, immutable view of one offline SQLite backup.
type Snapshot struct {
	Groups  []domain.Group
	Members []domain.Member
	Runtime []domain.Runtime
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
	snapshot := &Snapshot{Groups: make([]domain.Group, 0), Members: make([]domain.Member, 0), Runtime: make([]domain.Runtime, 0)}
	if err := readGroups(ctx, db, snapshot); err != nil {
		return nil, err
	}
	if err := readMembers(ctx, db, snapshot); err != nil {
		return nil, err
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

func readGroups(ctx context.Context, db *sql.DB, snapshot *Snapshot) error {
	rows, err := db.QueryContext(ctx, `SELECT id, name, note, enabled, created_at, updated_at FROM groups ORDER BY id`)
	if err != nil {
		return errors.New("read SQLite groups")
	}
	defer rows.Close()
	ids, names := make(map[string]struct{}), make(map[string]struct{})
	for rows.Next() {
		var group domain.Group
		var created, updated string
		if err := rows.Scan(&group.ID, &group.Name, &group.Note, &group.Enabled, &created, &updated); err != nil {
			return errors.New("scan SQLite group")
		}
		if _, exists := ids[group.ID]; exists {
			return errors.New("duplicate SQLite group id")
		}
		if _, exists := names[group.Name]; exists {
			return errors.New("duplicate SQLite group name")
		}
		ids[group.ID], names[group.Name] = struct{}{}, struct{}{}
		if group.CreatedAt, err = sqliteTime(created); err != nil {
			return fmt.Errorf("invalid SQLite group timestamp: %w", err)
		}
		if group.UpdatedAt, err = sqliteTime(updated); err != nil {
			return fmt.Errorf("invalid SQLite group timestamp: %w", err)
		}
		snapshot.Groups = append(snapshot.Groups, group)
	}
	return rows.Err()
}

func readMembers(ctx context.Context, db *sql.DB, snapshot *Snapshot) error {
	columns, err := sqliteMemberColumns(ctx, db)
	if err != nil {
		return err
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
		return errors.New("read SQLite members")
	}
	defer rows.Close()
	ids := make(map[string]struct{})
	for rows.Next() {
		var member domain.Member
		var protocol, headers, created, updated string
		var defaults, overrides, strip sql.NullString
		member.Defaults, member.Overrides, member.Strip = make(map[string]any), make(map[string]any), make([]string, 0)
		destinations := []any{&member.ID, &member.GroupID, &member.Name, &protocol, &member.BaseURL, &member.APIKey,
			&member.NativeModel, &headers, &member.Enabled, &member.Position, &created, &updated}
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
			return errors.New("scan SQLite member")
		}
		if _, exists := ids[member.ID]; exists {
			return errors.New("duplicate SQLite member id")
		}
		ids[member.ID] = struct{}{}
		member.Protocol = domain.Protocol(protocol)
		if !member.Protocol.Valid() {
			return errors.New("invalid SQLite member protocol")
		}
		member.Headers, err = sqliteHeaders(headers)
		if err != nil {
			return err
		}
		if columns["defaults"] {
			if !defaults.Valid || decodeJSONUseNumber([]byte(defaults.String), &member.Defaults) != nil {
				return errors.New("invalid SQLite member defaults JSON")
			}
		}
		if columns["overrides"] {
			if !overrides.Valid || decodeJSONUseNumber([]byte(overrides.String), &member.Overrides) != nil {
				return errors.New("invalid SQLite member overrides JSON")
			}
		}
		if columns["strip"] {
			if !strip.Valid || decodeJSONUseNumber([]byte(strip.String), &member.Strip) != nil {
				return errors.New("invalid SQLite member strip JSON")
			}
		}
		member.Defaults = nonNilObject(member.Defaults)
		member.Overrides = nonNilObject(member.Overrides)
		member.Strip = nonNilStrip(member.Strip)
		if member.CreatedAt, err = sqliteTime(created); err != nil {
			return fmt.Errorf("invalid SQLite member timestamp: %w", err)
		}
		if member.UpdatedAt, err = sqliteTime(updated); err != nil {
			return fmt.Errorf("invalid SQLite member timestamp: %w", err)
		}
		snapshot.Members = append(snapshot.Members, member)
	}
	return rows.Err()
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
		if err := rows.Scan(&state.MemberID, &cooling, &state.ConsecutiveFailures, &state.Usage.InputTokens,
			&state.Usage.OutputTokens, &state.Usage.CacheReadTokens, &state.Usage.RequestCount, &updated); err != nil {
			return errors.New("scan SQLite member runtime")
		}
		if _, exists := ids[state.MemberID]; exists {
			return errors.New("duplicate SQLite member runtime id")
		}
		ids[state.MemberID] = struct{}{}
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
