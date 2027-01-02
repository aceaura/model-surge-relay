// Command server runs the self-contained ModelSurge Relay gateway.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/aceaura/model-surge-relay/backend/adminapi"
	"github.com/aceaura/model-surge-relay/backend/affinitypin"
	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/chat"
	"github.com/aceaura/model-surge-relay/backend/compatcheck"
	"github.com/aceaura/model-surge-relay/backend/config"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/httpapi"
	"github.com/aceaura/model-surge-relay/backend/metrics"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/ratelimit"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	"github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/settings"
	"github.com/aceaura/model-surge-relay/backend/store"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

func main() {
	ring := svclog.NewRing(svclog.DefaultCapacity)
	log := slog.New(svclog.Tee(slog.NewJSONHandler(os.Stdout, nil), ring))
	slog.SetDefault(log)
	if err := runWithRing(log, ring); err != nil {
		log.Error("server exited", "error", err)
		os.Exit(1)
	}
}

func runWithRing(log *slog.Logger, ring *svclog.Ring) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var redisBackend cache.Backend
	if cfg.RedisAddr != "" {
		redisBackend = cache.NewRedisWithOptions(cfg.RedisAddr, cfg.RedisPassword, cfg.RedisDB)
		defer cache.Close(redisBackend)
	}
	configurationCache := cache.New(redisBackend, cfg.CacheTTL)
	st, err := store.Open(ctx, cfg.PGDSN, configurationCache)
	if err != nil {
		return err
	}
	defer st.Close()
	settingsService, err := settings.Load(ctx, settings.NewRepo(st.Pool()), settings.Settings{
		GatewayKey: cfg.GatewayKey, CooldownThreshold: cfg.CooldownThreshold,
		CooldownDuration: cfg.CooldownDuration, ResponseHeaderTimeout: cfg.ResponseHeaderTimeout,
		StreamIdleTimeout: settings.DefaultStreamIdleTimeout, LogRetentionDays: 7, CaptureBodies: false,
		UpstreamAutoCheck: true, UpstreamCheckTimeout: settings.DefaultUpstreamCheckTimeout,
	}, cfg.AdminKey)
	if err != nil {
		return err
	}
	go settingsService.StartSync(ctx, 3*time.Second)
	scanMixedProtocolPolicies(ctx, st, ring)
	states := runtime.New(st, func() (int, time.Duration) {
		current := settingsService.Current()
		return current.CooldownThreshold, current.CooldownDuration
	})
	logging := httpapi.SlogLogger{Log: log}
	logRepo := reqlog.NewRepo(st.Pool())
	logWriter := reqlog.NewWriter(logRepo, log, reqlog.WriterOptions{})
	go logWriter.Run(context.Background())
	janitor := reqlog.NewJanitor(logRepo, log, func() int { return settingsService.Current().LogRetentionDays }, reqlog.JanitorOptions{})
	go janitor.Run(ctx)
	affinityPins := affinitypin.New(redisBackend)
	dataPlane := &gateway.Server{
		Store: st, Runtime: states, Client: proxy.NewClient(func() time.Duration {
			return settingsService.Current().ResponseHeaderTimeout
		}), Settings: settingsService, Logs: logWriter, Logger: logging,
		RateLimiter: ratelimit.New(redisBackend), AffinityPins: affinityPins, DebugSink: ring,
	}
	chatService := chat.New(st.Pool(), st, dataPlane)
	management := &adminapi.Server{Store: st, Runtime: states, AdminKey: cfg.AdminKey,
		Settings: settingsService, Config: &cfg, Logs: logRepo, ServiceLogs: ring, Chat: chatService, LogWriter: logWriter,
		AffinityPins: affinityPins, ProbeRunner: compatcheck.NewRunner(st, ring)}
	api := &httpapi.Server{Gateway: dataPlane.Handler(), Admin: httpapi.RequestLogger(log, management.Handler()), Store: st, Cache: configurationCache, ConfigurationReady: true,
		Metrics: metrics.New(st.Pool(), states, logWriter, time.Now())}
	adminServer := &http.Server{Addr: cfg.AdminListen, Handler: api.AdminHandler(), ReadHeaderTimeout: 10 * time.Second, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelError)}
	gatewayServer := &http.Server{Addr: cfg.GatewayListen, Handler: api.GatewayHandler(), ReadHeaderTimeout: 10 * time.Second, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelError)}
	errCh := make(chan error, 2)
	listen := func(plane string, server *http.Server) {
		go func() {
			log.Info("listening", "plane", plane, "addr", server.Addr)
			if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- errors.New(plane + " http server failed")
			}
		}()
	}
	listen("admin", adminServer)
	listen("gateway", gatewayServer)
	shutdown := func() error {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		httpErr := errors.Join(adminServer.Shutdown(shutdownCtx), gatewayServer.Shutdown(shutdownCtx))
		// After HTTP drains, stop window ticker and flush remaining window deltas
		// while st.pool is still open (st.Close runs via defer on run() return).
		states.Close()
		return errors.Join(httpErr, logWriter.Close(shutdownCtx))
	}
	select {
	case err := <-errCh:
		return errors.Join(err, shutdown())
	case <-ctx.Done():
		log.Info("shutting down")
		return shutdown()
	}
}

func scanMixedProtocolPolicies(ctx context.Context, st *store.Store, ring *svclog.Ring) {
	if st == nil || ring == nil {
		return
	}
	scanCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	mixed, err := st.ListMixedProtocolPolicies(scanCtx)
	if err != nil {
		ring.Push(svclog.LevelWarn, "policy", "failed to scan legacy mixed-protocol policies")
		return
	}
	clean := func(v string) string {
		v = strings.ReplaceAll(v, "\n", " ")
		return strings.ReplaceAll(v, "\r", " ")
	}
	for _, item := range mixed {
		ring.Push(svclog.LevelWarn, "policy", "legacy mixed-protocol policy preserved without destructive change policy_id="+clean(item.ID)+
			" name="+clean(item.Name)+" protocols="+strings.Join(item.Protocols, ",")+
			"; routing only selects matching native members and next save must converge to one protocol")
	}
}
