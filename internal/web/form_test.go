package web

import (
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/rypleshhh/liquidrive/internal/explorer"
	"github.com/rypleshhh/liquidrive/internal/vehicle"
)

func TestParseRequest(t *testing.T) {
	q, _ := url.ParseQuery("src=archive&model=toyota/camry&year_from=2018&year_to=2020&mileage_to=180%20000" +
		"&price_from=1500000&engine_from=2,5&engine_to=2.5&region=77&region=50&transmission=automatic" +
		"&seller=private&seller=dealer&published_from=2024-01-01&new=1&sort=-price")
	got, err := ParseRequest(q)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	want := Request{Source: SourceArchive, Filter: explorer.Filter{
		Brand: "toyota", Model: "camry", YearFrom: 2018, YearTo: 2020, MileageTo: 180000, PriceFrom: 1500000,
		EngineFrom: 2.5, EngineTo: 2.5, Regions: []int16{77, 50},
		Transmissions: []vehicle.Transmission{vehicle.Automatic},
		Sellers:       []vehicle.Seller{vehicle.Private, vehicle.Dealer},
		PublishedFrom: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), IncludeNew: true, Sort: "-price",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}

	if r, err := ParseRequest(url.Values{}); err != nil || r.Source != SourceLive {
		t.Errorf("empty query: %+v, %v; want live source", r, err)
	}

	for _, bad := range []string{
		"src=all", "model=camry", "year_from=2018.5", "year_to=99999", "price_to=дорого",
		"engine_from=два", "region=moscow", "published_from=01.01.2024",
	} {
		q, _ := url.ParseQuery(bad)
		if _, err := ParseRequest(q); err == nil {
			t.Errorf("ParseRequest(%s): want error", bad)
		}
	}
}

func TestParseAsOf(t *testing.T) {
	for in, want := range map[string]time.Time{
		"at=2026-11-05T12:30":          time.Date(2026, 11, 5, 12, 30, 0, 0, time.Local),
		"at=2026-11-05":                time.Date(2026, 11, 5, 0, 0, 0, 0, time.Local), // поле без времени — начало дня
		"src=live&at=%202026-11-05%20": time.Date(2026, 11, 5, 0, 0, 0, 0, time.Local),
		"at=":                          {},
	} {
		q, _ := url.ParseQuery(in)
		r, err := ParseRequest(q)
		if err != nil || !r.AsOf.Equal(want) {
			t.Errorf("ParseRequest(%s): AsOf = %v, %v; want %v", in, r.AsOf, err, want)
		}
	}
	for _, bad := range []string{"at=вчера", "at=05.11.2026", "at=2026-11-05T25:00", "src=archive&at=2026-11-05T12:00"} {
		q, _ := url.ParseQuery(bad)
		if _, err := ParseRequest(q); err == nil {
			t.Errorf("ParseRequest(%s): want error", bad)
		}
	}
	// момент сохраняется в адресе и разбирается обратно в тот же
	r := Request{Source: SourceLive, AsOf: time.Date(2026, 11, 5, 9, 15, 0, 0, time.Local)}
	back, _ := url.ParseQuery(r.Encode())
	if rb, err := ParseRequest(back); err != nil || !rb.AsOf.Equal(r.AsOf) {
		t.Errorf("round trip %s: %v, %v", r.Encode(), rb.AsOf, err)
	}
}

func TestCSVURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://auto.drom.ru/kazan/lada/vesta/1.html": "https://auto.drom.ru/kazan/lada/vesta/1.html",
		`=HYPERLINK("https://evil.example","x")`:       "",
		"javascript:alert(1)":                          "",
	} {
		if got := csvURL(in); got != want {
			t.Errorf("csvURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExportName(t *testing.T) {
	for _, tc := range []struct {
		r    Request
		want string
	}{
		{Request{Source: SourceArchive, Filter: explorer.Filter{Brand: "toyota", Model: "camry"}}, "liquidrive-toyota-camry-archive.csv"},
		{Request{Source: SourceLive, Filter: explorer.Filter{Brand: "lada", Model: "vesta"}}, "liquidrive-lada-vesta.csv"},
		{Request{Source: SourceLive, AsOf: time.Date(2026, 11, 5, 9, 30, 0, 0, time.Local), Filter: explorer.Filter{Brand: "lada", Model: "vesta"}},
			"liquidrive-lada-vesta-2026-11-05-0930.csv"},
		{Request{Filter: explorer.Filter{Brand: `x"; filename="evil.exe`, Model: "Лада"}}, "liquidrive-xfilenameevilexe.csv"},
	} {
		if got := exportName(tc.r); got != tc.want {
			t.Errorf("exportName = %q, want %q", got, tc.want)
		}
	}
	v := 1.6
	if got := optFloat(&v, 1); got != "1,6" {
		t.Errorf("optFloat(1.6) = %q, want 1,6", got)
	}
}

func TestEncodeCanonical(t *testing.T) {
	a, _ := url.ParseQuery("seller=dealer&seller=private&region=77&region=50&model=lada/vesta&src=live&year_from=2019")
	b, _ := url.ParseQuery("src=live&year_from=2019&region=50&region=77&model=lada/vesta&seller=private&seller=dealer")
	ra, _ := ParseRequest(a)
	rb, _ := ParseRequest(b)
	if ra.Encode() != rb.Encode() {
		t.Errorf("same selection, different encodings:\n%s\n%s", ra.Encode(), rb.Encode())
	}
	// разбор закодированного даёт ту же выборку
	back, _ := url.ParseQuery(ra.Encode())
	if rc, err := ParseRequest(back); err != nil || rc.Encode() != ra.Encode() {
		t.Errorf("round trip: %v, %s", err, rc.Encode())
	}
}

func TestDromURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://auto.drom.ru/kazan/lada/vesta/1.html": "https://auto.drom.ru/kazan/lada/vesta/1.html",
		"javascript:alert(1)":                          "#",
		"https://evil.example/drom.ru":                 "#",
		"https://drom.ru.evil.example/":                "#",
		"http://auto.drom.ru/x":                        "#",
	} {
		if got := string(dromURL(in)); got != want {
			t.Errorf("dromURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCount(t *testing.T) {
	for in, want := range map[int64]string{0: "0", 999: "999", 1000: "1\u00a0000", 1250000: "1\u00a0250\u00a0000", -15000: "-15\u00a0000"} {
		if got := count(in); got != want {
			t.Errorf("count(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestDescriptionText(t *testing.T) {
	in := "Автодом Внуково <br /> Vesta SW<br>&amp;#x2705; Один владелец<script>alert(1)</script><br/><br/><br/><br/>Конец"
	want := "Автодом Внуково \n Vesta SW\n✅ Один владелецalert(1)\n\nКонец"
	if got := descriptionText(in); got != want {
		t.Errorf("descriptionText:\n got %q\nwant %q", got, want)
	}
}
