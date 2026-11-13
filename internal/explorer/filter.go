// Package explorer — выборки и статистика Market Explorer над архивом и живыми данными.
package explorer

import (
	"time"

	"github.com/rypleshhh/liquidrive/internal/vehicle"
)

// Filter — условия выборки. Нулевое значение поля — «без ограничения». Границы диапазонов
// включаются. Марка и модель обязательны: запрос всегда идёт по сегменту.
type Filter struct {
	Brand, Model string // слаги Drom: toyota, camry

	YearFrom, YearTo       int16
	MileageFrom, MileageTo int32   // км
	PriceFrom, PriceTo     int64   // ₽
	EngineFrom, EngineTo   float64 // объём двигателя, л
	PowerFrom, PowerTo     int16   // л.с.

	Regions       []int16 // коды регионов Drom
	Transmissions []vehicle.Transmission
	Fuels         []vehicle.Fuel
	Drives        []vehicle.Drive
	Bodies        []vehicle.Body
	Sellers       []vehicle.Seller

	PublishedFrom, PublishedTo time.Time // дата публикации на Drom; у живых — из карточки, у ~0,1 % её нет

	// По умолчанию из выборки исключаются новые машины у дилеров, машины за границей
	// и строки архива, где авторы датасета достроили коробку, топливо, привод, объём или мощность
	// (~3 % архива). Кузов достроен у половины архива, его так не исключить.
	IncludeNew, IncludeAbroad, IncludeImputed bool

	// Sort — порядок строк в таблице: price, mileage, year, published; минус в начале —
	// по убыванию. Пусто — по цене.
	Sort string
}

// Columns — как поля фильтра называются в конкретном запросе. Задаётся кодом, а не пользователем.
// Пустая строка — у источника такого поля нет.
type Columns struct {
	ID string // уникальный ключ строки: последний ключ сортировки, чтобы порядок был однозначным

	Brand, Model, Year, Mileage, Price, Engine, Power, Region string
	Transmission, Fuel, Drive, Body, Seller, Published        string

	// Логические выражения, истинные для строк, которые по умолчанию исключаются. Никогда
	// не NULL (проверяет TestExclusionFlagsAreNeverNull): NOT (...) можно писать без оглядки.
	New, Abroad, Imputed string
}

// ArchiveColumns — archive.drom_listing под псевдонимом a.
var ArchiveColumns = Columns{
	ID:    "a.row_num",
	Brand: "a.brand_slug", Model: "a.model_slug", Year: "a.year", Mileage: "a.mileage_km",
	Price: "a.price_rub", Engine: "a.engine_volume_l", Power: "a.power_hp", Region: "a.region_code",
	Transmission: "a.transmission", Fuel: "a.fuel", Drive: "a.drive", Body: "a.body", Seller: "a.seller",
	Published: "a.published_on",
	Abroad:    "a.region_code IS NULL",
	// imputed у 27 % строк NULL, а не пустой массив: без coalesce выражение было бы NULL,
	// и NOT (...) выбросил бы эти строки вместе с достроенными
	Imputed: "coalesce(a.imputed && ARRAY['transmission', 'fuel', 'drive', 'engine_volume_l', 'power_hp'], false)",
}

// LiveColumns — текущее состояние живых объявлений: listing под псевдонимом l.
var LiveColumns = Columns{
	ID:    "l.id",
	Brand: "l.brand_slug", Model: "l.model_slug", Year: "l.year", Mileage: "l.mileage_km",
	Price: "l.price_rub", Engine: "l.engine_volume_l", Power: "l.power_hp", Region: "l.region_code",
	Transmission: "l.transmission", Fuel: "l.fuel", Drive: "l.drive", Body: "l.body", Seller: "l.seller",
	Published: "l.published_on",
	New:       "l.is_new",
	Abroad:    "l.location_country_id IS NOT NULL",
}

// Query — условия выборки для подстановки в запрос.
type Query struct {
	Where   string         // условия через AND, без слова WHERE
	OrderBy string         // без слов ORDER BY
	Args    map[string]any // значения для именованных параметров (@name) в Where; префикс src_ занят источником
}

// LiveAsOfColumns — живые объявления на момент T: listing l и интервал состояния listing_state s.
// Условия на момент и статус (s.valid_during @> T, s.status = 'active') добавляет вызывающий код.
// Цена и пробег — на момент T; остальные признаки — из последней выдачи: у объявления они
// практически не меняются.
var LiveAsOfColumns = func() Columns {
	c := LiveColumns
	c.Price, c.Mileage = "s.price_rub", "s.mileage_km"
	return c
}()
