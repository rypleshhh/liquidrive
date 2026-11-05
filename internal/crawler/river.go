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
	Segments   []Segment
	Interval   time.Duration // период прохода по выдаче
	StaleAfter time.Duration // без успешного прохода сегмента дольше — предупреждение
}

// HealthCheckArgs — проверка, что проходы по выдаче идут.
type HealthCheckArgs struct{}

func (HealthCheckArgs) Kind() string { return "health_check" }

// NewClient собирает клиента River со всеми задачами сборщика.
// В очередях по одному обработчику: запросы к Drom всё равно идут через общий лимит.
func NewClient(pool *pgxpool.Pool, dromClient *drom.Client, metrics *Metrics, notify Notifier, log *slog.Logger, cfg Config) (*river.Client[pgx.Tx], error) {
	if len(cfg.Segments) == 0 {
		return nil, fmt.Errorf("no segments configured")
	}
	for _, s := range cfg.Segments {
		if _, _, err := splitSegment(s.Path); err != nil {
			return nil, err
		}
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

	mu      sync.Mutex
	alerted map[string]time.Time // когда последний раз сообщали о сегменте
}

// Повторять предупреждение не чаще раза в 6 часов, пока проблема не ушла.
const alertRepeat = 6 * time.Hour

func (w *healthCheckWorker) Work(ctx context.Context, _ *river.Job[HealthCheckArgs]) error {
	rows, err := store.New(w.pool).LastSuccessfulCrawls(ctx)
	if err != nil {
		return fmt.Errorf("last successful crawls: %w", err)
	}
	last := make(map[string]time.Time, len(rows))
	for _, r := range rows {
		last[r.Segment] = r.FinishedAt
	}
	now := time.Now()
	stale := staleSegments(w.cfg.Segments, last, w.startedAt, now, w.cfg.StaleAfter)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.alerted == nil {
		w.alerted = make(map[string]time.Time)
	}
	if !alertDue(w.alerted, stale, now) {
		return nil
	}
	lines := []string{"Нет успешного прохода по выдаче:"}
	for _, s := range stale {
		when := "ни одного с момента запуска"
		if !s.last.IsZero() {
			when = "последний завершился " + s.last.Local().Format("02.01 15:04")
		}
		lines = append(lines, s.path+" — "+when)
	}
	return w.notify.Notify(ctx, strings.Join(lines, "\n"))
}

// alertDue решает, пора ли предупреждать, и отмечает сегменты, о которых сообщено. Частота
// ограничена для каждого сегмента отдельно: сломавшийся следом сегмент не ждёт 6 часов
// из-за чужого предупреждения. Восстановившийся сегмент забывается, и новая поломка
// сообщается сразу. В сообщении — все сегменты без прохода.
func alertDue(alerted map[string]time.Time, stale []staleSegment, now time.Time) bool {
	isStale := make(map[string]bool, len(stale))
	for _, s := range stale {
		isStale[s.path] = true
	}
	for path := range alerted {
		if !isStale[path] {
			delete(alerted, path)
		}
	}
	due := false
	for _, s := range stale {
		if at, ok := alerted[s.path]; !ok || now.Sub(at) >= alertRepeat {
			due = true
		}
	}
	if due {
		for _, s := range stale {
			alerted[s.path] = now
		}
	}
	return due
}

type staleSegment struct {
	path string
	last time.Time // нулевое — успешных проходов не было
}

// staleSegments — сегменты без успешного прохода дольше staleAfter. После запуска worker
// отсчёт идёт от момента запуска: первому проходу нужно время.
func staleSegments(segments []Segment, last map[string]time.Time, startedAt, now time.Time, staleAfter time.Duration) []staleSegment {
	var out []staleSegment
	for _, s := range segments {
		l := last[s.Path]
		since := l
		if startedAt.After(since) {
			since = startedAt
		}
		if now.Sub(since) >= staleAfter {
			out = append(out, staleSegment{path: s.Path, last: l})
		}
	}
	return out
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
