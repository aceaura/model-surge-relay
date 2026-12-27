// Package testenv provides gated, isolated PostgreSQL and Redis integration
// fixtures. TEST_PG_DSN and TEST_REDIS_ADDR are deliberately opt-in.
package testenv

import (
	"context"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/store"
)

const redisDBCount = 16

// Store opens this test binary's private schema and clears all configuration tables.
func Store(t *testing.T, caches ...*cache.Cache) *store.Store {
	t.Helper()
	s := open(t, caches...)
	if _, err := s.Pool().Exec(context.Background(), `TRUNCATE request_attempts, request_logs, chat_messages, chat_sessions, system_settings, policy_revisions, upstream_runtime, policy_cursors, policy_upstreams, downstreams, policies, upstreams CASCADE`); err != nil {
		t.Fatalf("truncate test tables: %v", err)
	}
	return s
}

// Open reopens the same private schema without truncating it, for persistence
// tests and additional Store instances sharing the same authoritative PG.
func Open(t *testing.T, caches ...*cache.Cache) *store.Store {
	t.Helper()
	return open(t, caches...)
}

func open(t *testing.T, caches ...*cache.Cache) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), DSN(t), caches...)
	if err != nil {
		t.Fatalf("open test postgres: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// DSN returns a search_path-scoped DSN unique to the current test binary.
func DSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("TEST_PG_DSN")
	if dsn == "" {
		t.Skip("TEST_PG_DSN not set")
	}
	schema := SchemaName()
	if err := ensureSchema(context.Background(), dsn, schema); err != nil {
		t.Fatalf("prepare test schema: %v", err)
	}
	scoped, err := withSearchPath(dsn, schema)
	if err != nil {
		t.Fatalf("scope test DSN: %v", err)
	}
	return scoped
}

// Cache returns a real Redis when configured and a disabled cache otherwise.
func Cache(t *testing.T) *cache.Cache {
	t.Helper()
	addr := os.Getenv("TEST_REDIS_ADDR")
	if addr == "" {
		return cache.New(nil, time.Minute)
	}
	return cache.New(RedisRequired(t), time.Minute)
}

// RedisRequired gates tests that specifically require real Redis.
func RedisRequired(t *testing.T) cache.Backend {
	t.Helper()
	addr := os.Getenv("TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("TEST_REDIS_ADDR not set")
	}
	db := RedisDB()
	clearRedis(t, addr, db)
	backend := cache.NewRedisDB(addr, db)
	t.Cleanup(func() { _ = cache.Close(backend) })
	return backend
}

func RedisDB() int { return int(hash() % redisDBCount) }

func clearRedis(t *testing.T, addr string, db int) {
	t.Helper()
	client := redis.NewClient(&redis.Options{Addr: addr, DB: db, DialTimeout: 500 * time.Millisecond})
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Only Relay versioned test prefixes are removed, never an entire Redis DB.
	for _, pattern := range []string{"msr:v2:*", "msr:v3:*", "msr:v4:*", "msr:v5:*", "msr:v6:*", "msr:v7:*", "msr:v8:*", "msr:ratelimit:*"} {
		iter := client.Scan(ctx, 0, pattern, 100).Iterator()
		for iter.Next(ctx) {
			if err := client.Del(ctx, iter.Val()).Err(); err != nil {
				t.Fatalf("clear Redis test key: %v", err)
			}
		}
		if err := iter.Err(); err != nil {
			t.Fatalf("scan Redis test keys: %v", err)
		}
	}
}

func ensureSchema(ctx context.Context, dsn, schema string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	_, err = conn.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS `+pgx.Identifier{schema}.Sanitize())
	return err
}

func withSearchPath(dsn, schema string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func SchemaName() string {
	base := strings.ToLower(filepath.Base(os.Args[0]))
	base = strings.TrimSuffix(strings.TrimSuffix(base, ".exe"), ".test")
	cleaned := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, base)
	return fmt.Sprintf("msr_test_%s_%d", cleaned, hash()%1000)
}

func hash() uint32 {
	sum := sha1.Sum([]byte(filepath.Base(os.Args[0])))
	return binary.BigEndian.Uint32(sum[:4])
}
