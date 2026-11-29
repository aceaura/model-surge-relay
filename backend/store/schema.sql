-- This file runs in one transaction under store.migrate's advisory lock.
-- The old N:N preflight must remain the first statement: any invalid downstream
-- binding cardinality aborts before PostgreSQL applies even the first DDL change.
DO $$
DECLARE
    invalid_downstreams TEXT;
BEGIN
    IF to_regclass('downstream_groups') IS NOT NULL THEN
        SELECT string_agg(name || ' (' || binding_count || ' group bindings)', ', ' ORDER BY name)
        INTO invalid_downstreams
        FROM (
            SELECT d.name, COUNT(dg.group_id) AS binding_count
            FROM downstreams d
            LEFT JOIN downstream_groups dg ON dg.downstream_id = d.id
            GROUP BY d.id, d.name
            HAVING COUNT(dg.group_id) <> 1
        ) invalid;
        IF invalid_downstreams IS NOT NULL THEN
            RAISE EXCEPTION 'policy migration precheck failed; each downstream must have exactly one group: %', invalid_downstreams;
        END IF;
    END IF;
END
$$;

CREATE TABLE IF NOT EXISTS upstreams (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    protocol     TEXT NOT NULL,
    base_url     TEXT NOT NULL,
    api_key      TEXT NOT NULL DEFAULT '',
    native_model TEXT NOT NULL,
    logo         JSONB NOT NULL DEFAULT '{"kind":"default"}'::jsonb,
    routing      JSONB NOT NULL DEFAULT '{}'::jsonb,
    headers_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    defaults       JSONB NOT NULL DEFAULT '{}'::jsonb,
    overrides      JSONB NOT NULL DEFAULT '{}'::jsonb,
    efforts        JSONB NOT NULL DEFAULT '[]'::jsonb,
    effort_format  TEXT NOT NULL DEFAULT '',
    effort_in      TEXT NOT NULL DEFAULT '',
    effort_off     TEXT NOT NULL DEFAULT '',
    effort_budgets JSONB NOT NULL DEFAULT '{}'::jsonb,
    effort_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    strip          JSONB NOT NULL DEFAULT '[]'::jsonb,
    enabled      BOOLEAN NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL
);

ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS logo JSONB NOT NULL DEFAULT '{"kind":"default"}'::jsonb;
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS routing JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS efforts JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS effort_format TEXT NOT NULL DEFAULT '';
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS effort_in TEXT NOT NULL DEFAULT '';
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS effort_off TEXT NOT NULL DEFAULT '';
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS effort_budgets JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS effort_enabled BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE IF NOT EXISTS upstream_runtime (
    upstream_id          TEXT PRIMARY KEY REFERENCES upstreams(id) ON DELETE CASCADE,
    cooling_until        TIMESTAMPTZ,
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    input_tokens         BIGINT NOT NULL DEFAULT 0,
    output_tokens        BIGINT NOT NULL DEFAULT 0,
    cache_read_tokens    BIGINT NOT NULL DEFAULT 0,
    request_count        BIGINT NOT NULL DEFAULT 0,
    ttft_ewma_ms         DOUBLE PRECISION,
    throughput_ewma_tps  DOUBLE PRECISION,
    last_ttft_ms         DOUBLE PRECISION,
    last_throughput_tps  DOUBLE PRECISION,
    latency_samples      BIGINT NOT NULL DEFAULT 0,
    throughput_samples   BIGINT NOT NULL DEFAULT 0,
    performance_updated_at TIMESTAMPTZ,
    updated_at           TIMESTAMPTZ NOT NULL
);

ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS ttft_ewma_ms DOUBLE PRECISION;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS throughput_ewma_tps DOUBLE PRECISION;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS last_ttft_ms DOUBLE PRECISION;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS last_throughput_tps DOUBLE PRECISION;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS latency_samples BIGINT NOT NULL DEFAULT 0;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS throughput_samples BIGINT NOT NULL DEFAULT 0;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS performance_updated_at TIMESTAMPTZ;

-- Windowed usage starts empty on upgrade. Historical cumulative counters are
-- intentionally not backfilled because their window boundaries are unknowable.
CREATE TABLE IF NOT EXISTS upstream_usage_windows (
    upstream_id      TEXT NOT NULL REFERENCES upstreams(id) ON DELETE CASCADE,
    window_kind      TEXT NOT NULL CHECK (window_kind IN ('minute', 'day')),
    window_start     TIMESTAMPTZ NOT NULL,
    input_tokens     BIGINT NOT NULL DEFAULT 0,
    output_tokens    BIGINT NOT NULL DEFAULT 0,
    cache_read_tokens BIGINT NOT NULL DEFAULT 0,
    request_count    BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (upstream_id, window_kind, window_start)
);

CREATE INDEX IF NOT EXISTS upstream_usage_windows_start_idx
    ON upstream_usage_windows(window_kind, window_start);

-- Build the previous N:N shape only when it is needed for a fresh database or
-- the original Group 1:N Member upgrade. It is renamed to Policy below in the
-- same transaction, so none of these legacy tables survive a successful Open.
DO $$
BEGIN
    IF to_regclass('policies') IS NULL AND to_regclass('groups') IS NULL THEN
        CREATE TABLE groups (
            id         TEXT PRIMARY KEY,
            name       TEXT NOT NULL UNIQUE,
            note       TEXT NOT NULL DEFAULT '',
            enabled    BOOLEAN NOT NULL,
            created_at TIMESTAMPTZ NOT NULL,
            updated_at TIMESTAMPTZ NOT NULL
        );
    END IF;
    IF to_regclass('downstreams') IS NULL THEN
        CREATE TABLE downstreams (
            id         TEXT PRIMARY KEY,
            name       TEXT NOT NULL UNIQUE,
            note       TEXT NOT NULL DEFAULT '',
            enabled    BOOLEAN NOT NULL,
            created_at TIMESTAMPTZ NOT NULL,
            updated_at TIMESTAMPTZ NOT NULL
        );
    END IF;
    IF to_regclass('groups') IS NOT NULL THEN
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
    END IF;
END
$$;

-- One-way upgrade from the original Group 1:N Member schema. Parameter columns
-- were added during that schema's lifetime, so normalize them before copying.
ALTER TABLE IF EXISTS members ADD COLUMN IF NOT EXISTS defaults JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE IF EXISTS members ADD COLUMN IF NOT EXISTS overrides JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE IF EXISTS members ADD COLUMN IF NOT EXISTS strip JSONB NOT NULL DEFAULT '[]'::jsonb;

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

-- Preserve Group and binding IDs, member order, timestamps, runtime and usage.
-- A disabled legacy downstream binding becomes a disabled downstream itself.
DO $$
BEGIN
    IF to_regclass('groups') IS NOT NULL THEN
        ALTER TABLE groups RENAME TO policies;
        ALTER TABLE group_upstreams RENAME TO policy_upstreams;
        ALTER TABLE policy_upstreams RENAME COLUMN group_id TO policy_id;

        ALTER TABLE downstreams ADD COLUMN policy_id TEXT;
        UPDATE downstreams d
        SET policy_id = dg.group_id,
            enabled = d.enabled AND dg.enabled
        FROM downstream_groups dg
        WHERE dg.downstream_id = d.id;
        ALTER TABLE downstreams ALTER COLUMN policy_id SET NOT NULL;
        ALTER TABLE downstreams
            ADD CONSTRAINT downstreams_policy_id_fkey
            FOREIGN KEY (policy_id) REFERENCES policies(id) ON DELETE RESTRICT;
        DROP TABLE downstream_groups;
    END IF;
END
$$;

CREATE TABLE IF NOT EXISTS policies (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    note       TEXT NOT NULL DEFAULT '',
    enabled    BOOLEAN NOT NULL,
    mode       TEXT NOT NULL DEFAULT 'failover',
    custom     JSONB,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

ALTER TABLE policies ADD COLUMN IF NOT EXISTS mode TEXT NOT NULL DEFAULT 'failover';
ALTER TABLE policies ADD COLUMN IF NOT EXISTS custom JSONB;

-- The physical custom column remains to avoid a costly rename. Drop the legacy
-- checks before promoting custom.order, because the old mode CHECK rejects all
-- newly unified modes. The JSON configuration itself is preserved unchanged.
ALTER TABLE policies DROP CONSTRAINT IF EXISTS policies_custom_check;
ALTER TABLE policies DROP CONSTRAINT IF EXISTS policies_mode_check;
UPDATE policies
SET mode = COALESCE(custom->>'order', 'failover')
WHERE mode = 'custom';
ALTER TABLE policies ADD CONSTRAINT policies_mode_check
    CHECK (mode IN ('failover', 'round_robin', 'random', 'weighted_random',
        'weighted_round_robin', 'least_inflight', 'adaptive', 'quota_aware',
        'cost_first', 'session_affinity', 'rule_based', 'sticky_failover'));

CREATE TABLE IF NOT EXISTS policy_upstreams (
    policy_id   TEXT NOT NULL REFERENCES policies(id) ON DELETE CASCADE,
    upstream_id TEXT NOT NULL REFERENCES upstreams(id) ON DELETE CASCADE,
    enabled     BOOLEAN NOT NULL,
    weight      INTEGER NOT NULL DEFAULT 1,
    position    INTEGER NOT NULL,
    PRIMARY KEY (policy_id, upstream_id)
);

ALTER TABLE policy_upstreams ADD COLUMN IF NOT EXISTS weight INTEGER NOT NULL DEFAULT 1;

CREATE TABLE IF NOT EXISTS policy_active_upstreams (
    policy_id   TEXT NOT NULL REFERENCES policies(id) ON DELETE CASCADE,
    protocol    TEXT NOT NULL,
    upstream_id TEXT NOT NULL REFERENCES upstreams(id) ON DELETE CASCADE,
    updated_at  TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (policy_id, protocol)
);

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'policy_upstreams'::regclass AND conname = 'policy_upstreams_weight_check'
    ) THEN
        ALTER TABLE policy_upstreams ADD CONSTRAINT policy_upstreams_weight_check
            CHECK (weight BETWEEN 1 AND 10000);
    END IF;
END
$$;

ALTER TABLE IF EXISTS downstreams ADD COLUMN IF NOT EXISTS policy_id TEXT;
ALTER TABLE downstreams ALTER COLUMN policy_id SET NOT NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'downstreams'::regclass AND conname = 'downstreams_policy_id_fkey'
    ) THEN
        ALTER TABLE downstreams
            ADD CONSTRAINT downstreams_policy_id_fkey
            FOREIGN KEY (policy_id) REFERENCES policies(id) ON DELETE RESTRICT;
    END IF;
END
$$;

-- Cursor rows are deliberately created before any router/gateway cursor user.
-- They are authoritative PostgreSQL scheduling state, never Redis-only state.
CREATE TABLE IF NOT EXISTS policy_cursors (
    policy_id   TEXT NOT NULL REFERENCES policies(id) ON DELETE CASCADE,
    protocol    TEXT NOT NULL,
    next_offset BIGINT NOT NULL DEFAULT 0 CHECK (next_offset >= 0),
    PRIMARY KEY (policy_id, protocol)
);

CREATE INDEX IF NOT EXISTS policy_upstreams_order_idx
    ON policy_upstreams(policy_id, position, upstream_id);
CREATE INDEX IF NOT EXISTS policy_upstreams_upstream_idx
    ON policy_upstreams(upstream_id, policy_id);
CREATE INDEX IF NOT EXISTS downstreams_policy_idx
    ON downstreams(policy_id, id);
