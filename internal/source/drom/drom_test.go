package drom

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Фикстуры — реальные страницы Drom от 2026-11-04, обрезанные до встроенного JSON.
// Кодировка исходная, windows-1251.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return b
}

func ptr[T any](v T) *T { return &v }

func TestParseSearch(t *testing.T) {
	page, err := ParseSearch(fixture(t, "search_page1.html"))
	if err != nil {
		t.Fatalf("ParseSearch: %v", err)
	}
	if page.Total != 9339 || page.Page != 1 || page.PageLimit != 100 {
		t.Errorf("total=%d page=%d limit=%d, want 9339, 1, 100", page.Total, page.Page, page.PageLimit)
	}
	if len(page.Items) != 20 {
		t.Fatalf("items = %d, want 20", len(page.Items))
	}
	first := page.Items[0]
	if first.ID != 359887512 || first.PriceRub != 1450000 || first.Year != 2024 ||
		first.Subtitle != "1.6 CVT 2WD Life'24 ('25)" || first.Location != "Москва" || first.Sold || first.Dealer {
		t.Errorf("first item = %+v", first)
	}
	if first.MileageKm == nil || *first.MileageKm != 3808 {
		t.Errorf("first mileage = %v, want 3808", first.MileageKm)
	}
	if !json.Valid(first.Raw) {
		t.Error("raw item is not valid JSON")
	}
	seen := map[int64]bool{}
	newCars := 0
	for _, it := range page.Items {
		if seen[it.ID] {
			t.Errorf("duplicate id %d", it.ID)
		}
		seen[it.ID] = true
		if it.New {
			newCars++
			if it.MileageKm != nil {
				t.Errorf("new car %d has mileage %d", it.ID, *it.MileageKm)
			}
		}
		if it.CountryID != nil {
			t.Errorf("item %d: CountryID = %d, want nil", it.ID, *it.CountryID)
		}
	}
	if newCars != 3 {
		t.Errorf("new cars = %d, want 3", newCars)
	}
}

func TestParseSearchOverflow(t *testing.T) {
	page, err := ParseSearch(fixture(t, "search_overflow.html"))
	if err != nil {
		t.Fatalf("ParseSearch: %v", err)
	}
	if page.PageLimit != 100 || page.Page != 200 || len(page.Items) != 0 {
		t.Errorf("got limit=%d page=%d items=%d, want 100, 200, 0", page.PageLimit, page.Page, len(page.Items))
	}
}

func TestParseCard(t *testing.T) {
	tests := []struct {
		fixture string
		want    Card
	}{
		{
			fixture: "card_private.html",
			want: Card{
				ID: 359887512, PriceRub: 1450000, Year: 2024, FuelCode: ptr(1), EngineVolumeL: ptr(1.6),
				PowerHP: ptr(106), TransmissionCode: ptr(3), DriveCode: ptr(1), FrameTypeCode: ptr(10),
				ColorCode: ptr(12), WheelCode: ptr(2), MileageKm: ptr(3808), Owners: "one", HasDocs: true,
				Generation: "1 поколение, рестайлинг", Complectation: "1.6 CVT 2WD Life'24 ('25)",
				ComplectationID: ptr(int64(514744)), ModificationID: ptr(3490), VINMask: "XTA**************",
				PublishedOn: ptr(time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)), Views: ptr(261),
				Seller: SellerPrivate, SellerTenure: "6 месяцев на Дроме", MarketPriceRub: ptr(int64(1340000)),
				City: "Москва", PreviousListings: ptr(4), Registrations: ptr(1),
			},
		},
		{
			fixture: "card_dealer.html",
			want: Card{
				ID: 617415347, PriceRub: 949000, Year: 2019, FuelCode: ptr(1), EngineVolumeL: ptr(1.6),
				PowerHP: ptr(106), TransmissionCode: ptr(1), DriveCode: ptr(1), MileageKm: ptr(103487),
				Owners: "two", HasDocs: true, Generation: "1 поколение", Complectation: "1.6 MT Comfort",
				ComplectationID: ptr(int64(268356)), PublishedOn: ptr(time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)),
				Views: ptr(1), Seller: SellerDealer, SellerTenure: "9 лет на Дроме",
				MarketPriceRub: ptr(int64(880000)), City: "Екатеринбург", Registrations: ptr(2),
			},
		},
		{
			fixture: "card_sold.html",
			want: Card{
				ID: 637234792, PriceRub: 1250000, Year: 2024, MileageKm: ptr(24500), Owners: "one",
				Generation: "1 поколение, рестайлинг", Complectation: "1.6 MT 2WD Enjoy('24)",
				ComplectationID: ptr(int64(462328)), PublishedOn: ptr(time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)),
				Views: ptr(81), Seller: SellerDealer, SellerTenure: "6 лет на Дроме",
				MarketPriceRub: ptr(int64(1350000)), City: "Омск", Sold: true,
				PreviousListings: ptr(1), Registrations: ptr(1), // «1 предыдущее объявление»
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.fixture, func(t *testing.T) {
			got, err := ParseCard(fixture(t, tt.fixture))
			if err != nil {
				t.Fatalf("ParseCard: %v", err)
			}
			checkCard(t, got, tt.want)
			if !json.Valid(got.Raw) {
				t.Error("raw snapshot is not valid JSON")
			}
		})
	}
}

// checkCard сравнивает ключевые поля. Коды справочников и маска VIN проверяются,
// только если заданы в want: в фикстурах дилера и проданной машины они не интересны.
func checkCard(t *testing.T, got, want Card) {
	t.Helper()
	eq := func(name string, g, w any) {
		if gj, wj := mustJSON(g), mustJSON(w); gj != wj {
			t.Errorf("%s = %s, want %s", name, gj, wj)
		}
	}
	eq("ID", got.ID, want.ID)
	eq("PriceRub", got.PriceRub, want.PriceRub)
	eq("Year", got.Year, want.Year)
	eq("MileageKm", got.MileageKm, want.MileageKm)
	eq("Owners", got.Owners, want.Owners)
	eq("Generation", got.Generation, want.Generation)
	eq("Complectation", got.Complectation, want.Complectation)
	eq("ComplectationID", got.ComplectationID, want.ComplectationID)
	eq("PublishedOn", got.PublishedOn, want.PublishedOn)
	eq("Views", got.Views, want.Views)
	eq("Seller", got.Seller, want.Seller)
	eq("SellerTenure", got.SellerTenure, want.SellerTenure)
	eq("MarketPriceRub", got.MarketPriceRub, want.MarketPriceRub)
	eq("City", got.City, want.City)
	eq("Sold", got.Sold, want.Sold)
	eq("Archived", got.Archived, want.Archived)
	eq("PreviousListings", got.PreviousListings, want.PreviousListings)
	eq("Registrations", got.Registrations, want.Registrations)
	if want.FuelCode != nil {
		eq("FuelCode", got.FuelCode, want.FuelCode)
		eq("EngineVolumeL", got.EngineVolumeL, want.EngineVolumeL)
		eq("PowerHP", got.PowerHP, want.PowerHP)
		eq("TransmissionCode", got.TransmissionCode, want.TransmissionCode)
		eq("DriveCode", got.DriveCode, want.DriveCode)
		eq("HasDocs", got.HasDocs, want.HasDocs)
	}
	if want.VINMask != "" {
		eq("VINMask", got.VINMask, want.VINMask)
		eq("FrameTypeCode", got.FrameTypeCode, want.FrameTypeCode)
		eq("ColorCode", got.ColorCode, want.ColorCode)
		eq("WheelCode", got.WheelCode, want.WheelCode)
		eq("ModificationID", got.ModificationID, want.ModificationID)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestParseCardSnapshotDropsAvatarAndNoise(t *testing.T) {
	c, err := ParseCard(fixture(t, "card_private.html"))
	if err != nil {
		t.Fatalf("ParseCard: %v", err)
	}
	var snap map[string]json.RawMessage
	if err := json.Unmarshal(c.Raw, &snap); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var ppc map[string]json.RawMessage
	if err := json.Unmarshal(snap["privatePersonCard"], &ppc); err != nil {
		t.Fatalf("privatePersonCard: %v", err)
	}
	if _, ok := ppc["avatar"]; ok {
		t.Error("avatar kept in snapshot")
	}
	again, _ := ParseCard(fixture(t, "card_private.html"))
	if string(again.Raw) != string(c.Raw) {
		t.Error("snapshot is not deterministic")
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name  string
		parse func([]byte) error
		page  []byte
		want  error
	}{
		{"card not found", cardErr, fixture(t, "card_not_found.html"), ErrNotFound},
		{"card without data", cardErr, []byte("<html><body>captcha</body></html>"), ErrNoData},
		{"search without data", searchErr, []byte("<html><body>captcha</body></html>"), ErrNoData},
		{"search page instead of card", cardErr, fixture(t, "search_page1.html"), ErrNoData},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.parse(tt.page); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func cardErr(p []byte) error   { _, err := ParseCard(p); return err }
func searchErr(p []byte) error { _, err := ParseSearch(p); return err }

func TestParseSearchUTF8(t *testing.T) {
	page := []byte(`<html><head><meta charset="utf-8"></head><body><script type="application/json">` +
		`{"bullList":{"bullsData":[{"bulls":[{"bullId":1,"price":500000,"url":"https://auto.drom.ru/kazan/lada/vesta/1.html",` +
		`"title":"Лада Веста, 2018","attributes":[{"type":"plain","payload":"85 000 км"},{"type":"color","payload":4}]}],` +
		`"pagination":{"page":1,"total":1}}]}}</script></body></html>`)
	res, err := ParseSearch(page)
	if err != nil {
		t.Fatalf("ParseSearch: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Year != 2018 || res.Items[0].MileageKm == nil || *res.Items[0].MileageKm != 85000 {
		t.Errorf("got %+v", res.Items)
	}
}

func TestParseMileage(t *testing.T) {
	tests := []struct {
		in   string
		want int
		ok   bool
	}{
		{"3 808 км", 3808, true},
		{"103 487 км", 103487, true},
		{"95 км", 95, true},
		{"1.6 л (106 л.с.)", 0, false},
		{"бензин", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, ok := parseMileage(tt.in)
			if got != tt.want || ok != tt.ok {
				t.Errorf("parseMileage(%q) = %d, %v", tt.in, got, ok)
			}
		})
	}
}

func TestParseSearchItemMarks(t *testing.T) {
	item := func(marks string) SearchItem {
		t.Helper()
		raw := `{"bullId": 1, "url": "https://auto.drom.ru/moscow/lada/vesta/1.html", "title": "Лада Веста, 2026",
			"price": 1900000, "marks": ` + marks + `}`
		it, err := ParseSearchItem(json.RawMessage(raw))
		if err != nil {
			t.Fatalf("ParseSearchItem(%s): %v", marks, err)
		}
		return it
	}

	if it := item(`[]`); it.New || it.CountryID != nil {
		t.Errorf("no marks: New = %v, CountryID = %v", it.New, it.CountryID)
	}
	if it := item(`[{"type": 2}]`); !it.New || it.CountryID != nil {
		t.Errorf("new car: New = %v, CountryID = %v", it.New, it.CountryID)
	}
	it := item(`[{"type": 14}, {"type": 13, "locationCountryId": 31, "locationCountryIn": "Белоруссии"}]`)
	if it.New || it.CountryID == nil || *it.CountryID != 31 {
		t.Errorf("abroad: New = %v, CountryID = %v, want 31", it.New, it.CountryID)
	}
}
