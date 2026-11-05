//go:build integration

package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rypleshhh/liquidrive/internal/source/drom"
	"github.com/rypleshhh/liquidrive/internal/testdb"
)

const regionMoscow int16 = 77

func TestRecordSearchIdempotent(t *testing.T) {
	pool := testdb.New(t)
	page := searchFixture(t)
	at := now()

	recordPage(t, pool, page, at)
	first := counts(t, pool)
	recordPage(t, pool, page, at)
	second := counts(t, pool)

	if first != second {
		t.Errorf("second run changed rows: %v → %v", first, second)
	}
	want := rowCounts{listings: 20, snapshots: 20, observations: 20, events: 20}
	if first != want {
		t.Errorf("rows = %v, want %v", first, want)
	}
}

func TestRecordSearchChanges(t *testing.T) {
	pool := testdb.New(t)
	page := searchFixture(t)
	t0 := now()
	recordPage(t, pool, page, t0)

	next := searchFixture(t)
	next.Items[0] = mutate(t, next.Items[0], withPrice(next.Items[0].PriceRub-50000))
	next.Items[1] = mutate(t, next.Items[1], func(m map[string]any) { m["sold"] = true })
	outcomes := recordPage(t, pool, next, t0.Add(6*time.Hour))

	if !outcomes[0].Changed || !outcomes[1].Changed || outcomes[2].Changed {
		t.Errorf("changed flags = %v %v %v, want true true false", outcomes[0].Changed, outcomes[1].Changed, outcomes[2].Changed)
	}
	// 20 появлений + цена + статус; снимков на 2 больше — только у изменившихся
	want := rowCounts{listings: 20, snapshots: 22, observations: 40, events: 22}
	if got := counts(t, pool); got != want {
		t.Errorf("rows = %v, want %v", got, want)
	}
	var status string
	var price int64
	err := pool.QueryRow(context.Background(),
		"SELECT status, price_rub FROM listing WHERE external_id = $1", next.Items[1].ID).Scan(&status, &price)
	if err != nil || status != statusSold {
		t.Errorf("listing status = %q, err %v, want sold", status, err)
	}
}

func TestCardThenNotFound(t *testing.T) {
	pool := testdb.New(t)
	page := searchFixture(t)
	t0 := now()
	recordPage(t, pool, page, t0)

	card := cardFixture(t, "card_private.html")
	inTx(t, pool, func(tx pgx.Tx) error {
		_, err := RecordCard(context.Background(), tx, card, t0.Add(time.Minute))
		return err
	})
	var specSet bool
	var published time.Time
	err := pool.QueryRow(context.Background(),
		"SELECT vehicle_spec_id IS NOT NULL, published_on FROM listing WHERE external_id = $1", card.ID).Scan(&specSet, &published)
	if err != nil || !specSet || published.Format(time.DateOnly) != "2026-10-20" {
		t.Errorf("after card: spec=%v published=%s err=%v", specSet, published, err)
	}

	inTx(t, pool, func(tx pgx.Tx) error {
		_, err := RecordNotFound(context.Background(), tx, card.ID, t0.Add(time.Hour))
		return err
	})
	var status string
	var price int64
	err = pool.QueryRow(context.Background(),
		"SELECT status, price_rub FROM listing WHERE external_id = $1", card.ID).Scan(&status, &price)
	if err != nil || status != statusRemoved || price != card.PriceRub {
		t.Errorf("after 404: status=%q price=%d err=%v, want removed and last price %d", status, price, err, card.PriceRub)
	}
	// у карточки та же цена и пробег, что в выдаче: событий цены нет, только появление и снятие
	if got := eventKinds(t, pool, card.ID); got != "appeared,status" {
		t.Errorf("events = %s, want appeared,status", got)
	}
}

func TestReprocessRebuildsSameState(t *testing.T) {
	pool := testdb.New(t)
	t0 := now()
	recordPage(t, pool, searchFixture(t), t0)
	next := searchFixture(t)
	next.Items[0] = mutate(t, next.Items[0], withPrice(next.Items[0].PriceRub-50000))
	next.Items[1] = mutate(t, next.Items[1], withMarks(map[string]any{"type": 2}))
	next.Items[2] = mutate(t, next.Items[2], withMarks(map[string]any{"type": 13, "locationCountryId": 31}))
	for i := 3; i < len(next.Items); i++ {
		if m := next.Items[i].MileageKm; m != nil {
			next.Items[i] = mutate(t, next.Items[i], withMileage(*m+1500))
			break
		}
	}
	recordPage(t, pool, next, t0.Add(6*time.Hour))
	inTx(t, pool, func(tx pgx.Tx) error {
		_, err := RecordNotFound(context.Background(), tx, next.Items[5].ID, t0.Add(7*time.Hour))
		return err
	})
	before := dumpState(t, pool)
	// в фикстуре три новые машины, тест помечает ещё одну и одну за границей
	var newCars, abroad int
	err := pool.QueryRow(context.Background(),
		`SELECT count(*) FILTER (WHERE is_new), count(*) FILTER (WHERE location_country_id = 31) FROM listing`,
	).Scan(&newCars, &abroad)
	if err != nil || newCars != 4 || abroad != 1 {
		t.Fatalf("new = %d, abroad = %d, err %v; want 4, 1", newCars, abroad, err)
	}
	// признаки выдачи разобраны у всех объявлений фикстуры; у новых машин Drom вместо привода
	// показывает цвет, поэтому привод у них может быть пустым
	var missing int
	err = pool.QueryRow(context.Background(), `SELECT count(*) FROM listing
		WHERE transmission IS NULL OR fuel IS NULL OR body IS NULL OR engine_volume_l IS NULL
		   OR seller IS NULL OR (drive IS NULL AND NOT is_new)`).Scan(&missing)
	if err != nil || missing != 0 {
		t.Fatalf("listings without search attributes = %d, err %v", missing, err)
	}

	exec(t, pool, "DELETE FROM listing_event")
	exec(t, pool, "DELETE FROM listing_state")
	exec(t, pool, "UPDATE listing_observation SET status = 'active', price_rub = NULL, mileage_km = NULL")
	exec(t, pool, `UPDATE listing SET status = 'active', price_rub = NULL, mileage_km = NULL,
		is_new = false, location_country_id = NULL, transmission = NULL, fuel = NULL, drive = NULL,
		body = NULL, engine_volume_l = NULL, power_hp = NULL, seller = NULL`)

	stats, err := Reprocess(context.Background(), pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("Reprocess: %v", err)
	}
	if stats.Listings != 20 || stats.Observations != 41 {
		t.Errorf("stats = %+v, want 20 listings, 41 observations", stats)
	}
	if after := dumpState(t, pool); after != before {
		t.Errorf("state differs after reprocess\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestRepostCandidate(t *testing.T) {
	pool := testdb.New(t)
	t0 := now()
	page := searchFixture(t)
	recordPage(t, pool, page, t0)
	original := cardFixture(t, "card_private.html")
	inTx(t, pool, func(tx pgx.Tx) error {
		if _, err := RecordCard(context.Background(), tx, original, t0.Add(time.Minute)); err != nil {
			return err
		}
		_, err := RecordNotFound(context.Background(), tx, original.ID, t0.Add(24*time.Hour))
		return err
	})

	// та же машина под новым id: пробег вырос на 400 км
	relisted := mutate(t, page.Items[0], func(m map[string]any) {
		m["bullId"], m["url"] = 999000001, "https://auto.drom.ru/moscow/lada/vesta/999000001.html"
	})
	relisted = mutate(t, relisted, withMileage(*relisted.MileageKm+400))
	// снимок карточки остаётся от оригинала: reprocess в этом тесте не запускается
	card := original
	card.ID, card.MileageKm = relisted.ID, relisted.MileageKm
	inTx(t, pool, func(tx pgx.Tx) error {
		at := t0.Add(48 * time.Hour)
		if _, err := RecordSearchItem(context.Background(), tx, regionMoscow, relisted, at); err != nil {
			return err
		}
		_, err := RecordCard(context.Background(), tx, card, at.Add(time.Minute))
		return err
	})

	var candidate int64
	err := pool.QueryRow(context.Background(), `
		SELECT o.external_id FROM listing l JOIN listing o ON o.id = l.repost_candidate_of
		WHERE l.external_id = $1`, relisted.ID).Scan(&candidate)
	if err != nil || candidate != original.ID {
		t.Errorf("repost candidate = %d, err %v, want %d", candidate, err, original.ID)
	}
}

// mutate меняет объявление так, как его поменял бы Drom: правится исходный JSON,
// и объект разбирается заново. Иначе снимок и состояние разойдутся.
func mutate(t *testing.T, item drom.SearchItem, f func(map[string]any)) drom.SearchItem {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(item.Raw, &m); err != nil {
		t.Fatalf("mutate: %v", err)
	}
	f(m)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("mutate: %v", err)
	}
	out, err := drom.ParseSearchItem(raw)
	if err != nil {
		t.Fatalf("mutate: %v", err)
	}
	return out
}

func withPrice(price int64) func(map[string]any) {
	return func(m map[string]any) { m["price"] = price }
}

func withMarks(marks ...map[string]any) func(map[string]any) {
	return func(m map[string]any) {
		list := make([]any, len(marks))
		for i, mark := range marks {
			list[i] = mark
		}
		m["marks"] = list
	}
}

func withMileage(km int) func(map[string]any) {
	return func(m map[string]any) {
		for _, a := range m["attributes"].([]any) {
			attr := a.(map[string]any)
			if s, ok := attr["payload"].(string); ok && strings.HasSuffix(s, "км") {
				attr["payload"] = fmt.Sprintf("%d км", km)
			}
		}
	}
}

type rowCounts struct{ listings, snapshots, observations, events int }

func counts(t *testing.T, pool *pgxpool.Pool) rowCounts {
	t.Helper()
	var c rowCounts
	err := pool.QueryRow(context.Background(), `SELECT
		(SELECT count(*) FROM listing), (SELECT count(*) FROM raw_snapshot),
		(SELECT count(*) FROM listing_observation), (SELECT count(*) FROM listing_event)`).
		Scan(&c.listings, &c.snapshots, &c.observations, &c.events)
	if err != nil {
		t.Fatalf("counts: %v", err)
	}
	return c
}

// dumpState — всё производное в текстовом виде: события, состояние наблюдений и объявлений.
func dumpState(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var b strings.Builder
	for _, q := range []string{
		`SELECT l.external_id, e.observed_at, e.kind, coalesce(e.old_value, ''), coalesce(e.new_value, '')
		 FROM listing_event e JOIN listing l ON l.id = e.listing_id ORDER BY 1, 2, 3`,
		`SELECT l.external_id, o.observed_at, o.kind, o.status, coalesce(o.price_rub, -1), coalesce(o.mileage_km, -1)
		 FROM listing_observation o JOIN listing l ON l.id = o.listing_id ORDER BY 1, 2, 3`,
		`SELECT external_id, status, coalesce(price_rub, -1), coalesce(mileage_km, -1), is_new,
		        coalesce(location_country_id, -1), coalesce(transmission, '-'), coalesce(fuel, '-'),
		        coalesce(drive, '-'), coalesce(body, '-'), coalesce(engine_volume_l, -1),
		        coalesce(power_hp, -1), coalesce(seller, '-')
		 FROM listing ORDER BY 1`,
		`SELECT l.external_id, lower(s.valid_during), coalesce(upper(s.valid_during)::text, 'open'),
		        s.status, coalesce(s.price_rub, -1), coalesce(s.mileage_km, -1)
		 FROM listing_state s JOIN listing l ON l.id = s.listing_id ORDER BY 1, 2`,
	} {
		rows, err := pool.Query(context.Background(), q)
		if err != nil {
			t.Fatalf("dump: %v", err)
		}
		for rows.Next() {
			vals, err := rows.Values()
			if err != nil {
				t.Fatalf("dump row: %v", err)
			}
			fmt.Fprintln(&b, vals...)
		}
		rows.Close()
	}
	return b.String()
}

func eventKinds(t *testing.T, pool *pgxpool.Pool, externalID int64) string {
	t.Helper()
	var kinds string
	err := pool.QueryRow(context.Background(), `
		SELECT string_agg(e.kind, ',' ORDER BY e.observed_at, e.kind)
		FROM listing_event e JOIN listing l ON l.id = e.listing_id WHERE l.external_id = $1`, externalID).Scan(&kinds)
	if err != nil {
		t.Fatalf("event kinds: %v", err)
	}
	return kinds
}

func recordPage(t *testing.T, pool *pgxpool.Pool, page drom.SearchPage, at time.Time) []Outcome {
	t.Helper()
	var out []Outcome
	inTx(t, pool, func(tx pgx.Tx) error {
		out = out[:0]
		for _, item := range page.Items {
			o, err := RecordSearchItem(context.Background(), tx, regionMoscow, item, at)
			if err != nil {
				return err
			}
			out = append(out, o)
		}
		return nil
	})
	return out
}

func inTx(t *testing.T, pool *pgxpool.Pool, f func(pgx.Tx) error) {
	t.Helper()
	if err := pgx.BeginFunc(context.Background(), pool, f); err != nil {
		t.Fatalf("tx: %v", err)
	}
}

func exec(t *testing.T, pool *pgxpool.Pool, sql string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func searchFixture(t *testing.T) drom.SearchPage {
	t.Helper()
	page, err := drom.ParseSearch(readFixture(t, "search_page1.html"))
	if err != nil {
		t.Fatalf("parse search fixture: %v", err)
	}
	return page
}

func cardFixture(t *testing.T, name string) drom.Card {
	t.Helper()
	card, err := drom.ParseCard(readFixture(t, name))
	if err != nil {
		t.Fatalf("parse card fixture: %v", err)
	}
	return card
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "source", "drom", "testdata", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return b
}

// now: партиции наблюдений создаются от текущего месяца, поэтому время в тестах относительное.
// Точность до микросекунд, как в timestamptz.
func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

func TestStatesOutOfOrder(t *testing.T) {
	pool := testdb.New(t)
	t0 := now()
	page := searchFixture(t)
	price := page.Items[0].PriceRub
	withItem0Price := func(p int64) drom.SearchPage {
		next := searchFixture(t)
		next.Items[0] = mutate(t, next.Items[0], withPrice(p))
		return next
	}
	recordPage(t, pool, page, t0)
	recordPage(t, pool, withItem0Price(price-100000), t0.Add(12*time.Hour))
	// проверка в середине записана последней, например задача на карточку отработала с опозданием
	recordPage(t, pool, withItem0Price(price-50000), t0.Add(6*time.Hour))

	type row struct {
		from  time.Time
		open  bool
		price int64
	}
	rows, err := pool.Query(context.Background(), `
		SELECT lower(s.valid_during), upper_inf(s.valid_during), s.price_rub
		FROM listing_state s JOIN listing l ON l.id = s.listing_id
		WHERE l.external_id = $1 ORDER BY 1`, page.Items[0].ID)
	if err != nil {
		t.Fatalf("query states: %v", err)
	}
	got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.from, &x.open, &x.price)
	})
	if err != nil {
		t.Fatalf("collect states: %v", err)
	}
	want := []row{
		{t0, false, price},
		{t0.Add(6 * time.Hour), false, price - 50000},
		{t0.Add(12 * time.Hour), true, price - 100000},
	}
	if len(got) != len(want) {
		t.Fatalf("states = %+v, want %+v", got, want)
	}
	for i := range want {
		if !got[i].from.Equal(want[i].from) || got[i].open != want[i].open || got[i].price != want[i].price {
			t.Errorf("state %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	// открытый интервал всегда совпадает с текущим состоянием объявления
	var mismatched int
	err = pool.QueryRow(context.Background(), `
		SELECT count(*) FROM listing l
		LEFT JOIN listing_state s ON s.listing_id = l.id AND upper_inf(s.valid_during)
		WHERE s.listing_id IS NULL OR s.status <> l.status
		   OR s.price_rub IS DISTINCT FROM l.price_rub OR s.mileage_km IS DISTINCT FROM l.mileage_km`).Scan(&mismatched)
	if err != nil || mismatched != 0 {
		t.Errorf("listings whose open state differs from listing = %d, err %v", mismatched, err)
	}

	// рынок на дату: на t0+7ч объявление стоит уже по второй цене
	var priceAt int64
	err = pool.QueryRow(context.Background(), `
		SELECT s.price_rub FROM listing_state s JOIN listing l ON l.id = s.listing_id
		WHERE l.external_id = $1 AND s.valid_during @> $2::timestamptz`,
		page.Items[0].ID, t0.Add(7*time.Hour)).Scan(&priceAt)
	if err != nil || priceAt != price-50000 {
		t.Errorf("price at t0+7h = %d, err %v; want %d", priceAt, err, price-50000)
	}
}
