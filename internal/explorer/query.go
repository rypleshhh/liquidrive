package explorer

import (
	"context"
	"fmt"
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
	Date    string // дата для таблицы: публикация в архиве, первое появление у живых
	Age     string // возраст машины в годах: на момент публикации в архиве, на сегодня у живых
	Columns Columns
}

// Archive — архив Drom 2007–2025.
var Archive = Source{
	From: "archive.drom_listing a", URL: "a.url", Key: "NULL::bigint", Date: "a.published_on::timestamptz",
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
	var s Summary
	var qs []float64
	if err := db.QueryRow(ctx, sql, pgx.NamedArgs(q.Args)).Scan(&s.Count, &qs, &s.Mean, &s.Min, &s.Max); err != nil {
		return Summary{}, fmt.Errorf("summary: %w", err)
	}
	copy(s.Quantiles[:], qs)
	return s, nil
}

// Row — объявление в таблице выборки.
type Row struct {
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
	c := src.Columns
	sql := fmt.Sprintf(`SELECT %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s::float8, %s::float8, %s, %s
		FROM %s WHERE %s ORDER BY %s LIMIT %s`,
		src.URL, src.Key, c.Year, c.Price, c.Mileage, c.Region, c.Transmission, c.Fuel, c.Drive, c.Body,
		c.Engine, c.Power, c.Seller, src.Date, src.From, src.where(q), q.OrderBy, strconv.Itoa(limit))
	rows, err := db.Query(ctx, sql, pgx.NamedArgs(q.Args))
	if err != nil {
		return nil, fmt.Errorf("listings: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Row, error) {
		var x Row
		err := r.Scan(&x.URL, &x.ExternalID, &x.Year, &x.PriceRub, &x.MileageKm, &x.RegionCode, &x.Transmission, &x.Fuel,
			&x.Drive, &x.Body, &x.EngineVolume, &x.PowerHP, &x.Seller, &x.Date)
		return x, err
	})
	if err != nil {
		return nil, fmt.Errorf("listings: %w", err)
	}
	return out, nil
}
