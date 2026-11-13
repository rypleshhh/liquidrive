package web

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rypleshhh/liquidrive/internal/explorer"
	"github.com/rypleshhh/liquidrive/internal/vehicle"
)

// Source — откуда берётся выборка.
type Source string

const (
	SourceLive    Source = "live"    // текущее состояние живых объявлений
	SourceArchive Source = "archive" // архив Drom 2007–2025
)

// Request — выборка Explorer, как она записана в адресе страницы.
type Request struct {
	Source Source
	AsOf   time.Time // «рынок на дату» для живых данных; нулевое — сейчас
	Filter explorer.Filter
}

// asOfLayout — формат поля datetime-local; время местное.
const asOfLayout = "2006-01-02T15:04"

// ParseRequest разбирает параметры адреса. Проверяет только синтаксис: числа, даты, источник.
// Допустимость значений (коробки, регионы, диапазоны) проверяет построитель условий.
func ParseRequest(q url.Values) (Request, error) {
	r := Request{Source: SourceLive}
	switch s := Source(q.Get("src")); s {
	case "":
	case SourceLive, SourceArchive:
		r.Source = s
	default:
		return r, fmt.Errorf("источник %q: должен быть live или archive", s)
	}
	if s := strings.TrimSpace(q.Get("at")); s != "" {
		at, err := time.ParseInLocation(asOfLayout, s, time.Local)
		if err != nil {
			if at, err = time.ParseInLocation(time.DateOnly, s, time.Local); err != nil {
				return r, fmt.Errorf("момент %q: нужна дата и время, например 2026-11-05T12:00", s)
			}
		}
		if r.Source != SourceLive {
			return r, fmt.Errorf("рынок на дату есть только у живых данных: в архиве у объявления одна запись без даты исчезновения")
		}
		r.AsOf = at
	}
	f := &r.Filter
	if m := strings.TrimSpace(q.Get("model")); m != "" {
		brand, model, ok := strings.Cut(m, "/")
		if !ok {
			return r, fmt.Errorf("модель %q: нужно «марка/модель», например toyota/camry", m)
		}
		f.Brand, f.Model = strings.TrimSpace(brand), strings.TrimSpace(model)
	}

	var err error
	ints16 := []struct {
		key string
		dst *int16
	}{{"year_from", &f.YearFrom}, {"year_to", &f.YearTo}, {"power_from", &f.PowerFrom}, {"power_to", &f.PowerTo}}
	for _, p := range ints16 {
		if *p.dst, err = parseNum[int16](q, p.key, 16); err != nil {
			return r, err
		}
	}
	for _, p := range []struct {
		key string
		dst *int32
	}{{"mileage_from", &f.MileageFrom}, {"mileage_to", &f.MileageTo}} {
		if *p.dst, err = parseNum[int32](q, p.key, 32); err != nil {
			return r, err
		}
	}
	for _, p := range []struct {
		key string
		dst *int64
	}{{"price_from", &f.PriceFrom}, {"price_to", &f.PriceTo}} {
		if *p.dst, err = parseNum[int64](q, p.key, 64); err != nil {
			return r, err
		}
	}
	for _, p := range []struct {
		key string
		dst *float64
	}{{"engine_from", &f.EngineFrom}, {"engine_to", &f.EngineTo}} {
		if s := strings.TrimSpace(strings.ReplaceAll(q.Get(p.key), ",", ".")); s != "" {
			if *p.dst, err = strconv.ParseFloat(s, 64); err != nil {
				return r, fmt.Errorf("%s: %q — не число", p.key, s)
			}
		}
	}
	for _, s := range q["region"] {
		n, err := strconv.ParseInt(s, 10, 16)
		if err != nil {
			return r, fmt.Errorf("регион %q — не код региона", s)
		}
		f.Regions = append(f.Regions, int16(n))
	}
	f.Transmissions = strs[vehicle.Transmission](q["transmission"])
	f.Fuels = strs[vehicle.Fuel](q["fuel"])
	f.Drives = strs[vehicle.Drive](q["drive"])
	f.Bodies = strs[vehicle.Body](q["body"])
	f.Sellers = strs[vehicle.Seller](q["seller"])
	if f.PublishedFrom, err = parseDate(q, "published_from"); err != nil {
		return r, err
	}
	if f.PublishedTo, err = parseDate(q, "published_to"); err != nil {
		return r, err
	}
	f.IncludeNew, f.IncludeAbroad, f.IncludeImputed = q.Get("new") == "1", q.Get("abroad") == "1", q.Get("imputed") == "1"
	f.Sort = q.Get("sort")
	return r, nil
}

// Encode записывает выборку в параметры адреса. Порядок ключей и значений фиксирован, поэтому
// одна и та же выборка всегда даёт один и тот же адрес: он же ключ кэша.
func (r Request) Encode() string {
	q := url.Values{}
	q.Set("src", string(r.Source))
	if !r.AsOf.IsZero() {
		q.Set("at", r.AsOf.In(time.Local).Format(asOfLayout))
	}
	f := r.Filter
	if f.Brand != "" || f.Model != "" {
		q.Set("model", f.Brand+"/"+f.Model)
	}
	setNum := func(key string, v int64) {
		if v != 0 {
			q.Set(key, strconv.FormatInt(v, 10))
		}
	}
	setNum("year_from", int64(f.YearFrom))
	setNum("year_to", int64(f.YearTo))
	setNum("mileage_from", int64(f.MileageFrom))
	setNum("mileage_to", int64(f.MileageTo))
	setNum("price_from", f.PriceFrom)
	setNum("price_to", f.PriceTo)
	setNum("power_from", int64(f.PowerFrom))
	setNum("power_to", int64(f.PowerTo))
	for key, v := range map[string]float64{"engine_from": f.EngineFrom, "engine_to": f.EngineTo} {
		if v != 0 {
			q.Set(key, strconv.FormatFloat(v, 'f', -1, 64))
		}
	}
	regions := slices.Clone(f.Regions)
	slices.Sort(regions)
	for _, reg := range regions {
		q.Add("region", strconv.Itoa(int(reg)))
	}
	addSorted(q, "transmission", f.Transmissions)
	addSorted(q, "fuel", f.Fuels)
	addSorted(q, "drive", f.Drives)
	addSorted(q, "body", f.Bodies)
	addSorted(q, "seller", f.Sellers)
	if !f.PublishedFrom.IsZero() {
		q.Set("published_from", f.PublishedFrom.Format(time.DateOnly))
	}
	if !f.PublishedTo.IsZero() {
		q.Set("published_to", f.PublishedTo.Format(time.DateOnly))
	}
	for key, on := range map[string]bool{"new": f.IncludeNew, "abroad": f.IncludeAbroad, "imputed": f.IncludeImputed} {
		if on {
			q.Set(key, "1")
		}
	}
	if f.Sort != "" {
		q.Set("sort", f.Sort)
	}
	return q.Encode() // url.Values.Encode сортирует ключи
}

func parseNum[T int16 | int32 | int64](q url.Values, key string, bits int) (T, error) {
	s := strings.Join(strings.Fields(q.Get(key)), "") // «1 250 000» тоже число
	if s == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(s, 10, bits)
	if err != nil {
		return 0, fmt.Errorf("%s: %q — не целое число", key, q.Get(key))
	}
	return T(n), nil
}

func parseDate(q url.Values, key string) (time.Time, error) {
	s := strings.TrimSpace(q.Get(key))
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s: %q — дата нужна в виде ГГГГ-ММ-ДД", key, s)
	}
	return t, nil
}

func strs[T ~string](vals []string) []T {
	var out []T
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, T(v))
		}
	}
	return out
}

func addSorted[T ~string](q url.Values, key string, vals []T) {
	s := make([]string, len(vals))
	for i, v := range vals {
		s[i] = string(v)
	}
	slices.Sort(s)
	for _, v := range s {
		q.Add(key, v)
	}
}
