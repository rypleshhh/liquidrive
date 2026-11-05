//go:build integration

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rypleshhh/liquidrive/internal/testdb"
)

func TestExplorerHTTP(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `
		INSERT INTO archive.drom_listing (row_num, external_id, url, city_slug, brand_slug, model_slug, name, year,
		                                  published_on, price_rub, city, region, region_code, macro_region,
		                                  no_reference_config, transmission)
		SELECT g, g, 'https://auto.drom.ru/moscow/toyota/camry/' || g || '.html', 'moscow', 'toyota', 'camry',
		       'Toyota Camry', 2019, DATE '2024-05-01', 2000000 + g * 10000, 'Москва', 'Москва', 77, 'ЦФО',
		       false, 'automatic'
		FROM generate_series(1, 5) g;
		INSERT INTO listing (source_id, external_id, url, brand_slug, model_slug, region_code, year, status,
		                     price_rub, first_seen_at, last_seen_at)
		VALUES (1, 1, 'javascript:alert(1)', 'lada', 'vesta', 16, 2020, 'active', 900000, '2026-09-01 00:00+03', now()),
		       (1, 2, 'https://auto.drom.ru/kazan/lada/vesta/2.html', 'lada', 'vesta', 16, 2020, 'sold', 950000,
		        '2026-09-15 00:00+03', now())`)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	h, err := New(ctx, pool, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	get := func(path string, header ...string) (int, http.Header, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, string(body)
	}

	code, hdr, body := get("/explorer?src=archive&model=toyota/camry")
	if code != 200 || !strings.Contains(body, `<form id="filters"`) ||
		!strings.Contains(body, `/explorer/summary?model=toyota%2Fcamry&amp;src=archive`) {
		t.Errorf("page: %d\n%s", code, body)
	}
	if !strings.Contains(hdr.Get("Content-Security-Policy"), "default-src 'self'") {
		t.Errorf("CSP = %q", hdr.Get("Content-Security-Policy"))
	}
	// подсказка моделей собрана из архива и живых данных
	for _, m := range []string{"toyota/camry", "lada/vesta"} {
		if !strings.Contains(body, `<option value="`+m+`">`) {
			t.Errorf("model %s missing in datalist", m)
		}
	}

	// восстановление истории HTMX («назад» без снимка) заменяет body: нужна вся страница
	_, _, body = get("/explorer?src=archive&model=toyota/camry", "HX-Request", "true", "HX-History-Restore-Request", "true")
	if !strings.Contains(body, `<form id="filters"`) {
		t.Errorf("history restore must get the whole page, got:\n%.200s", body)
	}

	_, _, body = get("/explorer?src=archive&model=toyota/camry", "HX-Request", "true")
	if !strings.HasPrefix(body, `<section id="results">`) {
		t.Errorf("HTMX request must get only the results container, got:\n%.200s", body)
	}

	_, _, body = get("/explorer/summary?src=archive&model=toyota/camry")
	if !strings.Contains(body, "<strong>5</strong>") || !strings.Contains(body, "2\u00a0030\u00a0000\u00a0₽") {
		t.Errorf("archive summary: want 5 listings, median 2 030 000:\n%s", body)
	}

	// живые: только активные; ссылка не с Drom не попадает в href
	_, _, body = get("/explorer/table?src=live&model=lada/vesta")
	if strings.Count(body, "<tr>") != 2 || strings.Contains(body, "javascript:") {
		t.Errorf("live table: want header + 1 active row, no javascript: link:\n%s", body)
	}

	_, _, body = get("/explorer/summary?src=live&model=lada/vesta&year_from=abc")
	if !strings.Contains(body, `class="error"`) {
		t.Errorf("bad filter must render an error block:\n%s", body)
	}

	_, _, body = get("/explorer/charts?src=archive&model=toyota/camry")
	if strings.Count(body, `class="chart" data-option=`) != 3 || !strings.Contains(body, "&#34;boxplot&#34;") {
		t.Errorf("charts: want 3 charts with a boxplot: %.500s", body)
	}

	code, _, body = get("/listing/2")
	if code != 200 || !strings.Contains(body, "Lada Vesta, 2020") || !strings.Contains(body, "продано") {
		t.Errorf("listing page: %d: %.500s", code, body)
	}
	if _, _, body = get("/listing/1"); strings.Contains(body, "javascript:") {
		t.Errorf("listing page must not link to javascript: URL")
	}
	if code, _, _ := get("/listing/999"); code != 404 {
		t.Errorf("unknown listing: %d, want 404", code)
	}

	if code, _, _ := get("/static/vendor/nope.js"); code != 404 {
		t.Errorf("unknown static: %d, want 404", code)
	}

	// CSV: BOM, «;», заголовок и строка на объявление; чужая ссылка не попадает в файл
	code, hdr, body = get("/explorer/export.csv?src=archive&model=toyota/camry")
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	if code != 200 || hdr.Get("Content-Type") != "text/csv; charset=utf-8" ||
		!strings.HasPrefix(body, "\uFEFFid_drom;url;год;цена_руб;") || len(lines) != 6 ||
		lines[1] != ";https://auto.drom.ru/moscow/toyota/camry/1.html;2019;2010000;;Москва;автомат;;;;;;;2024-05-01" {
		t.Errorf("archive csv: %d %q\n%s", code, hdr.Get("Content-Type"), body)
	}
	_, _, body = get("/explorer/export.csv?src=live&model=lada/vesta")
	if lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n"); len(lines) != 2 || !strings.HasPrefix(lines[1], "1;;2020;900000;") {
		t.Errorf("live csv: want 1 row without the javascript: link:\n%s", body)
	}
	// ошибка в выборке — 400 с текстом, а не HTML под именем .csv
	code, hdr, body = get("/explorer/export.csv?src=live&model=lada/vesta&year_from=abc")
	if code != 400 || strings.HasPrefix(hdr.Get("Content-Type"), "text/csv") || !strings.Contains(body, "year_from") {
		t.Errorf("bad csv request: %d %q %q", code, hdr.Get("Content-Type"), body)
	}

	// рынок на дату: состояние из listing_state, а не текущее из listing
	_, err = pool.Exec(ctx, `
		INSERT INTO listing_state (listing_id, valid_during, status, price_rub)
		SELECT id, tstzrange(timestamptz '2026-10-01 00:00+03', NULL), 'active', 850000
		FROM listing WHERE external_id = 2`)
	if err != nil {
		t.Fatalf("seed states: %v", err)
	}
	_, _, body = get("/explorer/table?src=live&model=lada/vesta&at=2026-10-02T12:00")
	if strings.Count(body, "<tr>") != 2 || !strings.Contains(body, "850\u00a0000") {
		t.Errorf("as-of table: want the listing sold now but active on 2026-10-02 at 850 000:\n%s", body)
	}
	// вне периода сбора — объяснение вместо пустой выборки
	for at, want := range map[string]string{
		"2026-08-01T00:00": "живой сбор идёт с 01.09.2026", // начало сбора — 1 сентября
		"2100-01-01T00:00": "ещё не наступил",
	} {
		if _, _, body = get("/explorer/summary?src=live&model=lada/vesta&at=" + at); !strings.Contains(body, want) {
			t.Errorf("at=%s: want %q in:\n%s", at, want, body)
		}
	}
	_, _, body = get("/explorer/summary?src=archive&model=toyota/camry&at=2026-10-02T12:00")
	if !strings.Contains(body, `class="error"`) {
		t.Errorf("archive with at: want an error block:\n%s", body)
	}
}
