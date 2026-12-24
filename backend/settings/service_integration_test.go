package settings_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/settings"
)

func seed(gatewayKey string) settings.Settings {
	return settings.Settings{
		GatewayKey:            gatewayKey,
		CooldownThreshold:     3,
		CooldownDuration:      time.Minute,
		ResponseHeaderTimeout: time.Minute,
		LogRetentionDays:      7,
	}
}

func resetSettings(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `TRUNCATE system_settings`); err != nil {
		t.Fatal(err)
	}
}

func TestLoadSeedsOnlyAbsentRowAndApplyPersists(t *testing.T) {
	st := testenv.Open(t)
	resetSettings(t, st.Pool())
	repo := settings.NewRepo(st.Pool())
	ctx := context.Background()

	service, err := settings.Load(ctx, repo, seed("first-secret"), "management-secret")
	if err != nil {
		t.Fatal(err)
	}
	if got := service.Current(); got.GatewayKey != "first-secret" || got.UpdatedAt.IsZero() {
		t.Fatalf("first load = %+v", got)
	}
	secondSeed := seed("changed-env-secret")
	secondSeed.CooldownThreshold = 99
	reloaded, err := settings.Load(ctx, repo, secondSeed, "management-secret")
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Current(); got.GatewayKey != "first-secret" || got.CooldownThreshold != 3 {
		t.Fatalf("second load used env instead of DB: %+v", got)
	}

	in := service.Current().Input()
	in.GatewayKey = "applied-secret"
	in.CooldownThreshold = 8
	in.CooldownDurationSeconds = 120
	in.ResponseHeaderTimeoutSeconds = 30
	in.LogRetentionDays = 14
	in.CaptureBodies = true
	applied, err := service.Apply(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if applied.UpdatedAt.IsZero() || service.Current().Input() != in {
		t.Fatalf("applied snapshot = %+v, current = %+v", applied, service.Current())
	}
	stored, err := repo.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Input() != in || !stored.UpdatedAt.Equal(applied.UpdatedAt) {
		t.Fatalf("stored settings = %+v, applied = %+v", stored, applied)
	}
}

func TestApplyRestoresSnapshotWhenDatabaseFails(t *testing.T) {
	st := testenv.Open(t)
	resetSettings(t, st.Pool())
	pool, err := pgxpool.New(context.Background(), testenv.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	service, err := settings.Load(context.Background(), settings.NewRepo(pool), seed("before-failure"), "management-secret")
	if err != nil {
		t.Fatal(err)
	}
	previous := service.Current()
	pool.Close()
	in := previous.Input()
	in.GatewayKey = "after-failure"
	if _, err := service.Apply(context.Background(), in); err == nil {
		t.Fatal("Apply succeeded with a closed pool")
	}
	if got := service.Current(); got.Input() != previous.Input() || !got.UpdatedAt.Equal(previous.UpdatedAt) {
		t.Fatalf("snapshot after rollback = %+v, want %+v", got, previous)
	}
}

func TestConcurrentApplyIsSerializedAndMatchesDatabase(t *testing.T) {
	st := testenv.Open(t)
	resetSettings(t, st.Pool())
	repo := settings.NewRepo(st.Pool())
	ctx := context.Background()
	service, err := settings.Load(ctx, repo, seed("initial-secret"), "management-secret")
	if err != nil {
		t.Fatal(err)
	}

	const writers = 16
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			in := seed(fmt.Sprintf("secret-%02d", index)).Input()
			in.CooldownThreshold = index + 1
			in.CooldownDurationSeconds = index + 1
			in.ResponseHeaderTimeoutSeconds = index + 1
			in.LogRetentionDays = index + 1
			in.CaptureBodies = index%2 == 0
			_, err := service.Apply(ctx, in)
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent Apply: %v", err)
		}
	}
	stored, err := repo.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	current := service.Current()
	if current.Input() != stored.Input() || !current.UpdatedAt.Equal(stored.UpdatedAt) {
		t.Fatalf("final snapshot = %+v, stored = %+v", current, stored)
	}
}
