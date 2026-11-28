// Package cache treats Redis as a disposable, read-only projection of PostgreSQL.
package cache

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// ErrMiss covers absent keys, unavailable backends and empty values.
var ErrMiss = errors.New("cache miss")

// Backend permits deterministic cache fault injection in tests.
type Backend interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	Del(ctx context.Context, key string) error
	Ready(ctx context.Context) bool
}

type Cache struct {
	backend Backend
	ttl     time.Duration
}

// New accepts a nil backend, meaning Redis is not configured.
func New(backend Backend, ttl time.Duration) *Cache {
	return &Cache{backend: backend, ttl: ttl}
}

func (c *Cache) enabled() bool { return c != nil && c.backend != nil }

// Ready is observational only and never affects PostgreSQL readiness.
func (c *Cache) Ready(ctx context.Context) bool {
	return c.enabled() && c.backend.Ready(ctx)
}

func (c *Cache) get(ctx context.Context, key string) ([]byte, error) {
	if !c.enabled() {
		return nil, ErrMiss
	}
	raw, err := c.backend.Get(ctx, key)
	if err != nil || len(raw) == 0 {
		return nil, ErrMiss
	}
	return raw, nil
}

func (c *Cache) set(ctx context.Context, key string, raw []byte) error {
	if !c.enabled() {
		return nil
	}
	return c.backend.Set(ctx, key, raw, c.ttl)
}

// Invalidate is best effort. Every operation has a bounded Redis timeout and
// every stored value has a TTL as the final recovery mechanism.
func (c *Cache) Invalidate(ctx context.Context, keys ...string) {
	if !c.enabled() {
		return
	}
	for _, key := range keys {
		_ = c.backend.Del(ctx, key)
	}
}

func cachedValue[T any](ctx context.Context, c *Cache, key string) (T, bool) {
	var zero T
	raw, err := c.get(ctx, key)
	if err != nil {
		return zero, false
	}
	var value T
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) == nil {
		var extra any
		if err := decoder.Decode(&extra); errors.Is(err, io.EOF) {
			return value, true
		}
	}
	c.Invalidate(ctx, key)
	return zero, false
}

func loadAndSet[T any](ctx context.Context, c *Cache, key string, load func() (T, error)) (T, error) {
	var zero T
	loaded, err := load()
	if err != nil {
		return zero, err
	}
	raw, err := json.Marshal(loaded)
	if err != nil {
		return loaded, nil
	}
	if err := c.set(ctx, key, raw); err != nil {
		c.Invalidate(ctx, key)
	}
	return loaded, nil
}

// ReadThrough falls back to PostgreSQL for every cache or decoding failure.
func ReadThrough[T any](ctx context.Context, c *Cache, key string, load func() (T, error)) (T, error) {
	if value, ok := cachedValue[T](ctx, c, key); ok {
		return value, nil
	}
	return loadAndSet(ctx, c, key, load)
}

// ReadThroughLocked serializes cache refills with external invalidation. The
// lock callback must run locked before releasing the lock and return any lock
// acquisition, callback or release error. A value cached while waiting for the
// lock is observed by the second GET and avoids another PostgreSQL load.
func ReadThroughLocked[T any](ctx context.Context, c *Cache, key string, lock func(locked func() error) error, load func() (T, error)) (T, error) {
	if value, ok := cachedValue[T](ctx, c, key); ok {
		return value, nil
	}
	var value T
	if err := lock(func() error {
		if cached, ok := cachedValue[T](ctx, c, key); ok {
			value = cached
			return nil
		}
		loaded, err := loadAndSet(ctx, c, key, load)
		if err != nil {
			return err
		}
		value = loaded
		return nil
	}); err != nil {
		var zero T
		return zero, err
	}
	return value, nil
}
