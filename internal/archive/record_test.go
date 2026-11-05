package archive

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }

// validRow — строка в формате архива: целые как float, неразрывные пробелы в стаже продавца.
func validRow() []string {
	f := make([]string, columnCount)
	f[colName] = "Toyota Corolla"
	f[colYear] = "2008.0"
	f[colURL] = "https://auto.drom.ru/novosibirsk/toyota/corolla/12345678.html"
	f[colPublished] = "2016-08-26"
	f[colPrice] = "550000.0"
	f[colViews] = "427.0"
	f[colHidden] = "0.0"
	f[colEngineVolume] = "1.6000000000000003"
	f[colEngineType] = "бензин"
	f[colPower] = "73.17647058823529"
	f[colTransmission] = "АКПП"
	f[colDrive] = "передний"
	f[colMileage] = "185000.0"
	f[colSteering] = "правый"
	f[colGeneration] = "10.0"
	f[colRestyling] = "1.0"
	f[colColor] = "серебристый"
	f[colConfigurations] = "1.6 AT Luxel//1.6 AT X"
	f[colSeller] = "Частное лицо7 лет на Дроме"
	f[colBodyTypes] = "седан"
	f[colVIN] = "XTA**************"
	f[colBrand] = "toyota"
	f[colCity] = "Новосибирск"
	f[colRegion] = "Новосибирская область"
	f[colMacroRegion] = "СФО"
	f[colOwners] = "4 и более"
	f[colCorrectedCols] = "15, 10, "
	f[colCorrectedVals] = "0.0, МКПП, "
	f[colImputedCols] = "9, 17, "
	return f
}

func TestParseRecordValid(t *testing.T) {
	got, err := parseRecord(validRow())
	if err != nil {
		t.Fatalf("parseRecord: %v", err)
	}
	want := Record{
		ExternalID:     12345678,
		URL:            "https://auto.drom.ru/novosibirsk/toyota/corolla/12345678.html",
		CitySlug:       "novosibirsk",
		BrandSlug:      "toyota",
		ModelSlug:      "corolla",
		Name:           "Toyota Corolla",
		Year:           2008,
		PublishedOn:    time.Date(2016, 8, 26, 0, 0, 0, 0, time.UTC),
		PriceRub:       550000,
		Views:          ptr(int32(427)),
		Hidden:         ptr(false),
		EngineVolumeL:  ptr(1.6),
		Fuel:           ptr("petrol"),
		PowerHP:        ptr(73.2),
		Transmission:   ptr("automatic"),
		Drive:          ptr("fwd"),
		MileageKm:      ptr(int32(185000)),
		Steering:       ptr("правый"),
		Generation:     ptr(int16(10)),
		Restyling:      ptr(int16(1)),
		Color:          ptr("серебристый"),
		Configurations: []string{"1.6 AT Luxel", "1.6 AT X"},
		Seller:         ptr("private"),
		SellerTenure:   ptr("7 лет на Дроме"),
		BodyTypes:      []string{"седан"},
		Body:           ptr("sedan"),
		VINMask:        ptr("XTA**************"),
		City:           "Новосибирск",
		Region:         "Новосибирская область",
		RegionCode:     ptr(int16(54)),
		MacroRegion:    "СФО",
		OwnersCount:    ptr(int16(4)),
		Imputed:        []string{"power_hp", "configurations"},
		Corrected:      []string{"restyling", "transmission"},
		CorrectedFrom:  map[string]string{"restyling": "0.0", "transmission": "МКПП"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseRecord mismatch\n got: %+v\nwant: %+v", got, want)
	}
	if len(got.values()) != len(copyColumns) {
		t.Errorf("values() has %d items, copyColumns has %d", len(got.values()), len(copyColumns))
	}
}

func TestParseRecordRejects(t *testing.T) {
	tests := []struct {
		name    string
		modify  func(f []string) []string
		wantErr string
	}{
		{"empty price", func(f []string) []string { f[colPrice] = ""; return f }, "Цена"},
		{"zero price", func(f []string) []string { f[colPrice] = "0.0"; return f }, "Цена"},
		{"fractional year", func(f []string) []string { f[colYear] = "2008.5"; return f }, "Год"},
		{"bad date", func(f []string) []string { f[colPublished] = "26.08.2016"; return f }, "Дата"},
		{"url without id", func(f []string) []string { f[colURL] = "https://auto.drom.ru/novosibirsk/toyota/corolla/"; return f }, "Ссылка"},
		{"foreign url", func(f []string) []string { f[colURL] = "https://example.com/a/b/c/1.html"; return f }, "Ссылка"},
		{"empty region", func(f []string) []string { f[colRegion] = ""; return f }, "Регион"},
		{"value in dropped column", func(f []string) []string { f[30] = "12"; return f }, "dropped column"},
		{"too few fields", func(f []string) []string { return f[:columnCount-1] }, "fields"},
		{"unknown imputed index", func(f []string) []string { f[colImputedCols] = "30, "; return f }, "Пропуски"},
		{"too many owners", func(f []string) []string { f[colOwners] = "5"; return f }, "Владельцы"},
		{"negative mileage", func(f []string) []string { f[colMileage] = "-1.0"; return f }, "Пробег"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseRecord(tt.modify(validRow()))
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error %q does not mention %q", err, tt.wantErr)
			}
		})
	}
}

func TestParseRecordOptionalEmpty(t *testing.T) {
	f := validRow()
	for _, i := range []int{colViews, colHidden, colEngineVolume, colPower, colMileage, colOwners,
		colConfigurations, colSeller, colCorrectedCols, colCorrectedVals, colImputedCols} {
		f[i] = ""
	}
	r, err := parseRecord(f)
	if err != nil {
		t.Fatalf("parseRecord: %v", err)
	}
	if r.MileageKm != nil || r.Seller != nil || r.Configurations != nil || r.CorrectedFrom != nil {
		t.Errorf("expected empty optionals, got %+v", r)
	}
	for i, v := range r.values() {
		if v == nil {
			continue
		}
		if s, ok := v.([]string); ok && s == nil {
			t.Errorf("value %s: typed nil slice instead of NULL", copyColumns[i])
		}
	}
}

func TestSplitSeller(t *testing.T) {
	tests := []struct {
		in          string
		typ, tenure *string
	}{
		{"Частное лицоБолее 10 лет на Дроме", ptr("Частное лицо"), ptr("Более 10 лет на Дроме")},
		{"Собственник1 месяц на Дроме", ptr("Собственник"), ptr("1 месяц на Дроме")},
		{"Фирма", ptr("Фирма"), nil},
		{"Частное лицо, более 10 лет", ptr("Частное лицо"), ptr("более 10 лет")},
		{"Дилер", ptr("Дилер"), nil},
		{"", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			typ, tenure := splitSeller(tt.in)
			if !reflect.DeepEqual(typ, tt.typ) || !reflect.DeepEqual(tenure, tt.tenure) {
				t.Errorf("splitSeller(%q) = %v, %v", tt.in, deref(typ), deref(tenure))
			}
		})
	}
}

func TestCorrections(t *testing.T) {
	tests := []struct {
		name         string
		cols, vals   string
		wantFrom     map[string]string
		wantNames    []string
		wantNoRef    bool
		wantUnmapped bool
	}{
		{
			name: "positional", cols: "7, 9, ", vals: "6.0, 450.0, ",
			wantFrom:  map[string]string{"engine_volume_l": "6.0", "power_hp": "450.0"},
			wantNames: []string{"engine_volume_l", "power_hp"},
		},
		{
			name: "model missing from reference", cols: "-1, 7, ", vals: "V8, 4.3, ",
			wantFrom:  map[string]string{"engine_volume_l": "4.3"},
			wantNames: []string{"engine_volume_l"}, wantNoRef: true,
		},
		{
			name: "comma inside configuration", cols: "17, 20, ", vals: "1.6 MT Люкс 474, 494, хэтчбек 5 дв., ",
			wantNames: []string{"configurations", "body_types"}, wantUnmapped: true,
		},
		{name: "none"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := validRow()
			f[colCorrectedCols], f[colCorrectedVals] = tt.cols, tt.vals
			r, err := parseRecord(f)
			if err != nil {
				t.Fatalf("parseRecord: %v", err)
			}
			if len(r.CorrectedFrom) != len(tt.wantFrom) || (len(tt.wantFrom) > 0 && !reflect.DeepEqual(r.CorrectedFrom, tt.wantFrom)) {
				t.Errorf("CorrectedFrom = %v, want %v", r.CorrectedFrom, tt.wantFrom)
			}
			if !reflect.DeepEqual(r.Corrected, tt.wantNames) {
				t.Errorf("Corrected = %v, want %v", r.Corrected, tt.wantNames)
			}
			if r.NoReferenceConfig != tt.wantNoRef {
				t.Errorf("NoReferenceConfig = %v, want %v", r.NoReferenceConfig, tt.wantNoRef)
			}
			if r.correctionsUnmapped() != tt.wantUnmapped {
				t.Errorf("correctionsUnmapped = %v, want %v", r.correctionsUnmapped(), tt.wantUnmapped)
			}
		})
	}
}

func TestCheckHeader(t *testing.T) {
	header := make([]string, columnCount)
	for i, c := range columns {
		header[i] = c.header
	}
	if err := checkHeader(header); err != nil {
		t.Fatalf("valid header rejected: %v", err)
	}
	header[colPrice] = "Стоимость"
	if err := checkHeader(header); err == nil {
		t.Error("renamed column accepted")
	}
	if err := checkHeader(header[:10]); err == nil {
		t.Error("short header accepted")
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func TestParseRecordVehicleDictionary(t *testing.T) {
	row := validRow()
	row[colTransmission] = "гидромуфта" // нет в словаре
	row[colDrive] = "двигатель посередине (MID)"
	row[colBodyTypes] = "седан//универсал"
	row[colRegion] = "Минск"
	row[colSeller] = "Фирма"
	r, err := parseRecord(row)
	if err != nil {
		t.Fatalf("parseRecord: %v", err)
	}
	if r.Transmission != nil || r.Drive != nil || r.Body != nil || r.RegionCode != nil {
		t.Errorf("want NULL transmission, drive, body, region_code; got %v %v %v %v",
			r.Transmission, r.Drive, r.Body, r.RegionCode)
	}
	if r.Seller == nil || *r.Seller != "dealer" {
		t.Errorf("seller = %v, want dealer", r.Seller)
	}
	// незнакома только коробка: привод MID, разные кузова и зарубежный регион — известные случаи
	if !reflect.DeepEqual(r.Unmapped, []string{"transmission"}) {
		t.Errorf("unmapped = %q, want [transmission]", r.Unmapped)
	}
}
