package web

import (
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/rypleshhh/liquidrive/internal/explorer"
	"github.com/rypleshhh/liquidrive/internal/vehicle"
)

// page — данные страницы Explorer.
type page struct {
	assets assets
	req    Request
	models []string
	query  string // канонические параметры выборки; пусто — выборка ещё не задана
	err    string
}

type option struct{ value, label string }

var (
	sortOptions = []option{
		{"price", "цена ↑"}, {"-price", "цена ↓"}, {"mileage", "пробег ↑"}, {"-mileage", "пробег ↓"},
		{"-year", "год ↓"}, {"year", "год ↑"}, {"-published", "сначала свежие"},
	}
	transmissionLabels = []option{
		{string(vehicle.Manual), "механика"}, {string(vehicle.Automatic), "автомат"},
		{string(vehicle.CVT), "вариатор"}, {string(vehicle.Robot), "робот"}, {string(vehicle.Reducer), "редуктор"},
	}
	fuelLabels = []option{
		{string(vehicle.Petrol), "бензин"}, {string(vehicle.Diesel), "дизель"}, {string(vehicle.Hybrid), "гибрид"},
		{string(vehicle.Electric), "электро"}, {string(vehicle.Gas), "газ"},
	}
	driveLabels  = []option{{string(vehicle.FWD), "передний"}, {string(vehicle.RWD), "задний"}, {string(vehicle.AWD), "полный"}}
	sellerLabels = []option{{string(vehicle.Private), "частник"}, {string(vehicle.Dealer), "дилер"}}
	bodyLabels   = []option{
		{string(vehicle.Sedan), "седан"}, {string(vehicle.Hatchback), "хэтчбек"}, {string(vehicle.Liftback), "лифтбек"},
		{string(vehicle.Wagon), "универсал"}, {string(vehicle.SUV), "внедорожник"}, {string(vehicle.Minivan), "минивэн"},
		{string(vehicle.Coupe), "купе"}, {string(vehicle.Pickup), "пикап"}, {string(vehicle.Convertible), "кабриолет"},
		{string(vehicle.Commercial), "коммерческий"},
	}
)

func modelValue(f explorer.Filter) string {
	if f.Brand == "" && f.Model == "" {
		return ""
	}
	return f.Brand + "/" + f.Model
}

// num — число для поля формы: ноль — пустое поле.
func num[T ~int16 | ~int32 | ~int64 | ~int](v T) string {
	if v == 0 {
		return ""
	}
	return strconv.FormatInt(int64(v), 10)
}

func float(v float64) string {
	if v == 0 {
		return ""
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func asStrings[T ~string](vals []T) []string {
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = string(v)
	}
	return out
}

func contains(vals []string, v string) bool { return slices.Contains(vals, v) }

func hasRegion(regions []int16, code int16) bool { return slices.Contains(regions, code) }

// count — число с разделителями разрядов: 1 250 000.
func count(v int64) string {
	s := strconv.FormatInt(v, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteRune('\u00a0')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

func rub(v float64) string { return count(int64(math.Round(v))) + "\u00a0₽" }

func km(v *int32) string {
	if v == nil {
		return "—"
	}
	return count(int64(*v)) + "\u00a0км"
}

func ptrNum(v *int16) string {
	if v == nil {
		return "—"
	}
	return strconv.Itoa(int(*v))
}

func ratio(a, b float64) string {
	if b == 0 {
		return "—"
	}
	return strconv.FormatFloat(a/b, 'f', 2, 64)
}

func label(options []option, v *string) string {
	if v == nil {
		return "—"
	}
	for _, o := range options {
		if o.value == *v {
			return o.label
		}
	}
	return *v
}

func regionName(code *int16) string {
	if code == nil {
		return "за границей"
	}
	if n, ok := vehicle.RegionName(*code); ok {
		return n
	}
	return strconv.Itoa(int(*code))
}

func engine(volume, power *float64) string {
	var parts []string
	if volume != nil {
		parts = append(parts, strconv.FormatFloat(*volume, 'f', 1, 64)+"\u00a0л")
	}
	if power != nil {
		parts = append(parts, strconv.FormatFloat(*power, 'f', 0, 64)+"\u00a0л.с.")
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, ", ")
}

// dromURL пропускает в href только адреса Drom: данные пришли извне, javascript: и чужие сайты
// в ссылку не попадут.
func dromURL(s string) templ.SafeURL {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || (u.Host != "drom.ru" && !strings.HasSuffix(u.Host, ".drom.ru")) {
		return "#"
	}
	return templ.SafeURL(u.String())
}
