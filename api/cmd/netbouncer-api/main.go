// Command netbouncer-api is the NetBouncer control/projection service:
// it reads the blocklist from ClickHouse (source of truth) and projects the
// currently-active blocks into Redis (read model consumed by the edge), while
// serving a REST API for the NetBouncer Dashboard and Scoring apps.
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

	"github.com/acme/netbouncer/api/internal/api"
	"github.com/acme/netbouncer/api/internal/config"
	"github.com/acme/netbouncer/api/internal/feed"
	"github.com/acme/netbouncer/api/internal/reconciler"
	"github.com/acme/netbouncer/api/internal/service"
	"github.com/acme/netbouncer/api/internal/store/chstore"
	"github.com/acme/netbouncer/api/internal/store/redisstore"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Stores.
	initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	ch, err := chstore.New(initCtx, cfg.ClickHouse.DSN)
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()

	rd := redisstore.New(cfg.Redis.Addr(), cfg.Redis.Password, cfg.Redis.DB)
	if err := rd.Ping(initCtx); err != nil {
		return err
	}
	defer func() { _ = rd.Close() }()

	// Wiring. Feed syncs have no in-process scheduling — a k8s CronJob drives
	// them via POST /v1/feeds/{feed}/sync.
	svc := service.New(ch, rd, log)
	rec := reconciler.New(ch, rd, log, cfg.ReconcileInterval)
	feeds := feed.NewSyncer(
		feed.NewClient(&http.Client{Timeout: 60 * time.Second}, cfg.Feed.SpamhausV4URL, cfg.Feed.SpamhausV6URL),
		svc, log)
	srv := api.NewServer(svc, rec, log, cfg.AuthTokens, rd, ch, feeds)

	// Background loops.
	go rec.Run(ctx)

	// HTTP server.
	httpSrv := &http.Server{
		Addr:              cfg.APIListen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, sc := context.WithTimeout(context.Background(), 10*time.Second)
		defer sc()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()

	log.Info("netbouncer-api listening", "addr", cfg.APIListen,
		"reconcile_interval", cfg.ReconcileInterval.String())

	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
