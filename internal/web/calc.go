package web

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"

	"github.com/rypleshhh/liquidrive/internal/explorer"
	"github.com/rypleshhh/liquidrive/internal/store"
)

// Расчёт (этап 2, Р8): выборка Explorer, сохранённая в базе, плюс исключённые аналоги
// и поправки. Исследование живёт в адресе страницы, расчёт — в таблице calculation.

const maxNameLen = 100

// calcView — расчёт со всем, что показывает его страница.
type calcView struct {
	id          int64
	name        string
	query       string // канонический адрес выборки
	req         Request
	created     time.Time
	err         string // выборка не собирается: страница показывает причину вместо результата
	formErr     string // ошибка в форме поправки
	summary     explorer.Summary
	estimate    *float64
	noEstimate  string // почему оценки нет
	adjustments []store.CalculationAdjustmentsRow
	analogs     []explorer.Row
	excluded    []explorer.Row
	nExcluded   int
}

// userError — ошибка во введённых данных: показывается пользователю как есть.
type userError string

func (e userError) Error() string { return string(e) }

// createCalc — POST /calc из Explorer. Выборка приходит каноническим адресом в поле query.
// У живых данных без момента момент фиксируется сейчас: расчёт не меняется вместе с рынком.
func (s *server) createCalc(w http.ResponseWriter, r *http.Request) {
	vals, err := url.ParseQuery(r.PostFormValue("query"))
	if err != nil {
		http.Error(w, "выборка: "+err.Error(), http.StatusBadRequest)
		return
	}
	req, err := ParseRequest(vals)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Source == SourceLive && req.AsOf.IsZero() {
		req.AsOf = time.Now().Truncate(time.Minute) // в адресе момент хранится с точностью до минуты
	}
	if _, _, err := s.resolve(req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" {
		name = defaultCalcName(req)
	}
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxNameLen {
		http.Error(w, fmt.Sprintf("название — текст в UTF-8 не длиннее %d символов", maxNameLen), http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	id, err := store.New(s.db).CreateCalculation(ctx, store.CreateCalculationParams{
		Name: name, Query: req.Encode(), BrandSlug: req.Filter.Brand, ModelSlug: req.Filter.Model,
	})
	if err == nil {
		var v calcView
		if v, err = s.loadCalc(ctx, id); err == nil {
			err = s.saveResult(ctx, v)
		}
	}
	if err != nil {
		s.failPage(w, r, "create calculation", err)
		return
	}
	http.Redirect(w, r, calcPath(id, ""), http.StatusSeeOther)
}

func (s *server) calcList(w http.ResponseWriter, r *http.Request) {
	rows, err := store.New(s.db).ListCalculations(r.Context())
	if err != nil {
		s.failPage(w, r, "list calculations", err)
		return
	}
	s.render(w, r, calcListPage(rows, s.assets))
}

func (s *server) calcPage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	v, err := s.loadCalc(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.failPage(w, r, "calculation", err)
		return
	}
	s.render(w, r, calcPage(v, s.assets))
}

func (s *server) deleteCalc(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if err := store.New(s.db).DeleteCalculation(r.Context(), id); err != nil {
		s.failPage(w, r, "delete calculation", err)
		return
	}
	http.Redirect(w, r, "/calc", http.StatusSeeOther)
}

// calcChange — изменение расчёта.
type calcChange func(ctx context.Context, q *store.Queries, id int64, req Request, r *http.Request) error

// calcAction — общая часть POST-запросов страницы расчёта: найти расчёт, внести изменение,
// пересчитать и сохранить результат. HTMX получает блок #calc, обычная форма — переадресацию
// на страницу расчёта (работает и без JavaScript).
func (s *server) calcAction(change calcChange) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r, "id")
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
		defer cancel()
		q := store.New(s.db)
		c, err := q.GetCalculation(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			s.failPage(w, r, "calculation", err)
			return
		}
		vals, _ := url.ParseQuery(c.Query)
		req, _ := ParseRequest(vals) // ошибку выборки покажет loadCalc

		var ue userError
		if err := change(ctx, q, id, req, r); err != nil && !errors.As(err, &ue) {
			s.failPage(w, r, "change calculation", err)
			return
		}
		v, err := s.loadCalc(ctx, id)
		if err == nil && ue == "" {
			err = s.saveResult(ctx, v)
		}
		if err != nil {
			s.failPage(w, r, "calculation", err)
			return
		}
		htmx := r.Header.Get("HX-Request") == "true"
		if !htmx && ue == "" {
			http.Redirect(w, r, calcPath(id, ""), http.StatusSeeOther)
			return
		}
		v.formErr = string(ue)
		if htmx {
			s.render(w, r, calcBody(v))
			return
		}
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.render(w, r, calcPage(v, s.assets))
	}
}

// excludeAnalog исключает аналог. Ключ должен быть из выборки расчёта: иначе исключение
// попало бы в счётчик, но не в список «вернуть».
func (s *server) excludeAnalog(ctx context.Context, q *store.Queries, id int64, req Request, r *http.Request) error {
	key, err := rowKey(req.Source, r.PostFormValue("key"))
	if err != nil {
		return err
	}
	src, sq, err := s.resolve(req)
	if err != nil {
		return userError("выборка расчёта не собирается: " + err.Error())
	}
	rows, err := explorer.Listings(ctx, s.db, src.Only([]string{key}), sq, 1)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return userError("этого объявления нет в выборке расчёта")
	}
	return q.ExcludeAnalog(ctx, store.ExcludeAnalogParams{CalculationID: id, RowKey: key})
}

func includeAnalog(ctx context.Context, q *store.Queries, id int64, req Request, r *http.Request) error {
	key, err := rowKey(req.Source, r.PostFormValue("key"))
	if err != nil {
		return err
	}
	return q.IncludeAnalog(ctx, store.IncludeAnalogParams{CalculationID: id, RowKey: key})
}

func addAdjustment(ctx context.Context, q *store.Queries, id int64, _ Request, r *http.Request) error {
	p, err := parseAdjustment(r.PostFormValue("name"), r.PostFormValue("kind"), r.PostFormValue("value"))
	if err != nil {
		return err
	}
	if p.Kind == "pct" {
		// каждая поправка больше −100 %, но вместе они могут обнулить оценку
		adj, err := q.CalculationAdjustments(ctx, id)
		if err != nil {
			return err
		}
		if pct, _ := adjustmentSums(append(adj, store.CalculationAdjustmentsRow{Kind: "pct", Value: p.Value})); pct <= -100 {
			return userError("сумма процентных поправок должна быть больше −100 %")
		}
	}
	p.CalculationID = id
	return q.AddAdjustment(ctx, p)
}

func deleteAdjustment(ctx context.Context, q *store.Queries, id int64, _ Request, r *http.Request) error {
	adj, err := strconv.ParseInt(r.PathValue("adj"), 10, 64)
	if err != nil {
		return userError("нет такой поправки")
	}
	return q.DeleteAdjustment(ctx, store.DeleteAdjustmentParams{CalculationID: id, ID: adj})
}

// loadCalc собирает расчёт: сводку по аналогам без исключённых, сами аналоги и исключённые.
// Три запроса идут параллельно. pgx.ErrNoRows — расчёта нет.
func (s *server) loadCalc(ctx context.Context, id int64) (calcView, error) {
	q := store.New(s.db)
	c, err := q.GetCalculation(ctx, id)
	if err != nil {
		return calcView{}, err
	}
	v := calcView{id: c.ID, name: c.Name, query: c.Query, created: c.CreatedAt}
	vals, err := url.ParseQuery(c.Query)
	if err == nil {
		v.req, err = ParseRequest(vals)
	}
	if err != nil {
		v.err = "Сохранённая выборка не разбирается: " + err.Error()
		return v, nil
	}
	src, sq, err := s.resolve(v.req)
	if err != nil {
		v.err = "Сохранённая выборка не собирается: " + err.Error()
		return v, nil
	}
	keys, err := q.CalculationExclusions(ctx, id)
	if err != nil {
		return v, err
	}
	if v.adjustments, err = q.CalculationAdjustments(ctx, id); err != nil {
		return v, err
	}

	g, gctx := errgroup.WithContext(ctx)
	analogs := src.Without(keys)
	g.Go(func() (err error) { v.summary, err = explorer.Summarize(gctx, s.db, analogs, sq); return err })
	g.Go(func() (err error) {
		v.analogs, err = explorer.Listings(gctx, s.db, analogs, sq, tableLimit)
		return err
	})
	if len(keys) > 0 {
		g.Go(func() (err error) {
			v.excluded, err = explorer.Listings(gctx, s.db, src.Only(keys), sq, len(keys))
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return v, err
	}
	if len(keys) > 0 {
		v.nExcluded = len(v.excluded) // ключ без строки в выборке ничего не исключает
	}
	// Проверка при добавлении поправки не закрывает удаление и одновременные запросы, поэтому
	// окончательная проверка — здесь, где строится оценка.
	switch pct, _ := adjustmentSums(v.adjustments); {
	case v.summary.Count == 0:
		v.noEstimate = "Аналогов не осталось — оценивать не по чему."
	case pct <= -100:
		v.noEstimate = "Сумма процентных поправок — −100 % или меньше: оценки нет. Удалите или измените поправку."
	default:
		e := estimate(v.summary.Quantiles[2], v.adjustments)
		v.estimate = &e
	}
	return v, nil
}

// saveResult сохраняет результат расчёта для списка расчётов. Если выборка больше не
// собирается, остаётся последний посчитанный результат: нули были бы неправдой.
func (s *server) saveResult(ctx context.Context, v calcView) error {
	if v.err != "" {
		return nil
	}
	p := store.SaveCalculationResultParams{ID: v.id, Analogs: v.summary.Count}
	if v.estimate != nil {
		median, est := int64(math.Round(v.summary.Quantiles[2])), int64(math.Round(*v.estimate))
		p.MedianRub, p.EstimateRub = &median, &est
	}
	return store.New(s.db).SaveCalculationResult(ctx, p)
}

// estimate — оценка по медиане аналогов: проценты складываются и применяются к медиане,
// рубли прибавляются после. Порядок фиксирован, поэтому оценка не зависит от порядка поправок.
func estimate(median float64, adj []store.CalculationAdjustmentsRow) float64 {
	pct, rub := adjustmentSums(adj)
	return median*(1+pct/100) + rub
}

// adjustmentSums — сумма процентных и сумма рублёвых поправок. Поправки хранятся с двумя
// знаками, и суммы округляются так же: иначе −0,02 − 65,32 − 34,66 даёт −99,99999999999999,
// а не −100.
func adjustmentSums(adj []store.CalculationAdjustmentsRow) (pct, rub float64) {
	for _, a := range adj {
		if a.Kind == "pct" {
			pct += a.Value
		} else {
			rub += a.Value
		}
	}
	return math.Round(pct*100) / 100, math.Round(rub*100) / 100
}

// parseAdjustment разбирает поправку из формы. Число можно писать по-русски: «−5,5», «50 000».
func parseAdjustment(name, kind, value string) (store.AddAdjustmentParams, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return store.AddAdjustmentParams{}, userError("у поправки нужно название, например «нужна покраска»")
	case !utf8.ValidString(name):
		return store.AddAdjustmentParams{}, userError("название поправки пришло не в UTF-8")
	case utf8.RuneCountInString(name) > maxNameLen:
		return store.AddAdjustmentParams{}, userError(fmt.Sprintf("название поправки длиннее %d символов", maxNameLen))
	case kind != "pct" && kind != "rub":
		return store.AddAdjustmentParams{}, userError("поправка бывает в процентах или в рублях")
	}
	s := strings.NewReplacer(" ", "", "\u00a0", "", "\u202f", "", ",", ".", "\u2212", "-").Replace(strings.TrimSpace(value))
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return store.AddAdjustmentParams{}, userError(fmt.Sprintf("величина поправки %q — не число", value))
	}
	// база хранит два знака после запятой: проверяется то, что будет сохранено
	v = math.Round(v*100) / 100
	switch {
	case v == 0:
		return store.AddAdjustmentParams{}, userError("поправка 0 ничего не меняет")
	case kind == "pct" && (v <= -100 || v > 1000):
		return store.AddAdjustmentParams{}, userError("поправка в процентах — больше −100 и не больше 1000")
	case kind == "rub" && math.Abs(v) >= 1e10:
		return store.AddAdjustmentParams{}, userError("поправка в рублях — меньше 10 млрд")
	}
	return store.AddAdjustmentParams{Name: name, Kind: kind, Value: v}, nil
}

var uuidText = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// rowKey проверяет ключ строки и приводит его к тому виду, в каком его даёт (Columns.ID)::text:
// иначе исключение молча не совпадёт ни с одной строкой.
func rowKey(src Source, key string) (string, error) {
	key = strings.TrimSpace(key)
	if src == SourceArchive {
		n, err := strconv.ParseInt(key, 10, 64)
		if err != nil || n <= 0 {
			return "", userError("неверный ключ объявления архива")
		}
		return strconv.FormatInt(n, 10), nil
	}
	key = strings.ToLower(key)
	if !uuidText.MatchString(key) {
		return "", userError("неверный ключ объявления")
	}
	return key, nil
}

func defaultCalcName(r Request) string {
	name := titleCase(r.Filter.Brand) + " " + titleCase(r.Filter.Model)
	if r.Source == SourceArchive {
		return name + " · архив"
	}
	return name + " · " + localTime(r.AsOf)
}

func calcPath(id int64, action string) string {
	p := "/calc/" + strconv.FormatInt(id, 10)
	if action != "" {
		p += "/" + action
	}
	return p
}

func pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return 0, false
	}
	return id, true
}

// failPage — ошибка сервера на странице целиком: подробности в лог, клиенту — 500.
func (s *server) failPage(w http.ResponseWriter, r *http.Request, what string, err error) {
	s.log.Error(what, "path", r.URL.Path, "err", err)
	http.Error(w, "Не удалось выполнить запрос, подробности в логе сервера.", http.StatusInternalServerError)
}

// calcSourceLabel — откуда данные расчёта: «архив» или «живые на 05.11.2026 22:30».
func calcSourceLabel(query string) string {
	vals, err := url.ParseQuery(query)
	if err != nil {
		return "?"
	}
	r, err := ParseRequest(vals)
	switch {
	case err != nil:
		return "?"
	case r.Source == SourceArchive:
		return "архив 2007–2025"
	case r.AsOf.IsZero():
		return "живые сейчас"
	}
	return "живые на " + localTime(r.AsOf)
}

func localTime(t time.Time) string { return t.In(time.Local).Format("02.01.2006 15:04") }

// adjustmentValue — «−5 %», «+50 000 ₽».
func adjustmentValue(a store.CalculationAdjustmentsRow) string {
	sign := "+"
	if a.Value < 0 {
		sign = "\u2212"
	}
	if a.Kind == "pct" {
		return sign + strings.Replace(strconv.FormatFloat(math.Abs(a.Value), 'f', -1, 64), ".", ",", 1) + "\u00a0%"
	}
	return sign + rub(math.Abs(a.Value))
}

// estimateFormula показывает, как получена оценка: медиана, затем сумма процентов, затем рубли.
func estimateFormula(v calcView) string {
	f := "медиана " + rub(v.summary.Quantiles[2])
	pct, rubs := adjustmentSums(v.adjustments)
	if pct != 0 {
		f += " " + adjustmentValue(store.CalculationAdjustmentsRow{Kind: "pct", Value: pct})
	}
	if rubs != 0 {
		f += " " + adjustmentValue(store.CalculationAdjustmentsRow{Kind: "rub", Value: rubs})
	}
	if v.nExcluded > 0 {
		f += "; исключено " + count(int64(v.nExcluded))
	}
	return f
}
