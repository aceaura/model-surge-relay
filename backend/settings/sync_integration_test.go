package settings_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/settings"
)

func syncSeed(gatewayKey string) settings.Settings {
	return settings.Settings{
		GatewayKey:            gatewayKey,
		CooldownThreshold:     3,
		CooldownDuration:      30 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		StreamIdleTimeout:     settings.DefaultStreamIdleTimeout,
		LogRetentionDays:      7,
	}
}

func TestMultiInstanceSettingsSyncWithinThreeSeconds(t *testing.T) {
	st := testenv.Store(t)
	repo := settings.NewRepo(st.Pool())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	instanceA, err := settings.Load(ctx, repo, syncSeed("gateway-secret-a"), "mgmt-secret")
	if err != nil {
		t.Fatal(err)
	}
	poolB, err := pgxpool.New(ctx, testenv.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer poolB.Close()
	instanceB, err := settings.Load(ctx, settings.NewRepo(poolB), syncSeed("gateway-secret-b"), "mgmt-secret")
	if err != nil {
		t.Fatal(err)
	}

	go instanceB.StartSync(ctx, 50*time.Millisecond)

	inA := instanceA.Current().Input()
	inA.StreamIdleTimeoutSeconds = 45
	inA.CooldownDurationSeconds = 77
	appliedA, err := instanceA.Apply(ctx, inA)
	if err != nil {
		t.Fatalf("instance A Apply: %v", err)
	}
	start := time.Now()
	for {
		got := instanceB.Current()
		if got.Input() == appliedA.Input() && got.UpdatedAt.Equal(appliedA.UpdatedAt) {
			elapsed := time.Since(start)
			t.Logf("instance B observed A settings after %s", elapsed)
			if elapsed > 3*time.Second {
				t.Fatalf("sync took %s, want <= 3s", elapsed)
			}
			break
		}
		if time.Since(start) > 3*time.Second {
			t.Fatalf("instance B did not sync within 3s: got %+v want %+v", got, appliedA)
		}
		time.Sleep(20 * time.Millisecond)
	}

	inB := instanceB.Current().Input()
	inB.StreamIdleTimeoutSeconds = 90
	appliedB, err := instanceB.Apply(ctx, inB)
	if err != nil {
		t.Fatalf("instance B Apply: %v", err)
	}
	if err := instanceA.SyncOnce(ctx); err != nil {
		t.Fatalf("instance A SyncOnce: %v", err)
	}
	if got := instanceA.Current(); got.Input() != appliedB.Input() || !got.UpdatedAt.Equal(appliedB.UpdatedAt) {
		t.Fatalf("instance A SyncOnce mismatch: %+v want %+v", got, appliedB)
	}

	poolB.Close()
	if err := instanceB.SyncOnce(ctx); err == nil {
		t.Fatal("SyncOnce with closed pool must return error")
	}
	if got := instanceB.Current(); got.Input() != appliedB.Input() {
		t.Fatalf("SyncOnce error clobbered last known snapshot: %+v want %+v", got, appliedB)
	}
}
