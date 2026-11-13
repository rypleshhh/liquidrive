package explorer

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// Point — объявление на графике «цена — пробег».
type Point struct {
	MileageKm int32
	PriceRub  int64
	Dealer    bool
}

// Points — не больше limit объявлений выборки с известным пробегом. Выборка детерминирована
// (порядок по хэшу ключа), поэтому график не прыгает при обновлении страницы.
func Points(ctx context.Context, db DB, src Source, q Query, limit int) ([]Point, error) {
	c := src.Columns
	sql := fmt.Sprintf(`SELECT %s, %s, coalesce(%s = 'dealer', false) FROM %s
		WHERE %s AND %s IS NOT NULL ORDER BY hashtext(%s::text) LIMIT %s`,
		c.Mileage, c.Price, c.Seller, src.From, src.where(q), c.Mileage, c.ID, strconv.Itoa(limit))
	args, err := src.args(q)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, sql, args)
	if err != nil {
		return nil, fmt.Errorf("points: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Point, error) {
		var p Point
		return p, r.Scan(&p.MileageKm, &p.PriceRub, &p.Dealer)
	})
	if err != nil {
		return nil, fmt.Errorf("points: %w", err)
	}
	return out, nil
}

// AgeBox — распределение цены у машин одного возраста: 5, 25, 50, 75, 95 %.
type AgeBox struct {
	Age   int
	Count int64
	Q     [5]float64
}

// AgeBoxes — цена по возрасту машины, от 0 до 40 лет.
func AgeBoxes(ctx context.Context, db DB, src Source, q Query) ([]AgeBox, error) {
	sql := fmt.Sprintf(`SELECT age, count(*),
		percentile_cont(ARRAY[0.05, 0.25, 0.5, 0.75, 0.95]) WITHIN GROUP (ORDER BY price)
		FROM (SELECT %s AS age, %s AS price FROM %s WHERE %s) s
		WHERE age BETWEEN 0 AND 40
		GROUP BY age ORDER BY age`, src.Age, src.Columns.Price, src.From, src.where(q))
	args, err := src.args(q)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, sql, args)
	if err != nil {
		return nil, fmt.Errorf("age boxes: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (AgeBox, error) {
		var b AgeBox
		var qs []float64
		err := r.Scan(&b.Age, &b.Count, &qs)
		copy(b.Q[:], qs)
		return b, err
	})
	if err != nil {
		return nil, fmt.Errorf("age boxes: %w", err)
	}
	return out, nil
}

// Histogram — распределение цены корзинами одинаковой ширины между 1-м и 99-м перцентилем:
// хвосты с опечатками иначе растянули бы шкалу. Частники и дилеры считаются отдельно.
type Histogram struct {
	From, Width     float64
	Private, Dealer []int64
}

// PriceHistogram строит гистограмму цены на buckets корзин. Пустая выборка — пустая гистограмма.
func PriceHistogram(ctx context.Context, db DB, src Source, q Query, buckets int) (Histogram, error) {
	c := src.Columns
	n := strconv.Itoa(buckets)
	sql := fmt.Sprintf(`WITH s AS (
			SELECT %s AS price, coalesce(%s = 'dealer', false) AS dealer FROM %s WHERE %s
		), b AS (
			SELECT percentile_disc(0.01) WITHIN GROUP (ORDER BY price) AS lo,
			       percentile_disc(0.99) WITHIN GROUP (ORDER BY price) AS hi
			FROM s
		)
		SELECT width_bucket(s.price, b.lo, b.hi + 1, %s), b.lo, b.hi,
		       count(*) FILTER (WHERE NOT s.dealer), count(*) FILTER (WHERE s.dealer)
		FROM s, b
		WHERE s.price BETWEEN b.lo AND b.hi
		GROUP BY 1, 2, 3 ORDER BY 1`, c.Price, c.Seller, src.From, src.where(q), n)
	args, err := src.args(q)
	if err != nil {
		return Histogram{}, err
	}
	rows, err := db.Query(ctx, sql, args)
	if err != nil {
		return Histogram{}, fmt.Errorf("histogram: %w", err)
	}
	defer rows.Close()
	h := Histogram{Private: make([]int64, buckets), Dealer: make([]int64, buckets)}
	for rows.Next() {
		var bucket int
		var lo, hi, private, dealer int64
		if err := rows.Scan(&bucket, &lo, &hi, &private, &dealer); err != nil {
			return Histogram{}, fmt.Errorf("histogram: %w", err)
		}
		h.From, h.Width = float64(lo), float64(hi+1-lo)/float64(buckets)
		h.Private[bucket-1], h.Dealer[bucket-1] = private, dealer
	}
	if err := rows.Err(); err != nil {
		return Histogram{}, fmt.Errorf("histogram: %w", err)
	}
	return h, nil
}
