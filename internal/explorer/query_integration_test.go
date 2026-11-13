//go:build integration

package explorer_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/rypleshhh/liquidrive/internal/explorer"
	"github.com/rypleshhh/liquidrive/internal/testdb"
)

// Дата публикации архива календарная: от часового пояса сеанса базы она не зависит.
func TestArchiveDateIsCalendar(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `
		INSERT INTO archive.drom_listing (row_num, external_id, url, city_slug, brand_slug, model_slug, name, year,
		                                  published_on, price_rub, city, region, region_code, macro_region,
		                                  no_reference_config)
		VALUES (1, 1, 'https://auto.drom.ru/x/1.html', 'moscow', 'lada', 'vesta', 'Lada Vesta', 2020,
		        DATE '2024-05-01', 1000000, 'Москва', 'Москва', 77, 'ЦФО', false)`)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	q := explorer.Query{Where: "a.model_slug = @model", OrderBy: "a.row_num", Args: map[string]any{"model": "vesta"}}
	for _, tz := range []string{"Pacific/Kiritimati", "America/Los_Angeles", "UTC"} {
		if _, err := conn.Exec(ctx, "SELECT set_config('TimeZone', $1, false)", tz); err != nil {
			t.Fatal(err)
		}
		rows, err := explorer.Listings(ctx, conn, explorer.Archive, q, 1)
		if err != nil || len(rows) != 1 {
			t.Fatalf("Listings: %v, %d rows", err, len(rows))
		}
		if got := rows[0].Date.Format(time.DateOnly); got != "2024-05-01" {
			t.Errorf("session time zone %s: date %s, want 2024-05-01", tz, got)
		}
	}
}

// «Рынок на дату»: в выборку попадают объявления, активные в момент at, с ценой того момента.
func TestLiveAsOf(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	t0 := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	t1, t2 := t0.Add(48*time.Hour), t0.Add(96*time.Hour)
	// 1: активно с t0 по 1 000 000, с t1 — 900 000, с t2 продано;
	// 2: активно с t1; 3: другая модель, активно всё время.
	_, err := pool.Exec(ctx, `
		INSERT INTO listing (source_id, external_id, url, brand_slug, model_slug, region_code, year, status,
		                     price_rub, first_seen_at, last_seen_at)
		VALUES (1, 1, 'https://auto.drom.ru/kazan/lada/vesta/1.html', 'lada', 'vesta', 16, 2020, 'sold', 900000, $1, $3),
		       (1, 2, 'https://auto.drom.ru/kazan/lada/vesta/2.html', 'lada', 'vesta', 16, 2021, 'active', 1200000, $2, $3),
		       (1, 3, 'https://auto.drom.ru/kazan/lada/granta/3.html', 'lada', 'granta', 16, 2019, 'active', 700000, $1, $3)`,
		t0, t1, t2)
	if err != nil {
		t.Fatalf("seed listings: %v", err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO listing_state (listing_id, valid_during, status, price_rub, mileage_km)
		SELECT l.id, s.during, s.status, s.price, s.mileage
		FROM listing l JOIN (VALUES
			(1, tstzrange($1, $2), 'active', 1000000, 50000),
			(1, tstzrange($2, $3), 'active', 900000, 50000),
			(1, tstzrange($3, NULL), 'sold', 900000, 50000),
			(2, tstzrange($2, NULL), 'active', 1200000, 30000),
			(3, tstzrange($1, NULL), 'active', 700000, 80000)
		) s(ext, during, status, price, mileage) ON s.ext = l.external_id`, t0, t1, t2)
	if err != nil {
		t.Fatalf("seed states: %v", err)
	}
	vesta := explorer.Query{
		Where:   "l.brand_slug = @brand AND l.model_slug = @model",
		OrderBy: "s.price_rub, l.id",
		Args:    map[string]any{"brand": "lada", "model": "vesta"},
	}

	for _, tc := range []struct {
		name   string
		at     time.Time
		prices []int64
	}{
		{"before any data", t0.Add(-time.Hour), nil},
		{"first interval", t0.Add(time.Hour), []int64{1000000}},
		{"lower bound is inclusive", t1, []int64{900000, 1200000}},
		{"just before the sale", t2.Add(-time.Second), []int64{900000, 1200000}},
		{"after the sale", t2, []int64{1200000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := explorer.LiveAsOf(tc.at)
			rows, err := explorer.Listings(ctx, pool, src, vesta, 10)
			if err != nil {
				t.Fatalf("Listings: %v", err)
			}
			var got []int64
			for _, r := range rows {
				got = append(got, r.PriceRub)
			}
			if !slices.Equal(got, tc.prices) {
				t.Errorf("prices = %v, want %v", got, tc.prices)
			}
			sum, err := explorer.Summarize(ctx, pool, src, vesta)
			if err != nil {
				t.Fatalf("Summarize: %v", err)
			}
			if sum.Count != int64(len(tc.prices)) {
				t.Errorf("Count = %d, want %d", sum.Count, len(tc.prices))
			}
		})
	}

	// графики собираются из того же источника; возраст считается на год момента at
	src := explorer.LiveAsOf(t1)
	points, err := explorer.Points(ctx, pool, src, vesta, 100)
	if err != nil || len(points) != 2 {
		t.Fatalf("Points: %d, %v; want 2", len(points), err)
	}
	boxes, err := explorer.AgeBoxes(ctx, pool, src, vesta)
	if err != nil || len(boxes) != 2 || boxes[0].Age != 5 || boxes[1].Age != 6 {
		t.Errorf("AgeBoxes: %+v, %v; want ages 5 and 6", boxes, err)
	}
	if _, err := explorer.PriceHistogram(ctx, pool, src, vesta, 10); err != nil {
		t.Errorf("PriceHistogram: %v", err)
	}
}
