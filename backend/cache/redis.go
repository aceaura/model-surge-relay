package cache

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
)

const opTimeout = 500 * time.Millisecond

type redisBackend struct {
	client *redis.Client
}

// NewRedis constructs an optional Redis client without connecting eagerly.
func NewRedis(addr string) Backend { return NewRedisWithOptions(addr, "", 0) }

// NewRedisDB selects a logical database, primarily for isolated tests.
func NewRedisDB(addr string, db int) Backend { return NewRedisWithOptions(addr, "", db) }

func NewRedisWithOptions(addr, password string, db int) Backend {
	return &redisBackend{client: redis.NewClient(&redis.Options{
		Addr: addr, Password: password, DB: db,
		DialTimeout: opTimeout, ReadTimeout: opTimeout, WriteTimeout: opTimeout,
	})}
}

func (r *redisBackend) Get(ctx context.Context, key string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	return r.client.Get(ctx, key).Bytes()
}

func (r *redisBackend) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	return r.client.Set(ctx, key, value, ttl).Err()
}

func (r *redisBackend) Del(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	return r.client.Del(ctx, key).Err()
}

func (r *redisBackend) Ready(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	return r.client.Ping(ctx).Err() == nil
}

func (r *redisBackend) Close() error { return r.client.Close() }

// Close releases a concrete Redis client when the backend supports it.
func Close(backend Backend) error {
	if closer, ok := backend.(interface{ Close() error }); ok {
		return closer.Close()
	}
	return nil
}
