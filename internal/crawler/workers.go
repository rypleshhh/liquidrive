package crawler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"github.com/rypleshhh/liquidrive/internal/ingest"
	"github.com/rypleshhh/liquidrive/internal/source/drom"
	"github.com/rypleshhh/liquidrive/internal/store"
)

const (
	sourceDrom int16 = 1
	// С какого года делить выдачу, если регион не помещается в лимит Drom.
	splitFromYear int16 = 1990
)

// Notifier — куда слать предупреждения: блокировка, долгое отсутствие успешных проходов.
type Notifier interface {
	Notify(ctx context.Context, text string) error
}

type deps struct {
	pool    *pgxpool.Pool
	drom    *drom.Client
	metrics *Metrics
	notify  Notifier
	log     *slog.Logger
	cfg     Config
}

type crawlAllWorker struct {
	river.WorkerDefaults[CrawlAllArgs]
	deps
}

func (w *crawlAllWorker) Work(ctx context.Context, _ *river.Job[CrawlAllArgs]) error {
	var params []river.InsertManyParams
	for _, s := range w.cfg.Segments {
		for _, r := range s.Regions {
			params = append(params, river.InsertManyParams{Args: CrawlRegionArgs{Segment: s.Path, Region: r}})
		}
	}
	if _, err := river.ClientFromContext[pgx.Tx](ctx).InsertMany(ctx, params); err != nil {
		return fmt.Errorf("enqueue regions: %w", err)
	}
	return nil
}

type crawlRegionWorker struct {
	river.WorkerDefaults[CrawlRegionArgs]
	deps
}

// Регион в 2000 объявлений — 100 страниц по 3 с, вдвое дольше при параллельных карточках:
// около 10 минут. Таймаут должен быть меньше RescueStuckJobsAfter River (1 ч), иначе
// River посчитает идущий проход зависшим и запустит его второй раз.
func (w *crawlRegionWorker) Timeout(*river.Job[CrawlRegionArgs]) time.Duration {
	return 45 * time.Minute
}

func (w *crawlRegionWorker) Work(ctx context.Context, job *river.Job[CrawlRegionArgs]) error {
	a := job.Args
	q := store.New(w.pool)
	started := time.Now()
	runID, err := q.StartCrawlRun(ctx, store.StartCrawlRunParams{
		SourceID: sourceDrom, Segment: a.Segment, RegionCode: a.Region,
		YearFrom: nonZero(a.YearFrom), YearTo: nonZero(a.YearTo), StartedAt: started,
	})
	if err != nil {
		return fmt.Errorf("start crawl run: %w", err)
	}
	res := crawlResult{status: "done"}
	err = w.crawl(ctx, a, started, &res)
	if err != nil {
		res.status = "failed"
		if errors.Is(err, drom.ErrBlocked) {
			res.status = "blocked"
		}
		msg := err.Error()
		res.errText = &msg
	}
	w.metrics.CrawlRuns.WithLabelValues(a.Segment, res.status).Inc()
	finishErr := q.FinishCrawlRun(context.WithoutCancel(ctx), store.FinishCrawlRunParams{
		ID: runID, FinishedAt: ptr(time.Now()), Status: res.status, Pages: res.pages,
		Listings: res.listings, Total: res.total, Error: res.errText,
	})
	if finishErr != nil {
		w.log.Error("finish crawl run", "err", finishErr)
	}
	if errors.Is(err, drom.ErrBlocked) {
		return w.blocked(ctx, fmt.Sprintf("region %02d", a.Region), err)
	}
	return err
}

type crawlResult struct {
	status          string
	pages, listings int32
	total           *int32
	errText         *string
}

func (w *crawlRegionWorker) crawl(ctx context.Context, a CrawlRegionArgs, started time.Time, res *crawlResult) error {
	complete := false
	for page := 1; ; page++ {
		url := drom.SearchURL(a.Segment, a.Region, page, a.YearFrom, a.YearTo)
		body, err := w.drom.Get(ctx, url)
		if err != nil {
			return err
		}
		at := time.Now()
		sp, err := drom.ParseSearch(body)
		if err != nil {
			w.saveParseFailure(ctx, url, at, err, body)
			return fmt.Errorf("parse %s: %w", url, err)
		}
		res.pages++
		res.total = ptr(int32(sp.Total))

		if page == 1 && sp.PageLimit > 0 && sp.Total > sp.PageLimit*drom.PageSize {
			split, err := w.split(ctx, a)
			if err != nil {
				return err
			}
			if split {
				res.status = "split"
				return nil
			}
			w.log.Warn("segment exceeds Drom page limit and cannot be split further",
				"region", a.Region, "year", a.YearFrom, "total", sp.Total)
		}

		if err := w.record(ctx, a.Segment, a.Region, sp.Items, at); err != nil {
			return err
		}
		res.listings += int32(len(sp.Items))

		if len(sp.Items) == 0 || page*drom.PageSize >= sp.Total {
			complete = true
			break
		}
		if sp.PageLimit > 0 && page >= sp.PageLimit {
			break // выдача обрезана лимитом Drom: пропавшие по ней не определить
		}
	}
	if !complete {
		return nil
	}
	return w.checkVanished(ctx, a, started)
}

// record пишет страницу и в той же транзакции ставит карточки новых и изменившихся объявлений.
func (w *crawlRegionWorker) record(ctx context.Context, segment string, region int16, items []drom.SearchItem, at time.Time) error {
	var newCount, changedCount int
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		newCount, changedCount = 0, 0
		var cards []river.InsertManyParams
		for _, item := range items {
			out, err := ingest.RecordSearchItem(ctx, tx, region, item, at)
			if err != nil {
				return err
			}
			switch {
			case out.New:
				newCount++
			case out.Changed:
				changedCount++
			}
			if out.Changed {
				cards = append(cards, river.InsertManyParams{Args: FetchCardArgs{ExternalID: item.ID, URL: item.URL}})
			}
		}
		if len(cards) == 0 {
			return nil
		}
		if _, err := river.ClientFromContext[pgx.Tx](ctx).InsertManyTx(ctx, tx, cards); err != nil {
			return fmt.Errorf("enqueue cards: %w", err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("record page: %w", err)
	}
	w.metrics.ListingsNew.WithLabelValues(segment).Add(float64(newCount))
	w.metrics.ListingsChanged.WithLabelValues(segment).Add(float64(changedCount))
	return nil
}

// split делит запрос по годам пополам. false — делить дальше некуда (один год).
func (w *crawlRegionWorker) split(ctx context.Context, a CrawlRegionArgs) (bool, error) {
	from, to := a.YearFrom, a.YearTo
	if from == 0 {
		from, to = splitFromYear, int16(time.Now().Year())
	}
	if from >= to {
		return false, nil
	}
	mid := from + (to-from)/2
	halves := []river.InsertManyParams{
		{Args: CrawlRegionArgs{Segment: a.Segment, Region: a.Region, YearFrom: from, YearTo: mid}},
		{Args: CrawlRegionArgs{Segment: a.Segment, Region: a.Region, YearFrom: mid + 1, YearTo: to}},
	}
	if _, err := river.ClientFromContext[pgx.Tx](ctx).InsertMany(ctx, halves); err != nil {
		return false, fmt.Errorf("enqueue year split: %w", err)
	}
	return true, nil
}

// checkVanished ставит карточки активных объявлений, которых не было в полном проходе:
// карточка покажет, продано, снято или просто переехало в другой регион.
func (w *crawlRegionWorker) checkVanished(ctx context.Context, a CrawlRegionArgs, started time.Time) error {
	brand, model, err := splitSegment(a.Segment)
	if err != nil {
		return err
	}
	yearTo := a.YearTo
	if yearTo == 0 {
		yearTo = math.MaxInt16
	}
	gone, err := store.New(w.pool).VanishedListings(ctx, store.VanishedListingsParams{
		SourceID: sourceDrom, BrandSlug: brand, ModelSlug: model, RegionCode: a.Region,
		Before: started, YearFrom: &a.YearFrom, YearTo: &yearTo,
	})
	if err != nil {
		return fmt.Errorf("vanished listings: %w", err)
	}
	if len(gone) == 0 {
		return nil
	}
	cards := make([]river.InsertManyParams, 0, len(gone))
	for _, l := range gone {
		cards = append(cards, river.InsertManyParams{Args: FetchCardArgs{ExternalID: l.ExternalID, URL: l.Url}})
	}
	if _, err := river.ClientFromContext[pgx.Tx](ctx).InsertMany(ctx, cards); err != nil {
		return fmt.Errorf("enqueue vanished cards: %w", err)
	}
	w.log.Info("vanished listings queued for card check", "region", a.Region, "count", len(gone))
	return nil
}

type fetchCardWorker struct {
	river.WorkerDefaults[FetchCardArgs]
	deps
}

func (w *fetchCardWorker) Work(ctx context.Context, job *river.Job[FetchCardArgs]) error {
	a := job.Args
	body, err := w.drom.Get(ctx, a.URL)
	at := time.Now()
	switch {
	case errors.Is(err, drom.ErrNotFound):
		return w.notFound(ctx, a.ExternalID, at)
	case errors.Is(err, drom.ErrBlocked):
		return w.blocked(ctx, fmt.Sprintf("card %d", a.ExternalID), err)
	case err != nil:
		return err
	}
	card, err := drom.ParseCard(body)
	if errors.Is(err, drom.ErrNotFound) {
		return w.notFound(ctx, a.ExternalID, at)
	}
	if err != nil {
		w.saveParseFailure(ctx, a.URL, at, err, body)
		return fmt.Errorf("parse card %d: %w", a.ExternalID, err)
	}
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		_, err := ingest.RecordCard(ctx, tx, card, at)
		return err
	})
}

func (w *fetchCardWorker) notFound(ctx context.Context, externalID int64, at time.Time) error {
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		_, err := ingest.RecordNotFound(ctx, tx, externalID, at)
		return err
	})
}

type maintenanceWorker struct {
	river.WorkerDefaults[MaintenanceArgs]
	deps
}

func (w *maintenanceWorker) Work(ctx context.Context, _ *river.Job[MaintenanceArgs]) error {
	q := store.New(w.pool)
	now := time.Now()
	if err := q.CreateObservationPartitions(ctx, store.CreateObservationPartitionsParams{
		FromMonth: pgtype.Date{Time: now, Valid: true}, Months: 3,
	}); err != nil {
		return fmt.Errorf("create partitions: %w", err)
	}
	n, err := q.DeleteParseFailuresBefore(ctx, now.Add(-14*24*time.Hour))
	if err != nil {
		return fmt.Errorf("cleanup parse failures: %w", err)
	}
	w.log.Info("maintenance done", "parse_failures_deleted", n)
	return nil
}

// blocked отменяет задачу без повторов: обходить блокировку не будем, нужен человек.
func (d deps) blocked(ctx context.Context, what string, err error) error {
	d.metrics.Blocked.Inc()
	if nerr := d.notify.Notify(context.WithoutCancel(ctx), "Drom заблокировал доступ ("+what+"): "+err.Error()); nerr != nil {
		d.log.Error("notify blocked", "err", nerr)
	}
	return river.JobCancel(err)
}

func (d deps) saveParseFailure(ctx context.Context, url string, at time.Time, parseErr error, page []byte) {
	d.metrics.ParseErrors.Inc()
	err := store.New(d.pool).InsertParseFailure(context.WithoutCancel(ctx), store.InsertParseFailureParams{
		Url: url, FetchedAt: at, Error: parseErr.Error(), Page: page,
	})
	if err != nil {
		d.log.Error("save parse failure", "url", url, "err", err)
	}
}

func nonZero(v int16) *int16 {
	if v == 0 {
		return nil
	}
	return &v
}

func ptr[T any](v T) *T { return &v }
