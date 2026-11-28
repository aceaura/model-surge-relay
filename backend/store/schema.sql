CREATE TABLE IF NOT EXISTS groups (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    note       TEXT NOT NULL DEFAULT '',
    enabled    INTEGER NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS members (
    id           TEXT PRIMARY KEY,
    group_id     TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    protocol     TEXT NOT NULL,
    base_url     TEXT NOT NULL,
    api_key      TEXT NOT NULL DEFAULT '',
    native_model TEXT NOT NULL,
    headers_json TEXT NOT NULL DEFAULT '{}',
    enabled      INTEGER NOT NULL,
    position     INTEGER NOT NULL,
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL,
    UNIQUE(group_id, name)
);

CREATE INDEX IF NOT EXISTS members_group_position_idx ON members(group_id, position);

CREATE TABLE IF NOT EXISTS member_runtime (
    member_id            TEXT PRIMARY KEY REFERENCES members(id) ON DELETE CASCADE,
    cooling_until        TEXT,
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    input_tokens         INTEGER NOT NULL DEFAULT 0,
    output_tokens        INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens    INTEGER NOT NULL DEFAULT 0,
    request_count        INTEGER NOT NULL DEFAULT 0,
    updated_at           TEXT NOT NULL
);
