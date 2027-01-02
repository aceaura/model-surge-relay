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
    capabilities   JSONB NOT NULL DEFAULT '{}'::jsonb,
    strip          JSONB NOT NULL DEFAULT '[]'::jsonb,
    compat_report  JSONB NOT NULL DEFAULT '{}'::jsonb,
    enabled      BOOLEAN NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL,
    CONSTRAINT upstreams_capabilities_check CHECK (jsonb_typeof(capabilities) = 'object')
);

ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS logo JSONB NOT NULL DEFAULT '{"kind":"default"}'::jsonb;
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS routing JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS efforts JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS effort_format TEXT NOT NULL DEFAULT '';
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS effort_in TEXT NOT NULL DEFAULT '';
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS effort_off TEXT NOT NULL DEFAULT '';
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS effort_budgets JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS effort_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS capabilities JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE upstreams ADD COLUMN IF NOT EXISTS compat_report JSONB NOT NULL DEFAULT '{}'::jsonb;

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
    cooldown_level       INTEGER NOT NULL DEFAULT 0,
    cooldown_reason      TEXT NOT NULL DEFAULT '',
    cooldown_base_seconds INTEGER NOT NULL DEFAULT 0,
    credential_fingerprint TEXT NOT NULL DEFAULT '',
    updated_at           TIMESTAMPTZ NOT NULL
);

ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS ttft_ewma_ms DOUBLE PRECISION;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS throughput_ewma_tps DOUBLE PRECISION;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS last_ttft_ms DOUBLE PRECISION;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS last_throughput_tps DOUBLE PRECISION;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS latency_samples BIGINT NOT NULL DEFAULT 0;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS throughput_samples BIGINT NOT NULL DEFAULT 0;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS performance_updated_at TIMESTAMPTZ;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS cooldown_level INTEGER NOT NULL DEFAULT 0;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS cooldown_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS cooldown_base_seconds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS credential_fingerprint TEXT NOT NULL DEFAULT '';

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

-- chat_messages is created near the end of this file on fresh databases. Add
-- attachments ahead of the preflight when an older database already has it.
ALTER TABLE IF EXISTS chat_messages ADD COLUMN IF NOT EXISTS attachments JSONB NOT NULL DEFAULT '[]'::jsonb;

-- Reject partially created or incompatible system-console tables before any
-- CREATE TABLE IF NOT EXISTS can silently accept them. Missing tables are fine.
DO $$
DECLARE
    mismatch RECORD;
BEGIN
    WITH required(table_name, column_name, column_type) AS (
        VALUES
            ('system_settings', 'id', 'smallint'),
            ('system_settings', 'gateway_key', 'text'),
            ('system_settings', 'cooldown_threshold', 'integer'),
            ('system_settings', 'cooldown_duration_seconds', 'integer'),
            ('system_settings', 'response_header_timeout_seconds', 'integer'),
            ('system_settings', 'updated_at', 'timestamp with time zone'),
            ('request_logs', 'id', 'text'),
            ('request_logs', 'created_at', 'timestamp with time zone'),
            ('request_logs', 'source', 'text'),
            ('request_logs', 'protocol', 'text'),
            ('request_logs', 'downstream_id', 'text'),
            ('request_logs', 'downstream_name', 'text'),
            ('request_logs', 'policy_id', 'text'),
            ('request_logs', 'policy_name', 'text'),
            ('request_logs', 'mode', 'text'),
            ('request_logs', 'upstream_id', 'text'),
            ('request_logs', 'upstream_name', 'text'),
            ('request_logs', 'attempts', 'integer'),
            ('request_logs', 'status', 'integer'),
            ('request_logs', 'status_class', 'text'),
            ('request_logs', 'error_code', 'text'),
            ('request_logs', 'error_message', 'text'),
            ('request_logs', 'stream', 'boolean'),
            ('request_logs', 'ttfb_ms', 'integer'),
            ('request_logs', 'duration_ms', 'integer'),
            ('request_logs', 'input_tokens', 'bigint'),
            ('request_logs', 'output_tokens', 'bigint'),
            ('request_logs', 'cache_read_tokens', 'bigint'),
            ('request_logs', 'trace', 'jsonb'),
            ('request_logs', 'request_body', 'jsonb'),
            ('request_logs', 'response_body', 'text'),
            ('request_attempts', 'request_id', 'text'),
            ('request_attempts', 'seq', 'integer'),
            ('request_attempts', 'upstream_id', 'text'),
            ('request_attempts', 'upstream_name', 'text'),
            ('request_attempts', 'started_at', 'timestamp with time zone'),
            ('request_attempts', 'ttfb_ms', 'integer'),
            ('request_attempts', 'duration_ms', 'integer'),
            ('request_attempts', 'status', 'integer'),
            ('request_attempts', 'error_kind', 'text'),
            ('request_attempts', 'committed', 'boolean'),
            ('request_attempts', 'cooled', 'boolean'),
            ('request_attempts', 'retried', 'boolean'),
            ('request_attempts', 'retry_reason', 'text'),
            ('request_attempts', 'input_tokens', 'bigint'),
            ('request_attempts', 'output_tokens', 'bigint'),
            ('request_attempts', 'cache_read_tokens', 'bigint'),
            ('chat_sessions', 'id', 'text'),
            ('chat_sessions', 'title', 'text'),
            ('chat_sessions', 'downstream_id', 'text'),
            ('chat_sessions', 'protocol', 'text'),
            ('chat_sessions', 'created_at', 'timestamp with time zone'),
            ('chat_sessions', 'updated_at', 'timestamp with time zone'),
            ('chat_messages', 'id', 'bigint'),
            ('chat_messages', 'session_id', 'text'),
            ('chat_messages', 'role', 'text'),
            ('chat_messages', 'content', 'text'),
            ('chat_messages', 'request_id', 'text'),
            ('chat_messages', 'meta', 'jsonb'),
            ('chat_messages', 'attachments', 'jsonb'),
            ('chat_messages', 'created_at', 'timestamp with time zone'),
            ('upstreams', 'capabilities', 'jsonb')
    ), target_tables AS (
        SELECT DISTINCT table_name FROM required
    ), comparison AS (
        SELECT t.table_name,
               r.column_name AS expected_column,
               r.column_type AS expected_type,
               c.column_name AS actual_column,
               c.data_type AS actual_type
        FROM target_tables t
        LEFT JOIN required r ON r.table_name = t.table_name
        FULL JOIN information_schema.columns c
            ON c.table_schema = current_schema()
           AND c.table_name = t.table_name
           AND c.column_name = r.column_name
        WHERE t.table_name IS NOT NULL
          AND to_regclass(format('%I.%I', current_schema(), t.table_name)) IS NOT NULL
    )
    SELECT table_name, COALESCE(expected_column, actual_column) AS column_name,
           expected_type, actual_type
    INTO mismatch
    FROM comparison
    WHERE expected_column IS NULL
       OR actual_column IS NULL
       OR actual_type <> expected_type
    ORDER BY table_name, column_name
    LIMIT 1;

    IF FOUND THEN
        RAISE EXCEPTION 'system console migration precheck failed: %.% has type %, expected %',
            mismatch.table_name, mismatch.column_name,
            COALESCE(mismatch.actual_type, '<missing>'),
            COALESCE(mismatch.expected_type, '<no column>');
    END IF;
END
$$;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'upstreams'::regclass AND conname = 'upstreams_capabilities_check'
    ) THEN
        ALTER TABLE upstreams ADD CONSTRAINT upstreams_capabilities_check
            CHECK (jsonb_typeof(capabilities) = 'object');
    END IF;
END
$$;

CREATE TABLE IF NOT EXISTS system_settings (
    id                            SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    gateway_key                   TEXT NOT NULL,
    cooldown_threshold            INT NOT NULL CHECK (cooldown_threshold BETWEEN 1 AND 100),
    cooldown_duration_seconds     INT NOT NULL CHECK (cooldown_duration_seconds BETWEEN 1 AND 3600),
    response_header_timeout_seconds INT NOT NULL CHECK (response_header_timeout_seconds BETWEEN 1 AND 600),
    upstream_auto_check           BOOLEAN NOT NULL DEFAULT TRUE,
    upstream_check_timeout_seconds INT NOT NULL DEFAULT 15 CHECK (upstream_check_timeout_seconds BETWEEN 1 AND 60),
    updated_at                    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS request_logs (
    id                TEXT PRIMARY KEY,
    created_at        TIMESTAMPTZ NOT NULL,
    source            TEXT NOT NULL CHECK (source IN ('gateway', 'chat')),
    protocol          TEXT NOT NULL,
    downstream_id     TEXT,
    downstream_name   TEXT,
    policy_id         TEXT,
    policy_name       TEXT,
    mode              TEXT,
    upstream_id       TEXT,
    upstream_name     TEXT,
    attempts          INT NOT NULL DEFAULT 0,
    status            INT NOT NULL,
    status_class      TEXT NOT NULL CHECK (status_class IN ('success', 'client_error', 'upstream_error', 'rejected', 'canceled')),
    error_code        TEXT,
    error_message     TEXT,
    stream            BOOLEAN NOT NULL DEFAULT false,
    ttfb_ms           INT,
    duration_ms       INT NOT NULL,
    input_tokens      BIGINT NOT NULL DEFAULT 0,
    output_tokens     BIGINT NOT NULL DEFAULT 0,
    cache_read_tokens BIGINT NOT NULL DEFAULT 0,
    trace             JSONB NOT NULL,
    request_body      JSONB,
    response_body     TEXT
);
CREATE INDEX IF NOT EXISTS request_logs_created_idx
    ON request_logs (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS request_logs_downstream_idx
    ON request_logs (downstream_id, created_at DESC);
CREATE INDEX IF NOT EXISTS request_logs_policy_idx
    ON request_logs (policy_id, created_at DESC);
CREATE INDEX IF NOT EXISTS request_logs_status_idx
    ON request_logs (status_class, created_at DESC);

CREATE TABLE IF NOT EXISTS request_attempts (
    request_id        TEXT NOT NULL REFERENCES request_logs(id) ON DELETE CASCADE,
    seq               INT NOT NULL,
    upstream_id       TEXT NOT NULL,
    upstream_name     TEXT NOT NULL,
    started_at        TIMESTAMPTZ NOT NULL,
    ttfb_ms           INT,
    duration_ms       INT NOT NULL,
    status            INT NOT NULL,
    error_kind        TEXT,
    committed         BOOLEAN NOT NULL,
    cooled            BOOLEAN NOT NULL,
    retried           BOOLEAN NOT NULL,
    retry_reason      TEXT,
    input_tokens      BIGINT NOT NULL DEFAULT 0,
    output_tokens     BIGINT NOT NULL DEFAULT 0,
    cache_read_tokens BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (request_id, seq)
);
CREATE INDEX IF NOT EXISTS request_attempts_upstream_idx
    ON request_attempts (upstream_id, started_at DESC);

CREATE TABLE IF NOT EXISTS chat_sessions (
    id            TEXT PRIMARY KEY,
    title         TEXT NOT NULL DEFAULT '新对话',
    downstream_id TEXT,
    protocol      TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS chat_messages (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    session_id  TEXT NOT NULL REFERENCES chat_sessions(id) ON DELETE CASCADE,
    role        TEXT NOT NULL CHECK (role IN ('user', 'assistant', 'error')),
    content     TEXT NOT NULL,
    request_id  TEXT,
    meta        JSONB,
    attachments JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chat_messages_attachments_check CHECK (jsonb_typeof(attachments) = 'array')
);

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'chat_messages'::regclass AND conname = 'chat_messages_attachments_check'
    ) THEN
        ALTER TABLE chat_messages ADD CONSTRAINT chat_messages_attachments_check
            CHECK (jsonb_typeof(attachments) = 'array');
    END IF;
END
$$;
CREATE INDEX IF NOT EXISTS chat_messages_session_idx
    ON chat_messages (session_id, id);

-- Policy maturity hardening: success EWMA, half-open probe lease, downstream
-- active rate limits, stream idle timeout setting and policy revision history.
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS success_ewma DOUBLE PRECISION;
ALTER TABLE upstream_runtime ADD COLUMN IF NOT EXISTS probe_until TIMESTAMPTZ;
ALTER TABLE downstreams ADD COLUMN IF NOT EXISTS rpm INTEGER NOT NULL DEFAULT 0;
ALTER TABLE downstreams ADD COLUMN IF NOT EXISTS max_concurrency INTEGER NOT NULL DEFAULT 0;
ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS stream_idle_timeout_seconds INT NOT NULL DEFAULT 120;
ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS upstream_auto_check BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS upstream_check_timeout_seconds INT NOT NULL DEFAULT 15 CHECK (upstream_check_timeout_seconds BETWEEN 1 AND 60);
-- Request logs follow the Upstream standard: kept until explicitly cleared,
-- never purged by age. Drop the legacy retention knob from older databases.
ALTER TABLE system_settings DROP COLUMN IF EXISTS log_retention_days;

-- Body capture follows the Upstream always-on standard: not a setting.
-- Drop the legacy toggle from older databases.
ALTER TABLE system_settings DROP COLUMN IF EXISTS capture_bodies;

CREATE TABLE IF NOT EXISTS policy_revisions (
    id         TEXT PRIMARY KEY,
    policy_id  TEXT NOT NULL REFERENCES policies(id) ON DELETE CASCADE,
    revision   BIGINT NOT NULL,
    summary    JSONB NOT NULL DEFAULT '[]'::jsonb,
    snapshot   JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT policy_revisions_policy_revision_unique UNIQUE (policy_id, revision)
);

CREATE INDEX IF NOT EXISTS policy_revisions_policy_idx
    ON policy_revisions (policy_id, revision DESC);

-- Canonical protocol enums aligned with ModelSurge Upstream. Rewrites legacy
-- Relay enum values on upgrade so routes, cursors, logs and compat reports agree.
UPDATE upstreams SET protocol = 'chat_completions' WHERE protocol = 'openai_chat';
UPDATE upstreams SET protocol = 'responses' WHERE protocol = 'openai_responses';
UPDATE policy_active_upstreams SET protocol = 'chat_completions' WHERE protocol = 'openai_chat';
UPDATE policy_active_upstreams SET protocol = 'responses' WHERE protocol = 'openai_responses';
UPDATE policy_cursors SET protocol = 'chat_completions' WHERE protocol = 'openai_chat';
UPDATE policy_cursors SET protocol = 'responses' WHERE protocol = 'openai_responses';
UPDATE request_logs SET protocol = 'chat_completions' WHERE protocol = 'openai_chat';
UPDATE request_logs SET protocol = 'responses' WHERE protocol = 'openai_responses';
UPDATE chat_sessions SET protocol = 'chat_completions' WHERE protocol = 'openai_chat';
UPDATE chat_sessions SET protocol = 'responses' WHERE protocol = 'openai_responses';
UPDATE upstreams
   SET compat_report = jsonb_set(compat_report, '{protocol}', to_jsonb('chat_completions'::text))
 WHERE compat_report->>'protocol' = 'openai_chat';
UPDATE upstreams
   SET compat_report = jsonb_set(compat_report, '{protocol}', to_jsonb('responses'::text))
 WHERE compat_report->>'protocol' = 'openai_responses';
UPDATE request_logs
   SET trace = jsonb_set(trace, '{facts,protocol}', to_jsonb('chat_completions'::text))
 WHERE trace->'facts'->>'protocol' = 'openai_chat';
UPDATE request_logs
   SET trace = jsonb_set(trace, '{facts,protocol}', to_jsonb('responses'::text))
 WHERE trace->'facts'->>'protocol' = 'openai_responses';
