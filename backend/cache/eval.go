package cache

import "context"

// Eval runs a Lua script on the Redis backend when present. Non-Redis backends
// return ErrMiss so callers can fall back to local state.
func Eval(ctx context.Context, backend Backend, script string, keys []string, args ...any) (any, error) {
	r, ok := backend.(*redisBackend)
	if !ok || r == nil || r.client == nil {
		return nil, ErrMiss
	}
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	return r.client.Eval(ctx, script, keys, args...).Result()
}
