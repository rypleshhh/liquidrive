package crawler

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/rypleshhh/liquidrive/internal/source/drom"
	"github.com/rypleshhh/liquidrive/internal/store"
)

// Config — что и как часто собирать.
type Config struct {
	Segment    string        // марка/модель в адресе Drom: lada/vesta
	Regions    []int16       // коды регионов Drom
	Interval   time.Duration // период прохода по выдаче
	StaleAfter time.Duration // без успешного прохода дольше — предупреждение
}

// HealthCheckArgs — проверка, что проходы по выдаче идут.
type HealthCheckArgs struct{}

func (HealthCheckArgs) Kind() string { return "health_check" }

// NewClient собирает клиента River со всеми задачами сборщика.
// В очередях по одному обработчику: запросы к Drom всё равно идут через общий лимит.
func NewClient(pool *pgxpool.Pool, dromClient *drom.Client, metrics *Metrics, notify Notifier, log *slog.Logger, cfg Config) (*river.Client[pgx.Tx], error) {
	if _, _, err := splitSegment(cfg.Segment); err != nil {
		return nil, err
	}
	d := deps{pool: pool, drom: dromClient, metrics: metrics, notify: notify, log: log, cfg: cfg}
	workers := river.NewWorkers()
	river.AddWorker(workers, &crawlAllWorker{deps: d})
	river.AddWorker(workers, &crawlRegionWorker{deps: d})
	river.AddWorker(workers, &fetchCardWorker{deps: d})
	river.AddWorker(workers, &maintenanceWorker{deps: d})
	river.AddWorker(workers, &healthCheckWorker{deps: d, startedAt: time.Now()})

	periodic := func(every time.Duration, id string, args river.JobArgs) *river.PeriodicJob {
		return river.NewPeriodicJob(river.PeriodicInterval(every),
			func() (river.JobArgs, *river.InsertOpts) { return args, nil },
			&river.PeriodicJobOpts{ID: id, RunOnStart: true})
	}
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		// River пишет счётчики каждые 5 секунд на INFO, в логе нужны только его проблемы
		Logger: slog.New(minLevel{Handler: log.Handler(), level: slog.LevelWarn}),
		Queues: map[string]river.QueueConfig{
			river.QueueDefault: {MaxWorkers: 1},
			queueCrawl:         {MaxWorkers: 1},
			queueCards:         {MaxWorkers: 1},
		},
		Workers: workers,
		PeriodicJobs: []*river.PeriodicJob{
			periodic(cfg.Interval, "crawl_all", CrawlAllArgs{}),
			periodic(24*time.Hour, "maintenance", MaintenanceArgs{}),
			periodic(time.Hour, "health_check", HealthCheckArgs{}),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("river client: %w", err)
	}
	return client, nil
}

type healthCheckWorker struct {
	river.WorkerDefaults[HealthCheckArgs]
	deps
	startedAt time.Time

	mu          sync.Mutex
	lastAlertAt time.Time
}

// Повторять предупреждение не чаще раза в 6 часов, пока проблема не ушла.
const alertRepeat = 6 * time.Hour

func (w *healthCheckWorker) Work(ctx context.Context, _ *river.Job[HealthCheckArgs]) error {
	last, err := store.New(w.pool).LastSuccessfulCrawl(ctx)
	if err != nil {
		return fmt.Errorf("last successful crawl: %w", err)
	}
	// после запуска даём время на первый проход
	since := last
	if w.startedAt.After(since) {
		since = w.startedAt
	}
	if time.Since(since) < w.cfg.StaleAfter {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if time.Since(w.lastAlertAt) < alertRepeat {
		return nil
	}
	w.lastAlertAt = time.Now()
	text := fmt.Sprintf("Нет успешного прохода по выдаче %s: последний завершился %s",
		w.cfg.Segment, last.Local().Format("02.01 15:04"))
	if last.Year() < 2000 {
		text = "С момента запуска ни один проход по выдаче " + w.cfg.Segment + " не завершился"
	}
	return w.notify.Notify(ctx, text)
}

// minLevel отсекает записи ниже level поверх любого обработчика slog.
type minLevel struct {
	slog.Handler
	level slog.Level
}

func (h minLevel) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= h.level && h.Handler.Enabled(ctx, l)
}

func (h minLevel) WithAttrs(attrs []slog.Attr) slog.Handler {
	return minLevel{Handler: h.Handler.WithAttrs(attrs), level: h.level}
}

func (h minLevel) WithGroup(name string) slog.Handler {
	return minLevel{Handler: h.Handler.WithGroup(name), level: h.level}
}

// FailInterruptedRuns помечает проходы, оборванные остановкой worker. Вызывается при старте:
// worker один, поэтому в этот момент ни один проход не может идти на самом деле.
func FailInterruptedRuns(ctx context.Context, pool *pgxpool.Pool) (int64, error) {
	now := time.Now()
	n, err := store.New(pool).FailInterruptedRuns(ctx, &now)
	if err != nil {
		return 0, fmt.Errorf("fail interrupted runs: %w", err)
	}
	return n, nil
}

func splitSegment(segment string) (brand, model string, err error) {
	brand, model, ok := strings.Cut(segment, "/")
	if !ok || brand == "" || model == "" || strings.Contains(model, "/") {
		return "", "", fmt.Errorf("segment %q: want brand/model", segment)
	}
	return brand, model, nil
}
