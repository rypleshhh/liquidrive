//go:build integration

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/rypleshhh/liquidrive/internal/testdb"
)

func TestCalculationHTTP(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	for _, sql := range []string{`
		INSERT INTO archive.drom_listing (row_num, external_id, url, city_slug, brand_slug, model_slug, name, year,
		                                  published_on, price_rub, city, region, region_code, macro_region,
		                                  no_reference_config)
		SELECT g, g, 'https://auto.drom.ru/moscow/toyota/camry/' || g || '.html', 'moscow', 'toyota', 'camry',
		       'Toyota Camry', 2019, DATE '2024-05-01', 2000000 + g * 10000, 'Москва', 'Москва', 77, 'ЦФО', false
		FROM generate_series(1, 5) g`, `
		INSERT INTO listing (source_id, external_id, url, brand_slug, model_slug, region_code, year, status,
		                     price_rub, first_seen_at, last_seen_at)
		VALUES (1, 1, 'https://auto.drom.ru/kazan/lada/vesta/1.html', 'lada', 'vesta', 16, 2020, 'active', 900000,
		        '2026-09-01 00:00+03', now())`, `
		INSERT INTO listing_state (listing_id, valid_during, status, price_rub)
		SELECT id, tstzrange('2026-09-01 00:00+03', NULL), 'active', 900000 FROM listing`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	h, err := New(ctx, pool, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	do := func(method, path string, form url.Values, header ...string) (int, http.Header, string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(form.Encode()))
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, string(body)
	}
	post := func(path string, form url.Values) string {
		t.Helper()
		code, _, body := do(http.MethodPost, path, form, "HX-Request", "true")
		if code != 200 || !strings.HasPrefix(body, `<section id="calc">`) {
			t.Fatalf("POST %s: %d, want the #calc block:\n%.300s", path, code, body)
		}
		return body
	}
	const nb = "\u00a0"

	// Explorer предлагает создать расчёт из выборки
	if _, _, body := do(http.MethodGet, "/explorer?src=archive&model=toyota/camry", nil); !strings.Contains(body, `action="/calc"`) {
		t.Errorf("explorer page has no calculation form")
	}

	code, hdr, _ := do(http.MethodPost, "/calc", url.Values{"query": {"src=archive&model=toyota%2Fcamry"}})
	if code != http.StatusSeeOther || hdr.Get("Location") != "/calc/1" {
		t.Fatalf("create: %d %q, want 303 to /calc/1", code, hdr.Get("Location"))
	}
	_, _, body := do(http.MethodGet, "/calc/1", nil)
	if !strings.Contains(body, "Toyota Camry · архив") || !strings.Contains(body, "Аналоги: 5") ||
		!strings.Contains(body, "<strong>2"+nb+"030"+nb+"000"+nb+"₽</strong>") {
		t.Errorf("calc page: want default name, 5 analogs and estimate = median 2 030 000:\n%s", body)
	}

	// исключение самого дорогого аналога: медиана 4 оставшихся — 2 025 000
	body = post("/calc/1/exclude", url.Values{"key": {"005"}})
	if !strings.Contains(body, "Аналоги: 4") || !strings.Contains(body, "Исключены: 1") ||
		!strings.Contains(body, "<strong>2"+nb+"025"+nb+"000"+nb+"₽</strong>") {
		t.Errorf("after exclude:\n%s", body)
	}
	post("/calc/1/exclude", url.Values{"key": {"5"}}) // повтор ничего не меняет
	// поправки: 2 025 000 × 0,9 + 50 000 = 1 872 500
	post("/calc/1/adjustments", url.Values{"name": {"покраска"}, "kind": {"pct"}, "value": {"\u221210"}})
	body = post("/calc/1/adjustments", url.Values{"name": {"резина"}, "kind": {"rub"}, "value": {"50 000"}})
	if !strings.Contains(body, "<strong>1"+nb+"872"+nb+"500"+nb+"₽</strong>") || !strings.Contains(body, "\u221210"+nb+"%") {
		t.Errorf("after adjustments, want 1 872 500:\n%s", body)
	}
	if body = post("/calc/1/adjustments", url.Values{"name": {"x"}, "kind": {"pct"}, "value": {"много"}}); !strings.Contains(body, "не число") {
		t.Errorf("bad adjustment must show an error:\n%s", body)
	}
	if code, _, _ := do(http.MethodPost, "/calc/1/adjustments", url.Values{"name": {"x"}, "kind": {"pct"}, "value": {"много"}}); code != http.StatusUnprocessableEntity {
		t.Errorf("bad adjustment without HTMX: %d, want 422", code)
	}
	// ключ правильного вида, но не из выборки: иначе он попал бы в счётчик, но не в список «вернуть»
	if body = post("/calc/1/exclude", url.Values{"key": {"999"}}); !strings.Contains(body, "нет в выборке") || !strings.Contains(body, "Исключены: 1") {
		t.Errorf("key outside the selection must be rejected:\n%s", body)
	}
	// по отдельности каждая поправка больше −100 %, вместе — нет
	if body = post("/calc/1/adjustments", url.Values{"name": {"x"}, "kind": {"pct"}, "value": {"-95"}}); !strings.Contains(body, "сумма процентных") {
		t.Errorf("percent adjustments summing to −105 %% must be rejected:\n%s", body)
	}
	if body = post("/calc/1/exclude", url.Values{"key": {"1 OR 1=1"}}); !strings.Contains(body, "неверный ключ") {
		t.Errorf("bad key must show an error:\n%s", body)
	}

	// список расчётов показывает сохранённый результат
	if _, _, body = do(http.MethodGet, "/calc", nil); !strings.Contains(body, "1"+nb+"872"+nb+"500"+nb+"₽") || !strings.Contains(body, "архив 2007–2025") {
		t.Errorf("calc list:\n%s", body)
	}

	// вернуть аналог, удалить процентную поправку: 2 030 000 + 50 000
	post("/calc/1/include", url.Values{"key": {"5"}})
	body = post("/calc/1/adjustments/1/delete", nil)
	if !strings.Contains(body, "Аналоги: 5") || strings.Contains(body, "Исключены") ||
		!strings.Contains(body, "<strong>2"+nb+"080"+nb+"000"+nb+"₽</strong>") {
		t.Errorf("after include and delete:\n%s", body)
	}
	// без HTMX — переадресация на страницу расчёта
	if code, hdr, _ := do(http.MethodPost, "/calc/1/include", url.Values{"key": {"5"}}); code != http.StatusSeeOther || hdr.Get("Location") != "/calc/1" {
		t.Errorf("plain POST: %d %q, want 303 to /calc/1", code, hdr.Get("Location"))
	}

	// живые: момент фиксируется при создании, ключ — uuid в любом регистре
	if code, hdr, _ = do(http.MethodPost, "/calc", url.Values{"query": {"src=live&model=lada%2Fvesta"}, "name": {"Веста"}}); code != http.StatusSeeOther {
		t.Fatalf("create live: %d", code)
	}
	var query, id string
	if err := pool.QueryRow(ctx, `SELECT query, (SELECT id::text FROM listing) FROM calculation WHERE id = 2`).Scan(&query, &id); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, "at=") {
		t.Errorf("live calculation must store the moment: %s", query)
	}
	if body = post("/calc/2/exclude", url.Values{"key": {strings.ToUpper(id)}}); !strings.Contains(body, "Аналогов не осталось") {
		t.Errorf("live exclude by uuid:\n%s", body)
	}

	if code, _, _ := do(http.MethodPost, "/calc", url.Values{"query": {"src=archive&model=toyota%2Fcamry&at=2026-10-01T00:00"}}); code != http.StatusBadRequest {
		t.Errorf("archive with moment: %d, want 400", code)
	}
	if code, _, _ := do(http.MethodPost, "/calc/1/exclude", url.Values{"key": {"1"}}, "Sec-Fetch-Site", "cross-site"); code != http.StatusForbidden {
		t.Errorf("cross-site POST: %d, want 403", code)
	}
	for _, p := range []string{"/calc/999", "/calc/abc"} {
		if code, _, _ := do(http.MethodGet, p, nil); code != 404 {
			t.Errorf("GET %s: %d, want 404", p, code)
		}
	}
	if code, _, _ := do(http.MethodPost, "/calc/999/exclude", url.Values{"key": {"1"}}); code != 404 {
		t.Errorf("POST to unknown calculation: %d, want 404", code)
	}

	if code, hdr, _ := do(http.MethodPost, "/calc/2/delete", nil); code != http.StatusSeeOther || hdr.Get("Location") != "/calc" {
		t.Errorf("delete: %d %q", code, hdr.Get("Location"))
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM calculation_exclusion WHERE calculation_id = 2`).Scan(&left); err != nil || left != 0 {
		t.Errorf("exclusions of a deleted calculation: %d, %v", left, err)
	}
	if code, _, _ := do(http.MethodGet, "/calc/2", nil); code != 404 {
		t.Errorf("deleted calculation: %d, want 404", code)
	}

	// название по умолчанию из кириллической модели — корректный UTF-8
	if code, _, body := do(http.MethodPost, "/calc", url.Values{"query": {"src=archive&model=лада/веста"}}); code != http.StatusSeeOther {
		t.Errorf("create with a Cyrillic model: %d %s", code, body)
	}
	var name string
	if err := pool.QueryRow(ctx, `SELECT name FROM calculation ORDER BY id DESC LIMIT 1`).Scan(&name); err != nil || name != "Лада Веста · архив" {
		t.Errorf("default name = %q, %v", name, err)
	}

	// сохранённая выборка перестала собираться: последний результат не затирается нулями
	var broken int64
	err = pool.QueryRow(ctx, `
		INSERT INTO calculation (name, query, brand_slug, model_slug, analogs, median_rub, estimate_rub)
		VALUES ('старый', 'src=archive&model=camry', 'toyota', 'camry', 7, 1000000, 1000000) RETURNING id`).Scan(&broken)
	if err != nil {
		t.Fatal(err)
	}
	path := "/calc/" + strconv.FormatInt(broken, 10)
	if body = post(path+"/adjustments", url.Values{"name": {"x"}, "kind": {"rub"}, "value": {"1"}}); !strings.Contains(body, "не разбирается") {
		t.Errorf("broken selection must be shown:\n%s", body)
	}
	var analogs int64
	if err := pool.QueryRow(ctx, `SELECT analogs FROM calculation WHERE id = $1`, broken).Scan(&analogs); err != nil || analogs != 7 {
		t.Errorf("snapshot of a broken calculation: analogs = %d, %v; want 7 kept", analogs, err)
	}

	// сумма процентов −100 % мимо проверки при добавлении (удаление, одновременные запросы):
	// оценки нет, в списке — пусто, а не ноль или минус
	if _, err := pool.Exec(ctx, `INSERT INTO calculation_adjustment (calculation_id, name, kind, value)
		VALUES (1, 'a', 'pct', -0.02), (1, 'b', 'pct', -65.32), (1, 'c', 'pct', -34.66)`); err != nil {
		t.Fatal(err)
	}
	if body = post("/calc/1/include", url.Values{"key": {"5"}}); !strings.Contains(body, "оценки нет") || strings.Contains(body, `class="estimate"`) {
		t.Errorf("percent sum of −100 %% must leave no estimate:\n%s", body)
	}
	var est *int64
	if err := pool.QueryRow(ctx, `SELECT estimate_rub FROM calculation WHERE id = 1`).Scan(&est); err != nil || est != nil {
		t.Errorf("saved estimate = %v, %v; want NULL", est, err)
	}
}
