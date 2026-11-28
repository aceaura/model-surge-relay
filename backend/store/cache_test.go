package store_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
)

type routeCacheBackend struct {
	mu       sync.Mutex
	values   map[string][]byte
	getErr   error
	setErr   error
	delErr   error
	getCalls int
	setCalls int
	delCalls int
}

func newRouteCacheBackend() *routeCacheBackend {
	return &routeCacheBackend{values: make(map[string][]byte)}
}

func (b *routeCacheBackend) Get(_ context.Context, key string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.getCalls++
	if b.getErr != nil {
		return nil, b.getErr
	}
	return append([]byte(nil), b.values[key]...), nil
}

func (b *routeCacheBackend) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.setCalls++
	if b.setErr != nil {
		return b.setErr
	}
	b.values[key] = append([]byte(nil), value...)
	return nil
}

func (b *routeCacheBackend) Del(_ context.Context, key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.delCalls++
	if b.delErr != nil {
		return b.delErr
	}
	delete(b.values, key)
	return nil
}

func (b *routeCacheBackend) Ready(context.Context) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.getErr == nil
}

func (b *routeCacheBackend) value(key string) ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	value, ok := b.values[key]
	return append([]byte(nil), value...), ok
}

func (b *routeCacheBackend) put(key string, value []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.values[key] = append([]byte(nil), value...)
}

func (b *routeCacheBackend) fail(getErr, setErr, delErr error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.getErr, b.setErr, b.delErr = getErr, setErr, delErr
}

func (b *routeCacheBackend) counts() (gets, sets, dels int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.getCalls, b.setCalls, b.delCalls
}

func (b *routeCacheBackend) keyCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.values)
}

func requireRouteCacheMiss(t *testing.T, backend *routeCacheBackend) {
	t.Helper()
	if _, ok := backend.value(cache.RoutesKey()); ok {
		t.Fatal("configuration write left the shared route snapshot cached")
	}
}

func TestRouteCacheHitRetainsSecretJSONAndSingleSnapshot(t *testing.T) {
	ctx := context.Background()
	backend := newRouteCacheBackend()
	st1 := testenv.Store(t, cache.New(backend, time.Minute))
	st2 := testenv.Open(t, cache.New(backend, time.Minute))
	downstream := createTestDownstream(t, st1, "cached.public")
	group := createTestGroup(t, st1, "internal cached")
	input := testUpstreamInput("cached upstream", domain.OpenAIChat)
	input.APIKey = stringPointer("route-cache-secret")
	input.Headers = map[string]string{"X-Team": "relay"}
	input.Defaults = map[string]any{"integer": json.Number("9007199254740993"), "nested": map[string]any{"default": true}}
	input.Overrides = map[string]any{"top_p": json.Number("0.8")}
	input.Strip = []string{"metadata.remove", "obsolete"}
	upstream := createTestUpstream(t, st1, input)
	if _, err := st1.ReplaceGroupUpstreams(ctx, group.ID, []domain.GroupUpstreamBindingInput{{UpstreamID: upstream.ID, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st1.ReplaceDownstreamGroups(ctx, downstream.ID, []domain.DownstreamGroupBindingInput{{GroupID: group.ID, Enabled: true}}); err != nil {
		t.Fatal(err)
	}

	route, err := st2.Route(ctx, downstream.Name)
	if err != nil || len(route.Groups) != 1 || len(route.Groups[0].Upstreams) != 1 {
		t.Fatalf("initial route = %+v, %v", route, err)
	}
	got := route.Groups[0].Upstreams[0].Upstream
	if got.APIKey != "route-cache-secret" || got.Headers["X-Team"] != "relay" ||
		!reflect.DeepEqual(got.Defaults, input.Defaults) || !reflect.DeepEqual(got.Overrides, input.Overrides) ||
		!reflect.DeepEqual(got.Strip, input.Strip) {
		t.Fatalf("private route lost secret or parameters: %+v", got)
	}
	raw, ok := backend.value(cache.RoutesKey())
	if !ok || !bytes.Contains(raw, []byte("route-cache-secret")) || !bytes.Contains(raw, []byte(`"api_key"`)) ||
		!bytes.Contains(raw, []byte("9007199254740993")) || !bytes.Contains(raw, []byte(`"overrides"`)) {
		t.Fatalf("single private route snapshot = %s, present=%v", raw, ok)
	}
	if backend.keyCount() != 1 {
		t.Fatalf("route cache created %d keys, want only %s", backend.keyCount(), cache.RoutesKey())
	}
	_, sets, _ := backend.counts()
	if sets != 1 {
		t.Fatalf("cache Set calls = %d, want 1", sets)
	}

	// Reading through another Store must be a genuine Redis hit, not a PG reload.
	cached, err := st1.Route(ctx, downstream.Name)
	if err != nil || !reflect.DeepEqual(cached, route) {
		t.Fatalf("cached route = %+v, %v; want %+v", cached, err, route)
	}
	gets, sets, _ := backend.counts()
	if gets != 2 || sets != 1 {
		t.Fatalf("cache hit counters: gets=%d sets=%d, want gets=2 sets=1", gets, sets)
	}
	if cached.Groups[0].Upstreams[0].Upstream.APIKey != "route-cache-secret" ||
		!reflect.DeepEqual(cached.Groups[0].Upstreams[0].Upstream.Defaults, input.Defaults) {
		t.Fatalf("cache hit lost secret or JSON numbers: %+v", cached)
	}
}

func TestIndirectWritesInvalidateSharedRouteSnapshotAcrossStores(t *testing.T) {
	ctx := context.Background()
	backend := newRouteCacheBackend()
	st1 := testenv.Store(t, cache.New(backend, time.Minute))
	st2 := testenv.Open(t, cache.New(backend, time.Minute))
	downstream := createTestDownstream(t, st1, "invalidated.public")
	mainGroup := createTestGroup(t, st1, "main internal")
	otherGroup := createTestGroup(t, st1, "other internal")
	firstInput := testUpstreamInput("first", domain.OpenAIChat)
	firstInput.APIKey = stringPointer("retained-secret")
	firstInput.Defaults = map[string]any{"version": json.Number("1")}
	first := createTestUpstream(t, st1, firstInput)
	second := createTestUpstream(t, st1, testUpstreamInput("second", domain.Anthropic))
	if _, err := st1.ReplaceGroupUpstreams(ctx, mainGroup.ID, []domain.GroupUpstreamBindingInput{{UpstreamID: first.ID, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st1.ReplaceDownstreamGroups(ctx, downstream.ID, []domain.DownstreamGroupBindingInput{{GroupID: mainGroup.ID, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st2.Route(ctx, downstream.Name); err != nil {
		t.Fatal(err)
	}

	updatedInput := testUpstreamInput("first updated", domain.OpenAIResponses)
	updatedInput.BaseURL = "https://updated.example"
	updatedInput.NativeModel = "updated-native"
	updatedInput.Defaults = map[string]any{"version": json.Number("2"), "big": json.Number("9007199254740993")}
	updatedInput.Overrides = map[string]any{"top_p": json.Number("0.4")}
	updatedInput.Strip = []string{"new.strip"}
	updatedInput.Enabled = false
	updatedInput.APIKey = nil
	if _, err := st1.UpdateUpstream(ctx, first.ID, updatedInput); err != nil {
		t.Fatal(err)
	}
	requireRouteCacheMiss(t, backend)
	route, err := st2.Route(ctx, downstream.Name)
	if err != nil || len(route.Groups) != 1 || len(route.Groups[0].Upstreams) != 1 {
		t.Fatalf("route after upstream update = %+v, %v", route, err)
	}
	updated := route.Groups[0].Upstreams[0].Upstream
	if updated.APIKey != "retained-secret" || updated.BaseURL != "https://updated.example" || updated.Enabled ||
		!reflect.DeepEqual(updated.Defaults, updatedInput.Defaults) || !reflect.DeepEqual(updated.Overrides, updatedInput.Overrides) ||
		!reflect.DeepEqual(updated.Strip, updatedInput.Strip) {
		t.Fatalf("second Store saw stale upstream: %+v", updated)
	}

	newOrder := []domain.GroupUpstreamBindingInput{{UpstreamID: second.ID, Enabled: false}, {UpstreamID: first.ID, Enabled: true}}
	if _, err := st1.ReplaceGroupUpstreams(ctx, mainGroup.ID, newOrder); err != nil {
		t.Fatal(err)
	}
	requireRouteCacheMiss(t, backend)
	route, err = st2.Route(ctx, downstream.Name)
	if err != nil || len(route.Groups) != 1 || len(route.Groups[0].Upstreams) != 2 {
		t.Fatalf("route after indirect group binding update = %+v, %v", route, err)
	}
	upstreams := route.Groups[0].Upstreams
	if upstreams[0].Upstream.ID != second.ID || upstreams[0].Position != 0 || upstreams[0].Enabled ||
		upstreams[1].Upstream.ID != first.ID || upstreams[1].Position != 1 || !upstreams[1].Enabled {
		t.Fatalf("second Store saw stale group/upstream order: %+v", upstreams)
	}

	if _, err := st1.UpdateGroup(ctx, mainGroup.ID, "main internal updated", "indirect note", false); err != nil {
		t.Fatal(err)
	}
	requireRouteCacheMiss(t, backend)
	route, err = st2.Route(ctx, downstream.Name)
	if err != nil || len(route.Groups) != 1 || route.Groups[0].Group.Name != "main internal updated" ||
		route.Groups[0].Group.Note != "indirect note" || route.Groups[0].Group.Enabled {
		t.Fatalf("route after group update = %+v, %v", route, err)
	}

	newGroups := []domain.DownstreamGroupBindingInput{{GroupID: otherGroup.ID, Enabled: true}, {GroupID: mainGroup.ID, Enabled: false}}
	if _, err := st1.ReplaceDownstreamGroups(ctx, downstream.ID, newGroups); err != nil {
		t.Fatal(err)
	}
	requireRouteCacheMiss(t, backend)
	route, err = st2.Route(ctx, downstream.Name)
	if err != nil || len(route.Groups) != 2 || route.Groups[0].Group.ID != otherGroup.ID || route.Groups[0].Position != 0 ||
		!route.Groups[0].Enabled || route.Groups[1].Group.ID != mainGroup.ID || route.Groups[1].Position != 1 || route.Groups[1].Enabled {
		t.Fatalf("route after downstream binding update = %+v, %v", route, err)
	}

	if _, err := st1.UpdateDownstream(ctx, downstream.ID, "renamed.public", "renamed note", false); err != nil {
		t.Fatal(err)
	}
	requireRouteCacheMiss(t, backend)
	_, err = st2.Route(ctx, downstream.Name)
	requireStoreError(t, err, apperr.NotFound, "")
	route, err = st2.Route(ctx, "renamed.public")
	if err != nil || route.Downstream.Name != "renamed.public" || route.Downstream.Enabled || route.Downstream.Note != "renamed note" {
		t.Fatalf("route after public rename = %+v, %v", route, err)
	}
	if backend.keyCount() != 1 {
		t.Fatalf("invalidation created multiple cache keys: %d", backend.keyCount())
	}
	if _, ok := backend.value(cache.RoutesKey()); !ok {
		t.Fatal("resolved route did not repopulate the single shared snapshot")
	}
}

func TestRouteCacheFailuresAndCorruptionFallBackToPostgres(t *testing.T) {
	ctx := context.Background()
	backend := newRouteCacheBackend()
	backend.fail(errors.New("get failed"), errors.New("set failed"), errors.New("delete failed"))
	st := testenv.Store(t, cache.New(backend, time.Minute))
	downstream := createTestDownstream(t, st, "degraded.public")
	group := createTestGroup(t, st, "degraded internal")
	upstream := createTestUpstream(t, st, testUpstreamInput("degraded", domain.OpenAIChat))
	if _, err := st.ReplaceGroupUpstreams(ctx, group.ID, []domain.GroupUpstreamBindingInput{{UpstreamID: upstream.ID, Enabled: true}}); err != nil {
		t.Fatalf("cache delete failure escaped binding write: %v", err)
	}
	if _, err := st.ReplaceDownstreamGroups(ctx, downstream.ID, []domain.DownstreamGroupBindingInput{{GroupID: group.ID, Enabled: true}}); err != nil {
		t.Fatalf("cache delete failure escaped downstream binding: %v", err)
	}
	route, err := st.Route(ctx, downstream.Name)
	if err != nil || route.Downstream.ID != downstream.ID || len(route.Groups) != 1 || len(route.Groups[0].Upstreams) != 1 {
		t.Fatalf("cache failures escaped route read: %+v, %v", route, err)
	}

	backend.fail(nil, nil, nil)
	backend.put(cache.RoutesKey(), []byte("corrupt"))
	route, err = st.Route(ctx, downstream.Name)
	if err != nil || route.Downstream.ID != downstream.ID || len(route.Groups) != 1 {
		t.Fatalf("corrupt route cache did not fall back to PG: %+v, %v", route, err)
	}
	raw, ok := backend.value(cache.RoutesKey())
	if !ok || !json.Valid(raw) {
		t.Fatalf("corrupt route cache was not replaced: %q, present=%v", raw, ok)
	}
}

func TestRealRedisRouteSnapshotRetainsPrivateConfig(t *testing.T) {
	backend := testenv.RedisRequired(t)
	st := testenv.Store(t, cache.New(backend, time.Minute))
	ctx := context.Background()
	downstream := createTestDownstream(t, st, "redis.public")
	group := createTestGroup(t, st, "redis internal")
	input := testUpstreamInput("redis upstream", domain.OpenAIChat)
	input.APIKey = stringPointer("redis-private-secret")
	input.Defaults = map[string]any{"integer": json.Number("9007199254740993")}
	input.Overrides = map[string]any{"enabled": true}
	input.Strip = []string{"private.path"}
	upstream := createTestUpstream(t, st, input)
	if _, err := st.ReplaceGroupUpstreams(ctx, group.ID, []domain.GroupUpstreamBindingInput{{UpstreamID: upstream.ID, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReplaceDownstreamGroups(ctx, downstream.ID, []domain.DownstreamGroupBindingInput{{GroupID: group.ID, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	first, err := st.Route(ctx, downstream.Name)
	if err != nil || len(first.Groups) != 1 || len(first.Groups[0].Upstreams) != 1 {
		t.Fatalf("initial real Redis route = %+v, %v", first, err)
	}
	second, err := st.Route(ctx, downstream.Name)
	if err != nil || !reflect.DeepEqual(second, first) || second.Groups[0].Upstreams[0].Upstream.APIKey != "redis-private-secret" ||
		!reflect.DeepEqual(second.Groups[0].Upstreams[0].Upstream.Defaults, input.Defaults) {
		t.Fatalf("real Redis route hit = %+v, %v", second, err)
	}
	raw, err := backend.Get(ctx, cache.RoutesKey())
	if err != nil || !bytes.Contains(raw, []byte("redis-private-secret")) || !bytes.Contains(raw, []byte("9007199254740993")) {
		t.Fatalf("real Redis private snapshot = %s, %v", raw, err)
	}
}
