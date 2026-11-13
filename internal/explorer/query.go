package explorer

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// DB — то, что нужно запросам Explorer от пула соединений.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Source — откуда читается выборка: таблица, обязательное условие и названия колонок.
type Source struct {
	From    string // таблица с псевдонимом, которого ждут Columns
	Base    string // условие, которое действует всегда; пусто — нет
	URL     string // адрес объявления
	Key     string // id объявления Drom для страницы истории; NULL — страницы нет (архив)
	Date    string // дата для таблицы: публикация в архиве, первое появление у живых; печатается без перевода пояса
	Age     string // возраст машины в годах: на момент публикации в архиве, на сегодня у живых
	Columns Columns
	Args    map[string]any // значения параметров из Base и Age; имена начинаются с src_
}

// LiveAsOf — живые объявления, активные в момент at: «рынок на дату». Цена и пробег берутся
// из интервала состояния, действовавшего в этот момент.
func LiveAsOf(at time.Time) Source {
	return Source{
		From: "listing l JOIN listing_state s ON s.listing_id = l.id",
		Base: "s.valid_during @> @src_at::timestamptz AND s.status = 'active'",
		URL:  "l.url", Key: "l.external_id", Date: "l.first_seen_at",
		Age:     "(extract(year FROM @src_at::timestamptz)::int - l.year)",
		Columns: LiveAsOfColumns,
		Args:    map[string]any{"src_at": at},
	}
}

// args объединяет параметры источника и выборки. Совпадение имён — ошибка: иначе одно
// значение молча подменило бы другое.
func (s Source) args(q Query) (pgx.NamedArgs, error) {
	out := make(pgx.NamedArgs, len(s.Args)+len(q.Args))
	for k, v := range s.Args {
		out[k] = v
	}
	for k, v := range q.Args {
		if _, dup := out[k]; dup {
			return nil, fmt.Errorf("query parameter %q clashes with the source parameter", k)
		}
		out[k] = v
	}
	return out, nil
}

// Without — источник без строк с ключами keys (Columns.ID текстом): аналоги, исключённые
// из расчёта. Исходный источник не меняется.
func (s Source) Without(keys []string) Source {
	if len(keys) == 0 {
		return s
	}
	return s.and("("+s.Columns.ID+")::text <> ALL(@src_without::text[])", "src_without", keys)
}

// Only — только строки с ключами keys: исключённые аналоги для списка «вернуть».
func (s Source) Only(keys []string) Source {
	return s.and("("+s.Columns.ID+")::text = ANY(@src_only::text[])", "src_only", keys)
}

func (s Source) and(cond, param string, value any) Source {
	if s.Base != "" {
		cond = s.Base + " AND " + cond
	}
	args := make(map[string]any, len(s.Args)+1)
	maps.Copy(args, s.Args)
	args[param] = value
	s.Base, s.Args = cond, args
	return s
}

// Archive — архив Drom 2007–2025.
var Archive = Source{
	// Дата публикации календарная: timestamp без пояса приходит в Go полуночью UTC и печатается
	// как есть. Через timestamptz она стала бы полуночью пояса сеанса и могла бы съехать на день
	// при печати в поясе процесса.
	From: "archive.drom_listing a", URL: "a.url", Key: "NULL::bigint", Date: "a.published_on::timestamp",
	Age: "(extract(year FROM a.published_on)::int - a.year)", Columns: ArchiveColumns,
}

// Live — живые объявления, активные сейчас.
var Live = Source{
	From: "listing l", Base: "l.status = 'active'", URL: "l.url", Key: "l.external_id", Date: "l.first_seen_at",
	Age: "(extract(year FROM now())::int - l.year)", Columns: LiveColumns,
}

func (s Source) where(q Query) string {
	switch {
	case s.Base == "" && q.Where == "":
		return "true"
	case s.Base == "":
		return q.Where
	case q.Where == "":
		return s.Base
	default:
		return s.Base + " AND " + q.Where
	}
}

// Summary — сводка цены по выборке.
type Summary struct {
	Count     int64
	Quantiles [5]float64 // 10, 25, 50, 75, 90 %
	Mean      float64
	Min, Max  int64
}

// Summarize считает сводку цены. Пустая выборка — Count = 0, остальное нулевое.
func Summarize(ctx context.Context, db DB, src Source, q Query) (Summary, error) {
	c := src.Columns
	sql := fmt.Sprintf(`SELECT count(*),
		coalesce(percentile_cont(ARRAY[0.1, 0.25, 0.5, 0.75, 0.9]) WITHIN GROUP (ORDER BY %[1]s), '{0,0,0,0,0}'),
		coalesce(avg(%[1]s), 0)::float8, coalesce(min(%[1]s), 0), coalesce(max(%[1]s), 0)
		FROM %[2]s WHERE %[3]s`, c.Price, src.From, src.where(q))
	args, err := src.args(q)
	if err != nil {
		return Summary{}, err
	}
	var s Summary
	var qs []float64
	if err := db.QueryRow(ctx, sql, args).Scan(&s.Count, &qs, &s.Mean, &s.Min, &s.Max); err != nil {
		return Summary{}, fmt.Errorf("summary: %w", err)
	}
	copy(s.Quantiles[:], qs)
	return s, nil
}

// Row — объявление в таблице выборки.
type Row struct {
	ID           string // Columns.ID текстом: ключ для исключения из расчёта
	URL          string
	ExternalID   *int64 // есть только у живых объявлений
	Year         *int16
	PriceRub     int64
	MileageKm    *int32
	RegionCode   *int16
	Transmission *string
	Fuel         *string
	Drive        *string
	Body         *string
	EngineVolume *float64
	PowerHP      *float64
	Seller       *string
	Date         time.Time
}

// Listings возвращает первые limit объявлений выборки в порядке q.OrderBy.
func Listings(ctx context.Context, db DB, src Source, q Query, limit int) ([]Row, error) {
	var out []Row
	err := EachListing(ctx, db, src, q, limit, func(r Row) error {
		out = append(out, r)
		return nil
	})
	return out, err
}

// EachListing передаёт объявления выборки в fn по одному, не собирая их в памяти: так
// выгружается CSV на десятки тысяч строк.
func EachListing(ctx context.Context, db DB, src Source, q Query, limit int, fn func(Row) error) error {
	c := src.Columns
	sql := fmt.Sprintf(`SELECT (%s)::text, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s::float8, %s::float8, %s, %s
		FROM %s WHERE %s ORDER BY %s LIMIT %s`,
		c.ID, src.URL, src.Key, c.Year, c.Price, c.Mileage, c.Region, c.Transmission, c.Fuel, c.Drive, c.Body,
		c.Engine, c.Power, c.Seller, src.Date, src.From, src.where(q), q.OrderBy, strconv.Itoa(limit))
	args, err := src.args(q)
	if err != nil {
		return err
	}
	rows, err := db.Query(ctx, sql, args)
	if err != nil {
		return fmt.Errorf("listings: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var x Row
		err := rows.Scan(&x.ID, &x.URL, &x.ExternalID, &x.Year, &x.PriceRub, &x.MileageKm, &x.RegionCode, &x.Transmission,
			&x.Fuel, &x.Drive, &x.Body, &x.EngineVolume, &x.PowerHP, &x.Seller, &x.Date)
		if err != nil {
			return fmt.Errorf("listings: %w", err)
		}
		if err := fn(x); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("listings: %w", err)
	}
	return nil
}
