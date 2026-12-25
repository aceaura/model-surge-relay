// Package affinitypin stores session-affinity pins in Redis with a bounded
// in-memory sliding-TTL LRU fallback. Pin values are upstream IDs and pin keys
// are salted SHA-256 digests, so neither plaintext session keys nor prompt
// prefixes are persisted anywhere.
package affinitypin

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/redis/go-redis/v9"
)

const (
	DefaultLocalCapacity = 100000
	redisKeyPrefix       = "msr:v7:affinity-pin:"
)

const pinScript = `
local cur = redis.call('GET', KEYS[1])
if not cur then
  redis.call('SET', KEYS[1], ARGV[1], 'EX', tonumber(ARGV[2]))
  return 1
elseif cur == ARGV[1] then
  redis.call('EXPIRE', KEYS[1], tonumber(ARGV[2]))
  return 2
end
return 0
`

type localPin struct {
	upstreamID string
	expiresAt  time.Time
}

// Store serves cross-instance pins from Redis and falls back to a local LRU
// when Redis is unavailable. Lookups are strictly read-only (no TTL refresh).
type Store struct {
	backend  cache.Backend
	capacity int
	mu       sync.Mutex
	items    map[string]*list.Element
	lru      *list.List
	now      func() time.Time
}

type entry struct {
	key string
	val localPin
}

func New(backend cache.Backend) *Store {
	return newStore(backend, DefaultLocalCapacity)
}

func newStore(backend cache.Backend, capacity int) *Store {
	if capacity <= 0 {
		capacity = DefaultLocalCapacity
	}
	return &Store{
		backend:  backend,
		capacity: capacity,
		items:    make(map[string]*list.Element),
		lru:      list.New(),
		now:      time.Now,
	}
}

// Key builds an opaque Redis key scoped to policy and optionally downstream.
func Key(policyID, downstreamID string, scopeByDownstream bool, sessionKey string) string {
	downstreamScope := "*"
	if scopeByDownstream {
		downstreamScope = downstreamID
	}
	sessionDigest := sha256.Sum256([]byte(sessionKey))
	raw := "msr-affinity-pin-v1\x00" + policyID + "\x00" + downstreamScope + "\x00" + hex.EncodeToString(sessionDigest[:])
	digest := sha256.Sum256([]byte(raw))
	return redisKeyPrefix + hex.EncodeToString(digest[:])
}

// Lookup returns the pinned upstream ID without extending its TTL or mutating
// any shared state (safe for dry-run and hot-path reads alike).
func (s *Store) Lookup(ctx context.Context, key string) (string, bool) {
	if s == nil || key == "" {
		return "", false
	}
	if s.backend != nil {
		raw, err := s.backend.Get(ctx, key)
		switch {
		case err == nil:
			if len(raw) == 0 {
				return "", false
			}
			return string(raw), true
		case errors.Is(err, redis.Nil):
			// A healthy Redis miss is authoritative; never serve stale local pins.
			return "", false
		default:
			// Redis unreachable (or non-Redis test backend) -> local fallback.
		}
	}
	return s.lookupLocal(key)
}

func (s *Store) lookupLocal(key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	element, ok := s.items[key]
	if !ok {
		return "", false
	}
	item := element.Value.(*entry)
	if !s.now().Before(item.val.expiresAt) {
		s.lru.Remove(element)
		delete(s.items, key)
		return "", false
	}
	return item.val.upstreamID, true
}

// EstablishOrTouch runs on complete 2xx success only. First writer establishes
// the pin (NX semantics); the same upstream refreshes its idle TTL; a different
// upstream never overwrites an existing pin (repin_on_failover=false).
// Local LRU applies the same rule so degraded operation stays consistent.
func (s *Store) EstablishOrTouch(ctx context.Context, key, upstreamID string, ttl time.Duration) (redisApplied bool) {
	if s == nil || key == "" || upstreamID == "" || ttl <= 0 {
		return false
	}
	seconds := int(ttl / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	effectiveTTL := time.Duration(seconds) * time.Second
	s.touchLocal(key, upstreamID, effectiveTTL)
	if s.backend == nil {
		return false
	}
	_, err := cache.Eval(ctx, s.backend, pinScript, []string{key}, upstreamID, strconv.Itoa(seconds))
	return err == nil
}

func (s *Store) touchLocal(key, upstreamID string, ttl time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if element, ok := s.items[key]; ok {
		item := element.Value.(*entry)
		if item.val.upstreamID == upstreamID {
			item.val.expiresAt = now.Add(ttl)
			s.lru.MoveToFront(element)
		}
		return
	}
	for len(s.items) >= s.capacity {
		oldest := s.lru.Back()
		if oldest == nil {
			break
		}
		item := oldest.Value.(*entry)
		s.lru.Remove(oldest)
		delete(s.items, item.key)
	}
	element := s.lru.PushFront(&entry{key: key, val: localPin{upstreamID: upstreamID, expiresAt: now.Add(ttl)}})
	s.items[key] = element
}
