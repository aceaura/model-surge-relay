package cache_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/cache"
)

type memoryBackend struct {
	mu       sync.Mutex
	values   map[string][]byte
	getErr   error
	setErr   error
	delErr   error
	ready    bool
	getCalls int
	setCalls int
}

func (m *memoryBackend) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.getCalls++
	if m.getErr != nil {
		return nil, m.getErr
	}
	return append([]byte(nil), m.values[key]...), nil
}
func (m *memoryBackend) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setCalls++
	if m.setErr != nil {
		return m.setErr
	}
	if m.values == nil {
		m.values = make(map[string][]byte)
	}
	m.values[key] = append([]byte(nil), value...)
	return nil
}
func (m *memoryBackend) Del(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.delErr != nil {
		return m.delErr
	}
	delete(m.values, key)
	return nil
}
func (m *memoryBackend) Ready(context.Context) bool { return m.ready }

func TestReadThroughDegradesAndRejectsCorruptValues(t *testing.T) {
	ctx := context.Background()
	backend := &memoryBackend{ready: true}
	c := cache.New(backend, time.Minute)
	loads := 0
	load := func() (string, error) { loads++; return "from-pg", nil }
	for i := 0; i < 2; i++ {
		value, err := cache.ReadThrough(ctx, c, "key", load)
		if err != nil || value != "from-pg" {
			t.Fatalf("read through = %q, %v", value, err)
		}
	}
	if loads != 1 {
		t.Fatalf("PG loads = %d, want cache hit", loads)
	}
	backend.values["key"] = []byte("not-json")
	value, err := cache.ReadThrough(ctx, c, "key", load)
	if err != nil || value != "from-pg" || loads != 2 {
		t.Fatalf("corrupt cache fallback = %q, %v, loads=%d", value, err, loads)
	}
	backend.getErr = errors.New("redis down")
	backend.setErr = errors.New("redis down")
	backend.delErr = errors.New("redis down")
	value, err = cache.ReadThrough(ctx, c, "key", load)
	if err != nil || value != "from-pg" || loads != 3 {
		t.Fatalf("Redis errors escaped: %q, %v", value, err)
	}
}

func TestNilBackendDoesNotCacheNegativeResultsAndReadyIsObservational(t *testing.T) {
	ctx := context.Background()
	c := cache.New(nil, time.Minute)
	if c.Ready(ctx) {
		t.Fatal("nil Redis reported ready")
	}
	loads := 0
	notFound := errors.New("not found")
	for i := 0; i < 2; i++ {
		_, err := cache.ReadThrough(ctx, c, "missing", func() (string, error) { loads++; return "", notFound })
		if !errors.Is(err, notFound) {
			t.Fatalf("load error = %v", err)
		}
	}
	if loads != 2 {
		t.Fatalf("negative result was cached: loads=%d", loads)
	}
}
