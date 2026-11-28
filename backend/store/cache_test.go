package store_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	runtimepkg "github.com/aceaura/model-surge-relay/backend/runtime"
)

type sharedBackend struct {
	mu     sync.Mutex
	values map[string][]byte
	getErr error
	setErr error
	delErr error
}

func newSharedBackend() *sharedBackend { return &sharedBackend{values: make(map[string][]byte)} }
func (b *sharedBackend) Get(_ context.Context, key string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.getErr != nil {
		return nil, b.getErr
	}
	return append([]byte(nil), b.values[key]...), nil
}
func (b *sharedBackend) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.setErr != nil {
		return b.setErr
	}
	b.values[key] = append([]byte(nil), value...)
	return nil
}
func (b *sharedBackend) Del(_ context.Context, key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.delErr != nil {
		return b.delErr
	}
	delete(b.values, key)
	return nil
}
func (b *sharedBackend) Ready(context.Context) bool { return b.getErr == nil }

func TestCachePrivateRouteAndTwoStoreInvalidation(t *testing.T) {
	ctx := context.Background()
	backend := newSharedBackend()
	c1, c2 := cache.New(backend, time.Minute), cache.New(backend, time.Minute)
	st1 := testenv.Store(t, c1)
	st2 := testenv.Open(t, c2)
	group, err := st1.CreateGroup(ctx, "cached", "old", true)
	if err != nil {
		t.Fatal(err)
	}
	secret := "route-secret"
	members, err := st1.ReplaceMembers(ctx, group.ID, []domain.MemberInput{{Name: "one", Protocol: domain.OpenAIChat,
		BaseURL: "https://example.test", APIKey: &secret, NativeModel: "native", Headers: map[string]string{"X-Team": "relay"},
		Defaults:  map[string]any{"integer": json.Number("9007199254740993"), "nested": map[string]any{"default": true}},
		Overrides: map[string]any{"top_p": json.Number("0.8")}, Strip: []string{"metadata.remove", "obsolete"}, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	route, err := st2.Route(ctx, group.ID)
	if err != nil || len(route) != 1 || route[0].APIKey != secret || route[0].Headers["X-Team"] != "relay" {
		t.Fatalf("private route round trip failed: %+v, %v", route, err)
	}
	if !reflect.DeepEqual(route[0].Defaults, members[0].Defaults) || !reflect.DeepEqual(route[0].Overrides, members[0].Overrides) || !reflect.DeepEqual(route[0].Strip, members[0].Strip) {
		t.Fatalf("route lost member parameters: %+v", route[0])
	}
	cached, err := st2.Route(ctx, group.ID)
	if err != nil || len(cached) != 1 || !reflect.DeepEqual(cached[0].Defaults, members[0].Defaults) ||
		!reflect.DeepEqual(cached[0].Overrides, members[0].Overrides) || !reflect.DeepEqual(cached[0].Strip, members[0].Strip) {
		t.Fatalf("cache hit lost member parameters: %+v, %v", cached, err)
	}
	raw, _ := backend.Get(ctx, cache.RouteKey(group.ID))
	if !bytes.Contains(raw, []byte(secret)) || !bytes.Contains(raw, []byte(`"api_key"`)) {
		t.Fatal("private route DTO did not retain the upstream credential")
	}
	if _, err := st2.GetGroupByName(ctx, "cached"); err != nil {
		t.Fatal(err)
	}
	if _, err := st1.UpdateGroup(ctx, group.ID, "renamed", "new", false); err != nil {
		t.Fatal(err)
	}
	if _, err := st2.GetGroupByName(ctx, "cached"); err == nil {
		t.Fatal("old public name remained cached")
	}
	updated, err := st2.GetGroupByName(ctx, "renamed")
	if err != nil || updated.Note != "new" || updated.Enabled {
		t.Fatalf("second Store saw stale group: %+v, %v", updated, err)
	}

	newSecret := "new-route-secret"
	replacement := domain.MemberInput{ID: members[0].ID, Name: "one", Protocol: domain.OpenAIChat, BaseURL: "https://new.example.test",
		APIKey: &newSecret, NativeModel: "new-native", Headers: map[string]string{}, Defaults: map[string]any{"new": true},
		Overrides: map[string]any{"replacement": json.Number("2")}, Strip: []string{"new.strip"}, Enabled: true}
	if _, err := st1.ReplaceMembers(ctx, group.ID, []domain.MemberInput{replacement}); err != nil {
		t.Fatal(err)
	}
	route, err = st2.Route(ctx, group.ID)
	if err != nil || route[0].APIKey != newSecret || route[0].BaseURL != "https://new.example.test" ||
		!reflect.DeepEqual(route[0].Defaults, replacement.Defaults) || !reflect.DeepEqual(route[0].Overrides, replacement.Overrides) || !reflect.DeepEqual(route[0].Strip, replacement.Strip) {
		t.Fatalf("second Store saw stale route after member replacement: %+v, %v", route, err)
	}
	manager := runtimepkg.New(st1, 2, time.Minute)
	if err := manager.RecordFailure(ctx, members[0].ID, nil, true); err != nil {
		t.Fatal(err)
	}
	backend.mu.Lock()
	for key := range backend.values {
		if strings.Contains(strings.ToLower(key), "runtime") {
			backend.mu.Unlock()
			t.Fatalf("runtime cache key created: %s", key)
		}
	}
	backend.mu.Unlock()
	if err := st1.DeleteGroup(ctx, group.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st2.GetGroup(ctx, group.ID); err == nil {
		t.Fatal("deleted group remained cached")
	}
}

func TestCacheFailuresFallBackToPostgres(t *testing.T) {
	ctx := context.Background()
	backend := newSharedBackend()
	backend.getErr = errors.New("get failed")
	backend.setErr = errors.New("set failed")
	backend.delErr = errors.New("del failed")
	st := testenv.Store(t, cache.New(backend, time.Minute))
	group, err := st.CreateGroup(ctx, "degraded", "", true)
	if err != nil {
		t.Fatalf("cache delete failure escaped: %v", err)
	}
	if _, err := st.GetGroupByName(ctx, group.Name); err != nil {
		t.Fatalf("cache get failure escaped: %v", err)
	}
	if _, err := st.Route(ctx, group.ID); err != nil {
		t.Fatalf("cache set failure escaped: %v", err)
	}
	backend.getErr = nil
	backend.values[cache.GroupIDKey(group.ID)] = []byte("corrupt")
	got, err := st.GetGroup(ctx, group.ID)
	if err != nil || got.ID != group.ID {
		t.Fatalf("corrupt cache did not fall back to PG: %+v, %v", got, err)
	}
}

func TestRealRedisRouteAndRuntimeBypass(t *testing.T) {
	backend := testenv.RedisRequired(t)
	c := cache.New(backend, time.Minute)
	st := testenv.Store(t, c)
	ctx := context.Background()
	group, err := st.CreateGroup(ctx, "redis-route", "", true)
	if err != nil {
		t.Fatal(err)
	}
	secret := "redis-private-secret"
	members, err := st.ReplaceMembers(ctx, group.ID, []domain.MemberInput{{Name: "one", Protocol: domain.OpenAIChat,
		BaseURL: "https://example.test", APIKey: &secret, NativeModel: "native", Headers: map[string]string{}, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Route(ctx, group.ID); err != nil {
		t.Fatal(err)
	}
	raw, err := backend.Get(ctx, cache.RouteKey(group.ID))
	if err != nil || !bytes.Contains(raw, []byte(secret)) {
		t.Fatal("real Redis route DTO lost private key")
	}
	manager := runtimepkg.New(st, 2, time.Minute)
	if err := manager.RecordFailure(ctx, members[0].ID, nil, true); err != nil {
		t.Fatal(err)
	}
	states, err := manager.States(ctx)
	if err != nil || states[members[0].ID].ConsecutiveFailures != 1 {
		t.Fatalf("runtime did not use PG: %+v, %v", states, err)
	}
	for _, key := range []string{cache.GroupIDKey(group.ID), cache.GroupNameKey(group.Name), cache.RouteKey(group.ID)} {
		if strings.Contains(strings.ToLower(key), "runtime") {
			t.Fatal("runtime key unexpectedly defined")
		}
	}
}
