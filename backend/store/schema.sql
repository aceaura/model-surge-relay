CREATE TABLE IF NOT EXISTS groups (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    note       TEXT NOT NULL DEFAULT '',
    enabled    BOOLEAN NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS upstreams (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    protocol     TEXT NOT NULL,
    base_url     TEXT NOT NULL,
    api_key      TEXT NOT NULL DEFAULT '',
    native_model TEXT NOT NULL,
    headers_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    defaults     JSONB NOT NULL DEFAULT '{}'::jsonb,
    overrides    JSONB NOT NULL DEFAULT '{}'::jsonb,
    strip        JSONB NOT NULL DEFAULT '[]'::jsonb,
    enabled      BOOLEAN NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS downstreams (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    note       TEXT NOT NULL DEFAULT '',
    enabled    BOOLEAN NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS group_upstreams (
    group_id    TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    upstream_id TEXT NOT NULL REFERENCES upstreams(id) ON DELETE CASCADE,
    enabled     BOOLEAN NOT NULL,
    position    INTEGER NOT NULL,
    PRIMARY KEY (group_id, upstream_id)
);

CREATE TABLE IF NOT EXISTS downstream_groups (
    downstream_id TEXT NOT NULL REFERENCES downstreams(id) ON DELETE CASCADE,
    group_id      TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    enabled       BOOLEAN NOT NULL,
    position      INTEGER NOT NULL,
    PRIMARY KEY (downstream_id, group_id)
);

CREATE TABLE IF NOT EXISTS upstream_runtime (
    upstream_id          TEXT PRIMARY KEY REFERENCES upstreams(id) ON DELETE CASCADE,
    cooling_until        TIMESTAMPTZ,
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    input_tokens         BIGINT NOT NULL DEFAULT 0,
    output_tokens        BIGINT NOT NULL DEFAULT 0,
    cache_read_tokens    BIGINT NOT NULL DEFAULT 0,
    request_count        BIGINT NOT NULL DEFAULT 0,
    updated_at           TIMESTAMPTZ NOT NULL
);

-- One-way, transactional upgrade from the original Group 1:N Member schema.
-- Parameter columns were added during the old schema's lifetime, so normalize
-- them before copying even when upgrading directly from the earliest release.
ALTER TABLE IF EXISTS members ADD COLUMN IF NOT EXISTS defaults JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE IF EXISTS members ADD COLUMN IF NOT EXISTS overrides JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE IF EXISTS members ADD COLUMN IF NOT EXISTS strip JSONB NOT NULL DEFAULT '[]'::jsonb;

-- Each old public Group becomes both an internal Group and a Downstream with
-- the same name. Member IDs and runtime IDs are preserved as Upstream IDs.
DO $$
BEGIN
    IF to_regclass('members') IS NOT NULL THEN
        INSERT INTO upstreams
            (id, name, protocol, base_url, api_key, native_model, headers_json,
             defaults, overrides, strip, enabled, created_at, updated_at)
        SELECT id, name, protocol, base_url, api_key, native_model, headers_json,
               defaults, overrides, strip, enabled, created_at, updated_at
        FROM members;

        INSERT INTO group_upstreams (group_id, upstream_id, enabled, position)
        SELECT group_id, id, TRUE, position FROM members;

        INSERT INTO downstreams (id, name, note, enabled, created_at, updated_at)
        SELECT id, name, note, enabled, created_at, updated_at FROM groups;

        INSERT INTO downstream_groups (downstream_id, group_id, enabled, position)
        SELECT id, id, TRUE, 0 FROM groups;

        IF to_regclass('member_runtime') IS NOT NULL THEN
            INSERT INTO upstream_runtime
                (upstream_id, cooling_until, consecutive_failures, input_tokens,
                 output_tokens, cache_read_tokens, request_count, updated_at)
            SELECT member_id, cooling_until, consecutive_failures, input_tokens,
                   output_tokens, cache_read_tokens, request_count, updated_at
            FROM member_runtime;
            DROP TABLE member_runtime;
        END IF;
        DROP TABLE members;
    END IF;
END
$$;

CREATE INDEX IF NOT EXISTS group_upstreams_order_idx
    ON group_upstreams(group_id, position, upstream_id);
CREATE INDEX IF NOT EXISTS group_upstreams_upstream_idx
    ON group_upstreams(upstream_id, group_id);
CREATE INDEX IF NOT EXISTS downstream_groups_order_idx
    ON downstream_groups(downstream_id, position, group_id);
CREATE INDEX IF NOT EXISTS downstream_groups_group_idx
    ON downstream_groups(group_id, downstream_id);
