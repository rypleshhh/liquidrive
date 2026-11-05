//go:build integration

package explorer_test

import (
	"context"
	"testing"

	"github.com/rypleshhh/liquidrive/internal/explorer"
	"github.com/rypleshhh/liquidrive/internal/testdb"
)

// Флаги исключения (New, Abroad, Imputed) — условия «исключить, если истинно». Выражение,
// которое бывает NULL, после NOT выбросило бы строку молча, поэтому NULL быть не должно.
func TestExclusionFlagsAreNeverNull(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	for _, sql := range []string{`
		INSERT INTO archive.drom_listing (row_num, external_id, url, city_slug, brand_slug, model_slug, name, year,
		                                  published_on, price_rub, city, region, region_code, macro_region,
		                                  no_reference_config, imputed)
		SELECT g, g, 'https://auto.drom.ru/x/' || g || '.html', 'moscow', 'lada', 'vesta', 'Lada Vesta', 2020,
		       DATE '2024-05-01', 1000000, 'Москва', 'Москва', CASE WHEN g = 4 THEN NULL ELSE 77 END, 'ЦФО', false,
		       (ARRAY[NULL, '{}', '{transmission}', '{color}'])[1 + g % 4]::text[]
		FROM generate_series(1, 8) g`, `
		INSERT INTO listing (source_id, external_id, url, brand_slug, model_slug, region_code, year, status,
		                     price_rub, first_seen_at, last_seen_at, is_new, location_country_id)
		VALUES (1, 1, 'https://auto.drom.ru/x/1.html', 'lada', 'vesta', 16, 2020, 'active', 900000, now(), now(), false, NULL),
		       (1, 2, 'https://auto.drom.ru/x/2.html', 'lada', 'vesta', 16, 2025, 'active', 1900000, now(), now(), true, 31)`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	for _, src := range []struct {
		name, from string
		cols       explorer.Columns
	}{
		{"archive", "archive.drom_listing a", explorer.ArchiveColumns},
		{"live", "listing l", explorer.LiveColumns},
	} {
		for flag, expr := range map[string]string{"New": src.cols.New, "Abroad": src.cols.Abroad, "Imputed": src.cols.Imputed} {
			if expr == "" {
				continue
			}
			var nulls int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+src.from+" WHERE ("+expr+") IS NULL").Scan(&nulls); err != nil {
				t.Fatalf("%s.%s: %v", src.name, flag, err)
			}
			if nulls != 0 {
				t.Errorf("%s.%s is NULL for %d rows: %s", src.name, flag, nulls, expr)
			}
		}
	}

	// imputed NULL, {} и {color} — не достроенные признаки; {transmission} — достроенные (g = 2, 6)
	var kept int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM archive.drom_listing a WHERE NOT ("+explorer.ArchiveColumns.Imputed+")").Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 6 {
		t.Errorf("rows without imputed features = %d, want 6", kept)
	}
}
