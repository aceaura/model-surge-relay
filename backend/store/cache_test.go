package store_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/selection"
	"github.com/aceaura/model-surge-relay/backend/store"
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

type pausedRouteCacheBackend struct {
	*routeCacheBackend
	setStarted chan struct{}
	allowSet   chan struct{}
	startOnce  sync.Once
}

func (b *pausedRouteCacheBackend) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	b.startOnce.Do(func() { close(b.setStarted) })
	select {
	case <-b.allowSet:
		return b.routeCacheBackend.Set(ctx, key, value, ttl)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func requireRouteCacheMiss(t *testing.T, backend *routeCacheBackend) {
	t.Helper()
	if _, ok := backend.value(store.RoutesCacheKey); ok {
		t.Fatal("configuration write left the v6 route snapshot cached")
	}
}

func TestV6RouteCacheHitRetainsSecretAndNeverReadsLegacyRoutes(t *testing.T) {
	ctx := context.Background()
	backend := newRouteCacheBackend()
	st1 := testStore(t, cache.New(backend, time.Minute))
	st2 := testenv.Open(t, cache.New(backend, time.Minute))
	input := testUpstreamInput("cached upstream", domain.OpenAIChat)
	input.APIKey = stringPointer("route-cache-secret")
	input.Logo = domain.Logo{Kind: domain.LogoCustom, Data: base64.StdEncoding.EncodeToString([]byte("RIFF\x00\x00\x00\x00WEBPcache")), MIME: "image/webp"}
	input.Routing = domain.UpstreamRouting{Region: "eu-west", Compliance: []string{"gdpr"}, Tags: map[string]string{"quality_tier": "gold"},
		Pricing: selection.Pricing{Currency: "EUR", InputMicrosPerMillion: 99}}
	input.Headers = map[string]string{"X-Team": "relay"}
	input.Defaults = map[string]any{"integer": json.Number("9007199254740993"), "nested": map[string]any{"default": true}}
	input.Overrides = map[string]any{"top_p": json.Number("0.8")}
	input.Efforts = []domain.EffortEntry{{Name: "low", Value: "medium"}}
	input.EffortFormat = "openai_responses"
	input.EffortIn = "openai_chat"
	input.EffortOff = "between_tools"
	input.EffortBudgets = map[string]int{"medium": 5000}
	input.EffortEnabled = true
	input.Capabilities = domain.Capabilities{Vision: domain.TriSupported, Reasoning: domain.ReasoningCapabilities{
		Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"low", "high"}, SupportsOff: domain.TriSupported, SupportsBudget: domain.TriUnsupported,
	}}
	input.Strip = []string{"metadata.remove", "obsolete"}
	upstream := createTestUpstream(t, st1, input)
	policy := createTestPolicy(t, st1, "cached policy", domain.PolicyUpstreamBindingInput{UpstreamID: upstream.ID, Enabled: true, Weight: 17})
	config := &domain.StrategyConfig{MaxAttempts: 0, RetryOn: domain.DefaultRetryConditions()}
	updatedPolicy, err := st1.UpdatePolicy(ctx, policy.ID, domain.PolicyInput{Name: policy.Name, Enabled: true, Mode: domain.OrderRandom, Config: config,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: upstream.ID, Enabled: true, Weight: 17}}})
	if err != nil {
		t.Fatal(err)
	}
	policy = updatedPolicy
	downstream := createTestDownstream(t, st1, "cached.public", policy.ID)
	// Valid-looking snapshots under every older route key must be ignored.
	backend.put("msr:v2:routes", []byte(`[{"downstream":{"name":"wrong"},"groups":[]}]`))
	backend.put("msr:v3:routes", []byte(`[{"downstream":{"name":"also-wrong"},"policy":{"upstreams":[]}}]`))
	backend.put("msr:v4:routes", []byte(`[{"downstream":{"name":"legacy-wrong"},"policy":{"policy":{"mode":"custom","custom":{"order":"random"}}}}]`))
	backend.put("msr:v5:routes", []byte(`[{"downstream":{"name":"v5-wrong"},"policy":{"upstreams":[{"upstream":{"capabilities":{"vision":"unsupported"}}}]}}]`))
	backend.put("msr:v6:routes", []byte(`[{"downstream":{"name":"v6-wrong"},"policy":{"upstreams":[]}}]`))

	route, err := st2.Route(ctx, downstream.Name)
	if err != nil || route.Downstream.ID != downstream.ID || route.Policy.Policy.ID != policy.ID || len(route.Policy.Upstreams) != 1 ||
		route.Policy.Upstreams[0].Weight != 17 || route.Policy.Policy.Mode != domain.OrderRandom || !reflect.DeepEqual(route.Policy.Policy.Config, config) {
		t.Fatalf("initial v6 route = %+v, %v", route, err)
	}
	got := route.Policy.Upstreams[0].Upstream
	if got.APIKey != "route-cache-secret" || got.Headers["X-Team"] != "relay" || !reflect.DeepEqual(got.Logo, input.Logo) ||
		!reflect.DeepEqual(got.Routing, input.Routing) ||
		!reflect.DeepEqual(got.Defaults, input.Defaults) || !reflect.DeepEqual(got.Overrides, input.Overrides) ||
		!reflect.DeepEqual(got.Efforts, input.Efforts) || got.EffortFormat != input.EffortFormat || got.EffortIn != input.EffortIn ||
		got.EffortOff != input.EffortOff || !reflect.DeepEqual(got.EffortBudgets, input.EffortBudgets) || !got.EffortEnabled ||
		!reflect.DeepEqual(got.Capabilities, input.Capabilities) || !reflect.DeepEqual(got.Strip, input.Strip) {
		t.Fatalf("private v6 route lost secret or parameters: %+v", got)
	}
	raw, ok := backend.value(store.RoutesCacheKey)
	if !ok || !bytes.Contains(raw, []byte("route-cache-secret")) || !bytes.Contains(raw, []byte(`"api_key"`)) ||
		!bytes.Contains(raw, []byte(`"logo":{"kind":"custom","data":"`+input.Logo.Data+`","mime":"image/webp"}`)) ||
		!bytes.Contains(raw, []byte("9007199254740993")) || !bytes.Contains(raw, []byte(`"policy"`)) ||
		!bytes.Contains(raw, []byte(`"efforts":[{"name":"low","value":"medium"}]`)) || !bytes.Contains(raw, []byte(`"effort_enabled":true`)) ||
		!bytes.Contains(raw, []byte(`"effort_budgets":{"medium":5000}`)) ||
		!bytes.Contains(raw, []byte(`"capabilities":{"vision":"supported","reasoning":{"support":"supported","levels_known":true,"levels":["low","high"],"supports_off":"supported","supports_budget":"unsupported"}}`)) ||
		!bytes.Contains(raw, []byte(`"weight":17`)) || !bytes.Contains(raw, []byte(`"quality_tier":"gold"`)) ||
		!bytes.Contains(raw, []byte(`"mode":"random"`)) || !bytes.Contains(raw, []byte(`"config":{"max_attempts":0`)) ||
		bytes.Contains(raw, []byte(`"custom":`)) || bytes.Contains(raw, []byte(`"order":`)) ||
		bytes.Contains(raw, []byte(`"groups"`)) || bytes.Contains(raw, []byte(`"group_id"`)) {
		t.Fatalf("single private v6 route snapshot = %s, present=%v", raw, ok)
	}
	if backend.keyCount() != 6 {
		t.Fatalf("cache keys = %d, want untouched v2/v3/v4/v5/v6 plus one v7", backend.keyCount())
	}
	if old, ok := backend.value("msr:v2:routes"); !ok || !bytes.Contains(old, []byte("wrong")) {
		t.Fatal("v6 route read unexpectedly consumed or invalidated v2")
	}
	if old, ok := backend.value("msr:v5:routes"); !ok || !bytes.Contains(old, []byte("v5-wrong")) {
		t.Fatal("v6 route read unexpectedly consumed or invalidated v5")
	}
	_, sets, _ := backend.counts()
	if sets != 1 {
		t.Fatalf("cache Set calls = %d, want 1", sets)
	}

	cached, err := st1.Route(ctx, downstream.Name)
	if err != nil || !reflect.DeepEqual(cached, route) {
		t.Fatalf("cached v6 route = %+v, %v; want %+v", cached, err, route)
	}
	gets, sets, _ := backend.counts()
	if gets != 3 || sets != 1 {
		t.Fatalf("v6 cache hit counters: gets=%d sets=%d, want initial/recheck/hit gets=3 sets=1", gets, sets)
	}
	if cached.Policy.Upstreams[0].Weight != 17 || cached.Policy.Upstreams[0].Upstream.APIKey != "route-cache-secret" ||
		!reflect.DeepEqual(cached.Policy.Upstreams[0].Upstream.Routing, input.Routing) ||
		!reflect.DeepEqual(cached.Policy.Upstreams[0].Upstream.Defaults, input.Defaults) ||
		!reflect.DeepEqual(cached.Policy.Upstreams[0].Upstream.Efforts, input.Efforts) ||
		!reflect.DeepEqual(cached.Policy.Upstreams[0].Upstream.EffortBudgets, input.EffortBudgets) ||
		!reflect.DeepEqual(cached.Policy.Upstreams[0].Upstream.Capabilities, input.Capabilities) ||
		cached.Policy.Upstreams[0].Upstream.EffortFormat != input.EffortFormat || !cached.Policy.Upstreams[0].Upstream.EffortEnabled {
		t.Fatalf("v6 cache hit lost secret or JSON numbers: %+v", cached)
	}
}

func TestPolicyAndDownstreamWritesInvalidateV6AcrossStores(t *testing.T) {
	ctx := context.Background()
	backend := newRouteCacheBackend()
	st1 := testStore(t, cache.New(backend, time.Minute))
	st2 := testenv.Open(t, cache.New(backend, time.Minute))
	firstInput := testUpstreamInput("first", domain.OpenAIChat)
	firstInput.APIKey = stringPointer("retained-secret")
	firstInput.Logo = domain.Logo{Kind: domain.LogoBuiltin, Vendor: "openai"}
	firstInput.Defaults = map[string]any{"version": json.Number("1")}
	first := createTestUpstream(t, st1, firstInput)
	second := createTestUpstream(t, st1, testUpstreamInput("second", domain.OpenAIResponses))
	mainPolicy := createTestPolicy(t, st1, "main policy", domain.PolicyUpstreamBindingInput{UpstreamID: first.ID, Enabled: true})
	otherPolicy := createTestPolicy(t, st1, "other policy", domain.PolicyUpstreamBindingInput{UpstreamID: second.ID, Enabled: true})
	downstream := createTestDownstream(t, st1, "invalidated.public", mainPolicy.ID)
	if _, err := st2.Route(ctx, downstream.Name); err != nil {
		t.Fatal(err)
	}

	updatedInput := testUpstreamInput("first updated", domain.OpenAIResponses)
	updatedInput.BaseURL = "https://updated.example"
	updatedInput.NativeModel = "updated-native"
	updatedInput.Logo = domain.Logo{Kind: domain.LogoBuiltin, Vendor: "kimi"}
	updatedInput.Defaults = map[string]any{"version": json.Number("2"), "big": json.Number("9007199254740993")}
	updatedInput.Overrides = map[string]any{"top_p": json.Number("0.4")}
	updatedInput.Capabilities = domain.Capabilities{Vision: domain.TriUnsupported, Reasoning: domain.ReasoningCapabilities{
		Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"medium"}, SupportsOff: domain.TriSupported, SupportsBudget: domain.TriUnknown,
	}}
	updatedInput.Strip = []string{"new.strip"}
	updatedInput.Enabled = false
	updatedInput.APIKey = stringPointer("replacement-secret")
	if _, err := st1.UpdateUpstream(ctx, first.ID, updatedInput); err != nil {
		t.Fatal(err)
	}
	requireRouteCacheMiss(t, backend)
	route, err := st2.Route(ctx, downstream.Name)
	if err != nil || len(route.Policy.Upstreams) != 1 {
		t.Fatalf("route after upstream update = %+v, %v", route, err)
	}
	updated := route.Policy.Upstreams[0].Upstream
	if updated.APIKey != "replacement-secret" || updated.BaseURL != "https://updated.example" || updated.Enabled ||
		updated.Logo != updatedInput.Logo || !reflect.DeepEqual(updated.Defaults, updatedInput.Defaults) || !reflect.DeepEqual(updated.Overrides, updatedInput.Overrides) ||
		!reflect.DeepEqual(updated.Capabilities, updatedInput.Capabilities) {
		t.Fatalf("second Store saw stale upstream: %+v", updated)
	}

	toggled, err := st1.SetUpstreamEnabled(ctx, first.ID, true)
	if err != nil || !toggled.Enabled || toggled.APIKey != "replacement-secret" || toggled.Logo != updatedInput.Logo {
		t.Fatalf("enabled-only update = %+v, %v", toggled, err)
	}
	requireRouteCacheMiss(t, backend)
	route, err = st2.Route(ctx, downstream.Name)
	if err != nil || len(route.Policy.Upstreams) != 1 || !route.Policy.Upstreams[0].Upstream.Enabled ||
		route.Policy.Upstreams[0].Upstream.APIKey != "replacement-secret" || route.Policy.Upstreams[0].Upstream.Logo != updatedInput.Logo {
		t.Fatalf("route after enabled-only update = %+v, %v", route, err)
	}

	newOrder := []domain.PolicyUpstreamBindingInput{{UpstreamID: second.ID, Enabled: false}, {UpstreamID: first.ID, Enabled: true}}
	if _, err := st1.UpdatePolicy(ctx, mainPolicy.ID, domain.PolicyInput{Name: "main policy", Enabled: true,
		Mode: domain.OrderRoundRobin, Upstreams: newOrder}); err != nil {
		t.Fatal(err)
	}
	requireRouteCacheMiss(t, backend)
	route, err = st2.Route(ctx, downstream.Name)
	if err != nil || route.Policy.Policy.Mode != domain.OrderRoundRobin || len(route.Policy.Upstreams) != 2 ||
		route.Policy.Upstreams[0].Upstream.ID != second.ID || route.Policy.Upstreams[0].Position != 0 || route.Policy.Upstreams[0].Enabled ||
		route.Policy.Upstreams[1].Upstream.ID != first.ID || route.Policy.Upstreams[1].Position != 1 || !route.Policy.Upstreams[1].Enabled {
		t.Fatalf("second Store saw stale aggregate: %+v, %v", route, err)
	}

	if _, err := st1.UpdateDownstream(ctx, downstream.ID, downstream.Name, downstream.Note, false, mainPolicy.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st1.UpdatePolicy(ctx, mainPolicy.ID, domain.PolicyInput{Name: "main updated", Note: "indirect note", Enabled: false,
		Mode: domain.OrderFailover, Upstreams: newOrder}); err != nil {
		t.Fatal(err)
	}
	requireRouteCacheMiss(t, backend)
	route, err = st2.Route(ctx, downstream.Name)
	if err != nil || route.Policy.Policy.Name != "main updated" || route.Policy.Policy.Note != "indirect note" || route.Policy.Policy.Enabled {
		t.Fatalf("route after policy body update = %+v, %v", route, err)
	}

	if _, err := st1.UpdateDownstream(ctx, downstream.ID, "renamed.public", "renamed note", false, otherPolicy.ID); err != nil {
		t.Fatal(err)
	}
	requireRouteCacheMiss(t, backend)
	_, err = st2.Route(ctx, downstream.Name)
	requireStoreError(t, err, "not_found", "")
	route, err = st2.Route(ctx, "renamed.public")
	if err != nil || route.Downstream.PolicyID != otherPolicy.ID || route.Policy.Policy.ID != otherPolicy.ID || route.Downstream.Enabled {
		t.Fatalf("route after downstream policy update = %+v, %v", route, err)
	}
	if _, ok := backend.value(store.RoutesCacheKey); !ok {
		t.Fatal("resolved route did not repopulate v6")
	}
}

func TestRouteCacheRefillAndCommittedInvalidateAreSerialized(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	base := newRouteCacheBackend()
	backend := &pausedRouteCacheBackend{routeCacheBackend: base, setStarted: make(chan struct{}), allowSet: make(chan struct{})}
	var releaseOnce sync.Once
	releaseSet := func() { releaseOnce.Do(func() { close(backend.allowSet) }) }
	t.Cleanup(releaseSet)

	reader := testStore(t, cache.New(backend, time.Minute))
	writer := testenv.Open(t, cache.New(backend, time.Minute))
	upstream := createTestUpstream(t, writer, testUpstreamInput("race upstream", domain.OpenAIChat))
	policy := createTestPolicy(t, writer, "before", domain.PolicyUpstreamBindingInput{UpstreamID: upstream.ID, Enabled: true})
	downstream := createTestDownstream(t, writer, "race.public", policy.ID)

	type routeResult struct {
		route domain.Route
		err   error
	}
	readerDone := make(chan routeResult, 1)
	go func() {
		route, err := reader.Route(ctx, downstream.Name)
		readerDone <- routeResult{route: route, err: err}
	}()
	select {
	case <-backend.setStarted:
	case result := <-readerDone:
		t.Fatalf("reader finished before its first cache SET: %+v, %v", result.route, result.err)
	case <-ctx.Done():
		t.Fatalf("reader did not reach cache SET: %v", ctx.Err())
	}

	writerDone := make(chan error, 1)
	go func() {
		_, err := writer.UpdatePolicy(ctx, policy.ID, domain.PolicyInput{Name: "after", Enabled: true,
			Mode: domain.OrderFailover, Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: upstream.ID, Enabled: true}}})
		writerDone <- err
	}()

	// The committed row is authoritative evidence that the writer has passed its
	// configuration COMMIT. Under the fix it must then wait for the reader's lock;
	// accepting an already-finished writer also makes this test expose the old race.
	writerReturned := false
	var writerErr error
	for {
		select {
		case writerErr = <-writerDone:
			writerReturned = true
			if writerErr != nil {
				releaseSet()
				t.Fatalf("writer failed: %v", writerErr)
			}
		default:
		}

		var committed bool
		if err := writer.Pool().QueryRow(ctx, `SELECT name = 'after' FROM policies WHERE id = $1`, policy.ID).Scan(&committed); err != nil {
			releaseSet()
			t.Fatalf("query committed policy: %v", err)
		}
		waitingForLock := false
		if committed && !writerReturned {
			if err := writer.Pool().QueryRow(ctx, `SELECT EXISTS (
				SELECT 1 FROM pg_stat_activity
				WHERE datname = current_database() AND pid <> pg_backend_pid()
					AND wait_event_type = 'Lock' AND query LIKE '%pg_advisory_lock%'
			)`).Scan(&waitingForLock); err != nil {
				releaseSet()
				t.Fatalf("query route cache lock waiter: %v", err)
			}
		}
		if committed && (writerReturned || waitingForLock) {
			break
		}
		select {
		case <-ctx.Done():
			releaseSet()
			t.Fatalf("writer did not commit and reach invalidation: %v", ctx.Err())
		default:
			runtime.Gosched()
		}
	}

	// Let the old reader SET complete only after the writer committed. The
	// writer's locked DEL must now run after that SET, never the other way around.
	releaseSet()
	result := <-readerDone
	if result.err != nil || result.route.Policy.Policy.Name != "before" {
		t.Fatalf("paused reader = %+v, %v; want its pre-write snapshot", result.route, result.err)
	}
	if !writerReturned {
		select {
		case writerErr = <-writerDone:
		case <-ctx.Done():
			t.Fatalf("writer did not finish invalidation: %v", ctx.Err())
		}
	}
	if writerErr != nil {
		t.Fatalf("writer invalidation failed: %v", writerErr)
	}
	requireRouteCacheMiss(t, base)

	route, err := reader.Route(ctx, downstream.Name)
	if err != nil || route.Policy.Policy.Name != "after" {
		t.Fatalf("route after committed write = %+v, %v; want new configuration", route, err)
	}
}

func TestV6RouteCacheFailuresAndCorruptionFallBackToPostgres(t *testing.T) {
	ctx := context.Background()
	backend := newRouteCacheBackend()
	backend.fail(errors.New("get failed"), errors.New("set failed"), errors.New("delete failed"))
	st := testStore(t, cache.New(backend, time.Minute))
	upstream := createTestUpstream(t, st, testUpstreamInput("degraded", domain.OpenAIChat))
	policy := createTestPolicy(t, st, "degraded policy", domain.PolicyUpstreamBindingInput{UpstreamID: upstream.ID, Enabled: true})
	downstream := createTestDownstream(t, st, "degraded.public", policy.ID)
	route, err := st.Route(ctx, downstream.Name)
	if err != nil || route.Downstream.ID != downstream.ID || route.Policy.Policy.ID != policy.ID || len(route.Policy.Upstreams) != 1 {
		t.Fatalf("cache failures escaped route read: %+v, %v", route, err)
	}

	backend.fail(nil, nil, nil)
	backend.put(store.RoutesCacheKey, []byte("corrupt"))
	route, err = st.Route(ctx, downstream.Name)
	if err != nil || route.Downstream.ID != downstream.ID || route.Policy.Policy.ID != policy.ID {
		t.Fatalf("corrupt v6 cache did not fall back to PG: %+v, %v", route, err)
	}
	raw, ok := backend.value(store.RoutesCacheKey)
	if !ok || !json.Valid(raw) {
		t.Fatalf("corrupt v6 cache was not replaced: %q, present=%v", raw, ok)
	}
}

func TestRealRedisV6RouteSnapshotRetainsPrivateConfig(t *testing.T) {
	backend := testenv.RedisRequired(t)
	ctx := context.Background()
	if err := backend.Del(ctx, store.RoutesCacheKey); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = backend.Del(context.Background(), store.RoutesCacheKey) })
	st := testStore(t, cache.New(backend, time.Minute))
	input := testUpstreamInput("redis upstream", domain.OpenAIChat)
	input.APIKey = stringPointer("redis-private-secret")
	input.Logo = domain.Logo{Kind: domain.LogoBuiltin, Vendor: "deepseek"}
	input.Routing = domain.UpstreamRouting{Region: "ap-southeast", Tags: map[string]string{"quality_tier": "declared"},
		Pricing: selection.Pricing{Currency: "USD", OutputMicrosPerMillion: 42}}
	input.Defaults = map[string]any{"integer": json.Number("9007199254740993")}
	input.Overrides = map[string]any{"enabled": true}
	input.Efforts = []domain.EffortEntry{{Name: "high", Value: "max"}}
	input.EffortFormat = "openai_chat"
	input.EffortBudgets = map[string]int{"max": 30000}
	input.EffortEnabled = true
	input.Capabilities = domain.Capabilities{Vision: domain.TriUnsupported, Reasoning: domain.ReasoningCapabilities{
		Support: domain.TriSupported, LevelsKnown: true, Levels: []string{"low", "max"}, SupportsOff: domain.TriSupported, SupportsBudget: domain.TriSupported,
	}}
	input.Strip = []string{"private.path"}
	upstream := createTestUpstream(t, st, input)
	policy := createTestPolicy(t, st, "redis policy", domain.PolicyUpstreamBindingInput{UpstreamID: upstream.ID, Enabled: true, Weight: 13})
	config := &domain.StrategyConfig{MaxAttempts: 1, RetryOn: []domain.RetryCondition{}}
	updatedPolicy, err := st.UpdatePolicy(ctx, policy.ID, domain.PolicyInput{Name: policy.Name, Enabled: true, Mode: domain.OrderWeightedRandom, Config: config,
		Upstreams: []domain.PolicyUpstreamBindingInput{{UpstreamID: upstream.ID, Enabled: true, Weight: 13}}})
	if err != nil {
		t.Fatal(err)
	}
	policy = updatedPolicy
	downstream := createTestDownstream(t, st, "redis.public", policy.ID)
	first, err := st.Route(ctx, downstream.Name)
	if err != nil || first.Policy.Policy.ID != policy.ID || len(first.Policy.Upstreams) != 1 ||
		first.Policy.Policy.Mode != domain.OrderWeightedRandom || !reflect.DeepEqual(first.Policy.Policy.Config, config) {
		t.Fatalf("initial real Redis route = %+v, %v", first, err)
	}
	second, err := st.Route(ctx, downstream.Name)
	if err != nil || !reflect.DeepEqual(second, first) || second.Policy.Upstreams[0].Weight != 13 ||
		second.Policy.Upstreams[0].Upstream.APIKey != "redis-private-secret" ||
		!reflect.DeepEqual(second.Policy.Upstreams[0].Upstream.Routing, input.Routing) ||
		second.Policy.Upstreams[0].Upstream.Logo != input.Logo || !reflect.DeepEqual(second.Policy.Upstreams[0].Upstream.Defaults, input.Defaults) ||
		!reflect.DeepEqual(second.Policy.Upstreams[0].Upstream.Efforts, input.Efforts) ||
		!reflect.DeepEqual(second.Policy.Upstreams[0].Upstream.EffortBudgets, input.EffortBudgets) || !second.Policy.Upstreams[0].Upstream.EffortEnabled ||
		!reflect.DeepEqual(second.Policy.Upstreams[0].Upstream.Capabilities, input.Capabilities) {
		t.Fatalf("real Redis v6 route hit = %+v, %v", second, err)
	}
	raw, err := backend.Get(ctx, store.RoutesCacheKey)
	if err != nil || !bytes.Contains(raw, []byte("redis-private-secret")) || !bytes.Contains(raw, []byte("9007199254740993")) ||
		!bytes.Contains(raw, []byte(`"logo":{"kind":"builtin","vendor":"deepseek"}`)) ||
		!bytes.Contains(raw, []byte(`"capabilities":{"vision":"unsupported","reasoning":{"support":"supported","levels_known":true,"levels":["low","max"],"supports_off":"supported","supports_budget":"supported"}}`)) ||
		!bytes.Contains(raw, []byte(`"weight":13`)) || !bytes.Contains(raw, []byte(`"quality_tier":"declared"`)) ||
		!bytes.Contains(raw, []byte(`"mode":"weighted_random"`)) || !bytes.Contains(raw, []byte(`"config":{"max_attempts":1`)) ||
		bytes.Contains(raw, []byte(`"custom":`)) || bytes.Contains(raw, []byte(`"order":`)) || bytes.Contains(raw, []byte(`"groups"`)) {
		t.Fatalf("real Redis private v6 snapshot = %s, %v", raw, err)
	}
}
