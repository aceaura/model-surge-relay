// Command server runs the self-contained ModelSurge Relay gateway.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/aceaura/model-surge-relay/backend/adminapi"
	"github.com/aceaura/model-surge-relay/backend/cache"
	"github.com/aceaura/model-surge-relay/backend/config"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/httpapi"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/runtime"
	"github.com/aceaura/model-surge-relay/backend/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(log)
	if err := run(log); err != nil {
		log.Error("server exited", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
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
	states := runtime.New(st, cfg.CooldownThreshold, cfg.CooldownDuration)
	logging := httpapi.SlogLogger{Log: log}
	dataPlane := &gateway.Server{
		Store: st, Runtime: states, Client: proxy.NewClient(cfg.ResponseHeaderTimeout),
		GatewayKey: cfg.GatewayKey, Logger: logging,
	}
	management := &adminapi.Server{Store: st, Runtime: states, AdminKey: cfg.AdminKey}
	api := &httpapi.Server{Gateway: dataPlane.Handler(), Admin: management.Handler(), Store: st, Cache: configurationCache, ConfigurationReady: true}
	adminServer := &http.Server{Addr: cfg.AdminListen, Handler: api.AdminHandler(), ReadHeaderTimeout: 10 * time.Second}
	gatewayServer := &http.Server{Addr: cfg.GatewayListen, Handler: api.GatewayHandler(), ReadHeaderTimeout: 10 * time.Second}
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
		return errors.Join(adminServer.Shutdown(shutdownCtx), gatewayServer.Shutdown(shutdownCtx))
	}
	select {
	case err := <-errCh:
		return errors.Join(err, shutdown())
	case <-ctx.Done():
		log.Info("shutting down")
		return shutdown()
	}
}
