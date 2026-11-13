// Package web — HTTP-интерфейс Liquidrive: страницы templ, HTMX, статика из бинаря.
package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/a-h/templ"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	"github.com/rypleshhh/liquidrive/internal/explorer"
)

// BuildFunc собирает условия выборки; это explorer.Build.
type BuildFunc func(explorer.Columns, explorer.Filter) (explorer.Query, error)

// tableLimit — сколько объявлений показывать в таблице.
const tableLimit = 200

// Объём графиков: точек на диаграмме рассеяния и корзин гистограммы.
const (
	chartPoints      = 3000
	histogramBuckets = 30
)

// queryTimeout — предел одного блока; тяжёлый запрос не должен держать соединение пула.
const queryTimeout = 10 * time.Second

type server struct {
	db        *pgxpool.Pool
	build     BuildFunc
	assets    assets
	models    []string
	liveSince time.Time // начало живого сбора
	log       *slog.Logger
}

// New собирает обработчик HTTP. models загружаются один раз: архив неизменен, а новые модели
// живого сбора появляются редко.
func New(ctx context.Context, db *pgxpool.Pool, build BuildFunc, log *slog.Logger) (http.Handler, error) {
	a, err := loadAssets()
	if err != nil {
		return nil, err
	}
	models, err := loadModels(ctx, db)
	if err != nil {
		return nil, err
	}
	liveSince, err := loadLiveSince(ctx, db)
	if err != nil {
		return nil, err
	}
	if build == nil {
		build = temporaryBuild
	}
	s := &server{db: db, build: build, assets: a, models: models, liveSince: liveSince, log: log}

	mux := http.NewServeMux()
	mux.Handle("GET /static/{name...}", a)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/explorer", http.StatusFound)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("GET /explorer", s.explorer)
	mux.HandleFunc("GET /explorer/summary", s.summary)
	mux.HandleFunc("GET /explorer/table", s.table)
	mux.HandleFunc("GET /explorer/charts", s.charts)
	mux.HandleFunc("GET /listing/{id}", s.listing)
	mux.HandleFunc("GET /explorer/export.csv", s.exportCSV)
	mux.HandleFunc("GET /calc", s.calcList)
	mux.HandleFunc("POST /calc", s.createCalc)
	mux.HandleFunc("GET /calc/{id}", s.calcPage)
	mux.HandleFunc("POST /calc/{id}/delete", s.deleteCalc)
	mux.HandleFunc("POST /calc/{id}/exclude", s.calcAction(s.excludeAnalog))
	mux.HandleFunc("POST /calc/{id}/include", s.calcAction(includeAnalog))
	mux.HandleFunc("POST /calc/{id}/adjustments", s.calcAction(addAdjustment))
	mux.HandleFunc("POST /calc/{id}/adjustments/{adj}/delete", s.calcAction(deleteAdjustment))

	// POST-запросы расчётов защищены от CSRF по Sec-Fetch-Site/Origin, без токенов.
	return securityHeaders(http.NewCrossOriginProtection().Handler(mux)), nil
}

// explorer отдаёт страницу целиком, а запросу HTMX из формы — только контейнер результатов.
func (s *server) explorer(w http.ResponseWriter, r *http.Request) {
	p := page{assets: s.assets, models: s.models}
	req, err := ParseRequest(r.URL.Query())
	p.req = req
	switch {
	case err != nil:
		p.err = err.Error()
	case req.Filter.Brand != "" || req.Filter.Model != "":
		p.query = req.Encode()
	}
	w.Header().Set("Vary", "HX-Request, HX-History-Restore-Request")
	// Восстановление истории HTMX (кнопка «назад» без снимка в кэше) тоже приходит
	// с HX-Request, но заменяет body целиком: ему нужна вся страница.
	if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-History-Restore-Request") != "true" {
		s.render(w, r, results(p.query, p.err))
		return
	}
	s.render(w, r, explorerPage(p))
}

func (s *server) summary(w http.ResponseWriter, r *http.Request) {
	_, src, q, ok := s.prepare(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	sum, err := explorer.Summarize(ctx, s.db, src, q)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, summaryBlock(sum))
}

func (s *server) table(w http.ResponseWriter, r *http.Request) {
	req, src, q, ok := s.prepare(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	rows, err := explorer.Listings(ctx, s.db, src, q, tableLimit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, tableBlock(rows, tableLimit, dateLabel(req.Source == SourceArchive), r.URL.RawQuery))
}

// charts — три запроса для графиков идут параллельно, каждый на своём соединении пула.
func (s *server) charts(w http.ResponseWriter, r *http.Request) {
	_, src, q, ok := s.prepare(w, r)
	if !ok {
		return
	}
	g, ctx := errgroup.WithContext(r.Context())
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	var (
		points []explorer.Point
		boxes  []explorer.AgeBox
		hist   explorer.Histogram
	)
	g.Go(func() (err error) { points, err = explorer.Points(ctx, s.db, src, q, chartPoints); return err })
	g.Go(func() (err error) { boxes, err = explorer.AgeBoxes(ctx, s.db, src, q); return err })
	g.Go(func() (err error) {
		hist, err = explorer.PriceHistogram(ctx, s.db, src, q, histogramBuckets)
		return err
	})
	if err := g.Wait(); err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, chartsBlock(chartSet{
		Scatter: scatterChart(points), Age: ageChart(boxes), Histogram: histogramChart(hist),
	}))
}

// prepare разбирает выборку блока и собирает условия. Ошибку пользователя показывает в блоке.
func (s *server) prepare(w http.ResponseWriter, r *http.Request) (Request, explorer.Source, explorer.Query, bool) {
	req, src, q, err := s.selection(r)
	if err != nil {
		s.render(w, r, blockError(err.Error()))
		return req, explorer.Source{}, explorer.Query{}, false
	}
	return req, src, q, true
}

// selection — источник и условия выборки из адреса запроса. Ошибка — ошибка пользователя.
func (s *server) selection(r *http.Request) (Request, explorer.Source, explorer.Query, error) {
	req, err := ParseRequest(r.URL.Query())
	if err != nil {
		return req, explorer.Source{}, explorer.Query{}, err
	}
	src, q, err := s.resolve(req)
	return req, src, q, err
}

// resolve — источник и условия для разобранной выборки.
func (s *server) resolve(req Request) (explorer.Source, explorer.Query, error) {
	src := explorer.Live
	switch {
	case req.Source == SourceArchive:
		src = explorer.Archive
	case !req.AsOf.IsZero():
		if err := s.checkAsOf(req.AsOf); err != nil {
			return explorer.Source{}, explorer.Query{}, err
		}
		src = explorer.LiveAsOf(req.AsOf)
	}
	q, err := s.build(src.Columns, req.Filter)
	return src, q, err
}

// checkAsOf: вне периода сбора выборка была бы пустой без объяснения причины.
func (s *server) checkAsOf(at time.Time) error {
	if at.After(time.Now()) {
		return fmt.Errorf("момент %s ещё не наступил", localTime(at))
	}
	if !s.liveSince.IsZero() && at.Before(s.liveSince) {
		return fmt.Errorf("живой сбор идёт с %s, раньше данных нет", localTime(s.liveSince))
	}
	return nil
}

// fail — ошибка сервера: подробности в лог, пользователю — короткое сообщение.
func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	msg := "Не удалось выполнить запрос, подробности в логе сервера."
	if errors.Is(err, context.DeadlineExceeded) {
		msg = "Запрос выполнялся дольше " + queryTimeout.String() + ": сузьте выборку."
	}
	s.log.Error("explorer query", "path", r.URL.Path, "query", r.URL.RawQuery, "err", err)
	s.render(w, r, blockError(msg))
}

func (s *server) render(w http.ResponseWriter, r *http.Request, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := c.Render(r.Context(), w); err != nil {
		s.log.Error("render", "path", r.URL.Path, "err", err)
	}
}

// securityHeaders: скрипты и стили только свои, страницу нельзя встроить в чужой фрейм.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}
