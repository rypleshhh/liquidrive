package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/rypleshhh/liquidrive/internal/alert"
	"github.com/rypleshhh/liquidrive/internal/archive"
	"github.com/rypleshhh/liquidrive/internal/crawler"
	"github.com/rypleshhh/liquidrive/internal/ingest"
	"github.com/rypleshhh/liquidrive/internal/source/drom"
	"github.com/rypleshhh/liquidrive/internal/web"
	"github.com/rypleshhh/liquidrive/migrations"
)

const usage = `usage: liquidrive <command> [flags]

commands:
  migrate          apply database migrations
  worker           crawl Drom on schedule and serve /metrics
  api              serve the Market Explorer UI
  reprocess        rebuild observation state and events from raw snapshots
  import-archive   load the Drom archive CSV into archive.drom_listing`

// Веста — ЦФО и ПФО, Центральная Россия до Уфы; Camry — Москва и область.
const defaultSegments = "lada/vesta@31,32,33,36,37,40,44,46,48,50,57,62,67,68,69,71,76,77," +
	"02,12,13,16,18,21,43,52,56,58,59,63,64,73;" +
	"toyota/camry@77,50"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	switch args[0] {
	case "migrate":
		dsn, err := requireEnv("DATABASE_URL")
		if err != nil {
			return err
		}
		if err := migrations.Up(ctx, dsn); err != nil {
			return err
		}
		log.Info("migrations applied")
		return nil
	case "worker":
		return worker(ctx, log)
	case "api":
		return api(ctx, log)
	case "reprocess":
		return reprocess(ctx, log)
	case "import-archive":
		return importArchive(ctx, log, args[1:])
	default:
		return fmt.Errorf("unknown command %q\n\n%s", args[0], usage)
	}
}

func worker(ctx context.Context, log *slog.Logger) error {
	dsn, err := requireEnv("DATABASE_URL")
	if err != nil {
		return err
	}
	segments, err := crawler.ParseSegments(envOr("DROM_SEGMENTS", defaultSegments))
	if err != nil {
		return fmt.Errorf("DROM_SEGMENTS: %w", err)
	}
	cfg := crawler.Config{Segments: segments}
	if cfg.Interval, err = envDuration("CRAWL_INTERVAL", 6*time.Hour); err != nil {
		return err
	}
	if cfg.StaleAfter, err = envDuration("CRAWL_STALE_AFTER", 12*time.Hour); err != nil {
		return err
	}
	requestInterval, err := envDuration("DROM_REQUEST_INTERVAL", 3*time.Second)
	if err != nil {
		return err
	}

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer pool.Close()

	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	metrics := crawler.NewMetrics(reg, pool)

	var notifier crawler.Notifier = alert.NewLog(log)
	if token, chat := os.Getenv("TELEGRAM_BOT_TOKEN"), os.Getenv("TELEGRAM_CHAT_ID"); token != "" && chat != "" {
		notifier = alert.NewTelegram(token, chat)
	}

	client, err := crawler.NewClient(pool, drom.NewClient(requestInterval, 3, metrics.Client), metrics, notifier, log, cfg)
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	srv := &http.Server{Addr: envOr("METRICS_ADDR", "localhost:9090"), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	srvErr := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			srvErr <- err
		}
		close(srvErr)
	}()

	interrupted, err := crawler.FailInterruptedRuns(ctx, pool)
	if err != nil {
		return err
	}
	if interrupted > 0 {
		log.Warn("crawl runs interrupted by previous stop marked as failed", "count", interrupted)
	}
	if err := client.Start(ctx); err != nil {
		return fmt.Errorf("start river: %w", err)
	}
	for _, s := range cfg.Segments {
		log.Info("segment", "path", s.Path, "regions", len(s.Regions))
	}
	log.Info("worker started", "crawl_interval", cfg.Interval, "request_interval", requestInterval, "metrics", srv.Addr)

	var runErr error
	select {
	case <-ctx.Done():
	case err, ok := <-srvErr:
		if ok {
			runErr = fmt.Errorf("metrics server: %w", err)
		}
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	// мягкая остановка ждёт задачи; проход по региону длинный, поэтому через 10 с — отмена
	softCtx, softCancel := context.WithTimeout(shutdownCtx, 10*time.Second)
	defer softCancel()
	if err := client.Stop(softCtx); err != nil {
		if err := client.StopAndCancel(shutdownCtx); err != nil {
			log.Error("stop river", "err", err)
		}
	}
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("stop metrics server", "err", err)
	}
	return runErr
}

func api(ctx context.Context, log *slog.Logger) error {
	dsn, err := requireEnv("DATABASE_URL")
	if err != nil {
		return err
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("DATABASE_URL: %w", err)
	}
	// На VPS 2 vCPU: больше нескольких тяжёлых запросов одновременно только толкаются.
	cfg.MaxConns = 6
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "15s"
	cfg.ConnConfig.RuntimeParams["application_name"] = "liquidrive-api"
	// Даты архива календарные: сеанс превращает их в полночь своего пояса, а страница
	// показывает в поясе процесса. При разных поясах дата съехала бы на день. На Linux
	// TZ задаёт пояс процессу, здесь — и сеансу.
	if tz := os.Getenv("TZ"); tz != "" {
		cfg.ConnConfig.RuntimeParams["timezone"] = tz
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer pool.Close()

	handler, err := web.New(ctx, pool, nil, log)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              envOr("API_ADDR", "127.0.0.1:8080"),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	srvErr := make(chan error, 1)
	go func() { srvErr <- srv.ListenAndServe() }()
	log.Info("api started", "addr", srv.Addr)

	select {
	case <-ctx.Done():
	case err := <-srvErr:
		return fmt.Errorf("api server: %w", err)
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func reprocess(ctx context.Context, log *slog.Logger) error {
	dsn, err := requireEnv("DATABASE_URL")
	if err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer pool.Close()
	started := time.Now()
	stats, err := ingest.Reprocess(ctx, pool, log)
	if err != nil {
		return err
	}
	log.Info("reprocess finished", "listings", stats.Listings, "observations", stats.Observations,
		"events", stats.Events, "elapsed", time.Since(started).Round(time.Millisecond))
	return nil
}

func importArchive(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("import-archive", flag.ContinueOnError)
	file := fs.String("file", os.Getenv("DROM_ARCHIVE_CSV"), "path to the archive CSV (env DROM_ARCHIVE_CSV)")
	truncate := fs.Bool("truncate", false, "replace existing rows")
	rejectsPath := fs.String("rejects", "", "where to write rejected rows (default: <file>.rejects.csv)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *file == "" {
		return errors.New("archive path is not set: use -file or DROM_ARCHIVE_CSV")
	}
	if *rejectsPath == "" {
		*rejectsPath = *file + ".rejects.csv"
	}
	dsn, err := requireEnv("DATABASE_URL")
	if err != nil {
		return err
	}

	src, err := os.Open(*file)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer src.Close()

	rejects, err := os.Create(*rejectsPath)
	if err != nil {
		return fmt.Errorf("create rejects file: %w", err)
	}
	defer rejects.Close()

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.Close(context.Background())

	log.Info("import started", "file", *file, "truncate", *truncate)
	started := time.Now()
	stats, err := archive.Load(ctx, conn, src, rejects, *truncate, log)
	if errors.Is(err, archive.ErrNotEmpty) {
		return fmt.Errorf("%w: rerun with -truncate to replace", err)
	}
	if err != nil {
		return fmt.Errorf("import archive: %w", err)
	}
	log.Info("import finished",
		"read", stats.Read, "loaded", stats.Loaded, "rejected", stats.Rejected,
		"corrections_unmapped", stats.CorrectionsUnmapped, "vehicle_unmapped", stats.Unmapped,
		"elapsed", time.Since(started).Round(time.Second), "rejects_file", *rejectsPath)
	return rejects.Close()
}

func requireEnv(name string) (string, error) {
	v := os.Getenv(name)
	if v == "" {
		return "", fmt.Errorf("%s is not set", name)
	}
	return v, nil
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func envDuration(name string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s: want a positive duration like 3s or 6h, got %q", name, v)
	}
	return d, nil
}
