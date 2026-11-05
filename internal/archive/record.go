// Package archive загружает архив объявлений Drom из CSV в схему archive.
package archive

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/rypleshhh/liquidrive/internal/vehicle"
)

// Индексы колонок CSV. На них же ссылаются служебные колонки датасета.
const (
	colName = iota
	colYear
	colURL
	colPublished
	colPrice
	colViews
	colHidden
	colEngineVolume
	colEngineType
	colPower
	colTransmission
	colDrive
	colMileage
	colSteering
	colGeneration
	colRestyling
	colColor
	colConfigurations
	colSeller
	colSpecialMarks
	colBodyTypes
	colVIN
	colInspection
	colBodyNumber
	colBrand
	colCity
	colRegion
	colMacroRegion
	// 28–44 и 46–54: грузовики и спецтехника, в архиве пустые
	colOwners        = 45
	colCorrectedCols = 55
	colCorrectedVals = 56
	colImputedCols   = 57
	columnCount      = 58
)

type column struct {
	header string // заголовок в CSV
	field  string // колонка в archive.drom_listing
}

var columns = map[int]column{
	colName:           {"Название машины", "name"},
	colYear:           {"Год", "year"},
	colURL:            {"Ссылка", "url"},
	colPublished:      {"Дата размещения объявления", "published_on"},
	colPrice:          {"Цена", "price_rub"},
	colViews:          {"Кол-во просмотров", "views"},
	colHidden:         {"Скрыто", "hidden"},
	colEngineVolume:   {"Объем двигателя", "engine_volume_l"},
	colEngineType:     {"Тип двигателя", "fuel"},
	colPower:          {"Мощность", "power_hp"},
	colTransmission:   {"Коробка передач", "transmission"},
	colDrive:          {"Привод", "drive"},
	colMileage:        {"Пробег", "mileage_km"},
	colSteering:       {"Руль", "steering"},
	colGeneration:     {"Поколение", "generation"},
	colRestyling:      {"Рестайлинг", "restyling"},
	colColor:          {"Цвет", "color"},
	colConfigurations: {"Комплектация", "configurations"},
	colSeller:         {"Владелец", "seller"},
	colSpecialMarks:   {"Особые отметки", "special_marks"},
	colBodyTypes:      {"Тип кузова", "body_types"},
	colVIN:            {"VIN", "vin_mask"},
	colInspection:     {"Проверено", "inspection"},
	colBodyNumber:     {"Номер кузова", "body_number_mask"},
	colBrand:          {"Метка", "brand_slug"},
	colCity:           {"Город", "city"},
	colRegion:         {"Регион", "region"},
	colMacroRegion:    {"Макро-регион", "macro_region"},
	colOwners:         {"Владельцы", "owners_count"},
	colCorrectedCols:  {"Ошибка_ст", "corrected"},
	colCorrectedVals:  {"Ошибка_знач", "corrected_from"},
	colImputedCols:    {"Пропуски в данных", "imputed"},
}

// Порядок совпадает с Record.values.
var copyColumns = []string{
	"row_num", "external_id", "url", "city_slug", "brand_slug", "model_slug", "name",
	"year", "published_on", "price_rub", "views", "hidden", "engine_volume_l", "fuel",
	"power_hp", "transmission", "drive", "mileage_km", "steering", "generation", "restyling",
	"color", "configurations", "seller", "seller_tenure", "special_marks", "body_types", "body",
	"vin_mask", "inspection", "body_number_mask", "city", "region", "region_code", "macro_region",
	"owners_count", "imputed", "corrected", "corrected_from", "no_reference_config",
}

var sellerTypes = []string{"Частное лицо", "Собственник", "Фирма"}

// Record — одна строка архива после разбора.
type Record struct {
	RowNum            int64
	ExternalID        int64
	URL               string
	CitySlug          string
	BrandSlug         string
	ModelSlug         string
	Name              string
	Year              int16
	PublishedOn       time.Time
	PriceRub          int64
	Views             *int32
	Hidden            *bool
	EngineVolumeL     *float64
	Fuel              *string // значение словаря vehicle
	PowerHP           *float64
	Transmission      *string // значение словаря vehicle
	Drive             *string // значение словаря vehicle
	MileageKm         *int32
	Steering          *string
	Generation        *int16
	Restyling         *int16
	Color             *string
	Configurations    []string
	Seller            *string // значение словаря vehicle
	SellerTenure      *string
	SpecialMarks      *string
	BodyTypes         []string // подписи архива как есть
	Body              *string  // значение словаря vehicle; NULL, если подписи указывают на разные кузова
	VINMask           *string
	Inspection        *string
	BodyNumberMask    *string
	City              string
	Region            string
	RegionCode        *int16 // код региона Drom; NULL — за пределами России
	MacroRegion       string
	OwnersCount       *int16
	Imputed           []string
	Corrected         []string
	CorrectedFrom     map[string]string
	NoReferenceConfig bool

	// Unmapped — колонки с подписью, которой нет в словаре vehicle. Значение в них NULL,
	// строка всё равно загружается; итог считается в Stats.Unmapped.
	Unmapped []string
}

var keptColumns = func() (kept [columnCount]bool) {
	for i := range columns {
		kept[i] = true
	}
	return kept
}()

func checkHeader(header []string) error {
	if len(header) != columnCount {
		return fmt.Errorf("expected %d columns, got %d", columnCount, len(header))
	}
	for i, c := range columns {
		if header[i] != c.header {
			return fmt.Errorf("column %d: expected %q, got %q", i, c.header, header[i])
		}
	}
	return nil
}

// parseRecord разбирает строку CSV.
func parseRecord(fields []string) (Record, error) {
	var r Record
	if len(fields) != columnCount {
		return r, fmt.Errorf("expected %d fields, got %d", columnCount, len(fields))
	}
	for i, v := range fields {
		if !keptColumns[i] && v != "" {
			return r, fmt.Errorf("column %d: unexpected value in dropped column", i)
		}
	}

	var err error
	wrap := func(i int, e error) error { return fmt.Errorf("%s: %w", columns[i].header, e) }

	if r.Name, err = required(fields[colName]); err != nil {
		return r, wrap(colName, err)
	}
	if r.URL, err = required(fields[colURL]); err != nil {
		return r, wrap(colURL, err)
	}
	if r.CitySlug, r.ModelSlug, r.ExternalID, err = parseURL(r.URL); err != nil {
		return r, wrap(colURL, err)
	}
	year, err := parseInt(fields[colYear], 1900, 2100)
	if err != nil {
		return r, wrap(colYear, err)
	}
	r.Year = int16(year)
	if r.PublishedOn, err = time.Parse(time.DateOnly, fields[colPublished]); err != nil {
		return r, wrap(colPublished, err)
	}
	if r.PriceRub, err = parseInt(fields[colPrice], 1, math.MaxInt64); err != nil {
		return r, wrap(colPrice, err)
	}
	for i, dst := range map[int]*string{
		colBrand: &r.BrandSlug, colCity: &r.City, colRegion: &r.Region, colMacroRegion: &r.MacroRegion,
	} {
		if *dst, err = required(fields[i]); err != nil {
			return r, wrap(i, err)
		}
	}

	if r.Views, err = optInt32(fields[colViews]); err != nil {
		return r, wrap(colViews, err)
	}
	if r.Hidden, err = optBool(fields[colHidden]); err != nil {
		return r, wrap(colHidden, err)
	}
	if r.EngineVolumeL, err = optDecimal(fields[colEngineVolume], 99.9); err != nil {
		return r, wrap(colEngineVolume, err)
	}
	if r.PowerHP, err = optDecimal(fields[colPower], 9999.9); err != nil {
		return r, wrap(colPower, err)
	}
	if r.MileageKm, err = optInt32(fields[colMileage]); err != nil {
		return r, wrap(colMileage, err)
	}
	if r.Generation, err = optInt16(fields[colGeneration]); err != nil {
		return r, wrap(colGeneration, err)
	}
	if r.Restyling, err = optInt16(fields[colRestyling]); err != nil {
		return r, wrap(colRestyling, err)
	}
	if r.OwnersCount, err = parseOwners(fields[colOwners]); err != nil {
		return r, wrap(colOwners, err)
	}

	r.Fuel = normalize(&r, colEngineType, fields[colEngineType], vehicle.ParseFuel)
	r.Transmission = normalize(&r, colTransmission, fields[colTransmission], vehicle.ParseTransmission)
	r.Drive = normalize(&r, colDrive, fields[colDrive], vehicle.ParseDrive)
	r.Steering = optText(fields[colSteering])
	r.Color = optText(fields[colColor])
	r.SpecialMarks = optText(fields[colSpecialMarks])
	r.VINMask = optText(fields[colVIN])
	r.Inspection = optText(fields[colInspection])
	r.BodyNumberMask = optText(fields[colBodyNumber])
	r.Configurations = splitAlternatives(fields[colConfigurations])
	r.BodyTypes = splitAlternatives(fields[colBodyTypes])
	if body, ok := vehicle.ParseBodies(r.BodyTypes); !ok {
		r.Unmapped = append(r.Unmapped, columns[colBodyTypes].field)
	} else if body != "" {
		r.Body = ptrTo(string(body))
	}
	sellerType, tenure := splitSeller(fields[colSeller])
	r.SellerTenure = tenure
	if sellerType != nil {
		r.Seller = normalize(&r, colSeller, *sellerType, vehicle.ParseSeller)
	}
	switch code, abroad, ok := vehicle.RegionByName(r.Region); {
	case !ok:
		r.Unmapped = append(r.Unmapped, columns[colRegion].field)
	case !abroad:
		r.RegionCode = &code
	}

	if r.Imputed, _, err = parseColumnList(fields[colImputedCols]); err != nil {
		return r, wrap(colImputedCols, err)
	}
	if r.Corrected, r.NoReferenceConfig, err = parseColumnList(fields[colCorrectedCols]); err != nil {
		return r, wrap(colCorrectedCols, err)
	}
	r.CorrectedFrom = parseCorrections(fields[colCorrectedCols], fields[colCorrectedVals])
	return r, nil
}

// correctionsUnmapped: исправления есть, но исходные значения не разложились по колонкам.
func (r Record) correctionsUnmapped() bool {
	return len(r.Corrected) > 0 && r.CorrectedFrom == nil
}

func (r Record) values() []any {
	return []any{
		r.RowNum, r.ExternalID, r.URL, r.CitySlug, r.BrandSlug, r.ModelSlug, r.Name,
		r.Year, r.PublishedOn, r.PriceRub, r.Views, r.Hidden, r.EngineVolumeL, r.Fuel,
		r.PowerHP, r.Transmission, r.Drive, r.MileageKm, r.Steering, r.Generation, r.Restyling,
		r.Color, nilIfEmpty(r.Configurations), r.Seller, r.SellerTenure, r.SpecialMarks,
		nilIfEmpty(r.BodyTypes), r.Body, r.VINMask, r.Inspection, r.BodyNumberMask, r.City, r.Region,
		r.RegionCode, r.MacroRegion, r.OwnersCount, nilIfEmpty(r.Imputed), nilIfEmpty(r.Corrected),
		nilIfEmptyMap(r.CorrectedFrom), r.NoReferenceConfig,
	}
}

// normalize переводит подпись архива в значение словаря vehicle. Незнакомая подпись строку
// не отклоняет: значение становится NULL, колонка попадает в r.Unmapped.
func normalize[T ~string](r *Record, col int, s string, parse func(string) (T, bool)) *string {
	if s == "" {
		return nil
	}
	v, ok := parse(s)
	if !ok {
		r.Unmapped = append(r.Unmapped, columns[col].field)
		return nil
	}
	if v == "" {
		return nil // подпись известна, но признака не несёт
	}
	return ptrTo(string(v))
}

func ptrTo[T any](v T) *T { return &v }

// parseURL: https://auto.drom.ru/{город}/{марка}/{модель}/{id}.html
func parseURL(u string) (city, model string, id int64, err error) {
	parts := strings.Split(u, "/")
	if len(parts) != 7 || parts[0] != "https:" || !strings.HasSuffix(parts[2], "drom.ru") {
		return "", "", 0, fmt.Errorf("unexpected url format %q", u)
	}
	idPart, ok := strings.CutSuffix(parts[6], ".html")
	if !ok {
		return "", "", 0, fmt.Errorf("unexpected url format %q", u)
	}
	id, err = strconv.ParseInt(idPart, 10, 64)
	if err != nil {
		return "", "", 0, fmt.Errorf("listing id: %w", err)
	}
	return parts[3], parts[5], id, nil
}

func required(s string) (string, error) {
	if s == "" {
		return "", errors.New("empty value")
	}
	return s, nil
}

// parseInt принимает и "2009", и "2009.0": pandas выгрузил целые как float.
func parseInt(s string, lo, hi int64) (int64, error) {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, err
	}
	if f != math.Trunc(f) {
		return 0, fmt.Errorf("not an integer: %q", s)
	}
	if f < float64(lo) || f > float64(hi) {
		return 0, fmt.Errorf("out of range [%d, %d]: %q", lo, hi, s)
	}
	return int64(f), nil
}

func optInt32(s string) (*int32, error) {
	if s == "" {
		return nil, nil
	}
	v, err := parseInt(s, 0, math.MaxInt32)
	if err != nil {
		return nil, err
	}
	n := int32(v)
	return &n, nil
}

func optInt16(s string) (*int16, error) {
	if s == "" {
		return nil, nil
	}
	v, err := parseInt(s, 0, math.MaxInt16)
	if err != nil {
		return nil, err
	}
	n := int16(v)
	return &n, nil
}

// optDecimal округляет до десятых: в исходнике встречается 1.6000000000000003.
func optDecimal(s string, hi float64) (*float64, error) {
	if s == "" {
		return nil, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, err
	}
	f = math.Round(f*10) / 10
	if f < 0 || f > hi {
		return nil, fmt.Errorf("out of range [0, %g]: %q", hi, s)
	}
	return &f, nil
}

func optBool(s string) (*bool, error) {
	var b bool
	switch s {
	case "":
		return nil, nil
	case "0.0", "0":
		b = false
	case "1.0", "1":
		b = true
	default:
		return nil, fmt.Errorf("not a boolean: %q", s)
	}
	return &b, nil
}

func optText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func parseOwners(s string) (*int16, error) {
	if s == "4 и более" {
		n := int16(4)
		return &n, nil
	}
	if s == "" {
		return nil, nil
	}
	v, err := parseInt(s, 1, 4)
	if err != nil {
		return nil, err
	}
	n := int16(v)
	return &n, nil
}

// splitAlternatives: несколько подходящих комплектаций или кузовов разделены "//".
func splitAlternatives(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for part := range strings.SplitSeq(s, "//") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// splitSeller: "Частное лицо7 лет на Дроме" → тип и стаж на площадке.
func splitSeller(s string) (typ, tenure *string) {
	if s == "" {
		return nil, nil
	}
	for _, t := range sellerTypes {
		rest, ok := strings.CutPrefix(s, t)
		if !ok {
			continue
		}
		rest = strings.TrimSpace(strings.TrimPrefix(strings.ReplaceAll(rest, " ", " "), ","))
		return &t, optText(rest)
	}
	return &s, nil
}

// parseColumnList: "9, 14, 15, " → имена колонок. -1 означает «модели нет в справочнике».
func parseColumnList(s string) (names []string, noReference bool, err error) {
	if s == "" {
		return nil, false, nil
	}
	for part := range strings.SplitSeq(strings.TrimSuffix(s, ", "), ", ") {
		idx, err := strconv.Atoi(part)
		if err != nil {
			return nil, false, fmt.Errorf("column index %q: %w", part, err)
		}
		if idx == -1 {
			noReference = true
			continue
		}
		c, ok := columns[idx]
		if !ok {
			return nil, false, fmt.Errorf("unknown column index %d", idx)
		}
		names = append(names, c.field)
	}
	return names, noReference, nil
}

// parseCorrections сопоставляет индексы колонок с исходными значениями по позиции.
// Разделитель ", " встречается внутри комплектаций: тогда число частей не совпадает и
// результат nil. Индексы уже проверены parseColumnList.
func parseCorrections(cols, vals string) map[string]string {
	if cols == "" {
		return nil
	}
	idxs := strings.Split(strings.TrimSuffix(cols, ", "), ", ")
	values := strings.Split(strings.TrimSuffix(vals, ", "), ", ")
	if len(idxs) != len(values) {
		return nil
	}
	out := make(map[string]string, len(idxs))
	for i, part := range idxs {
		idx, _ := strconv.Atoi(part)
		if idx == -1 {
			continue
		}
		out[columns[idx].field] = values[i]
	}
	return out
}

func nilIfEmpty(s []string) any {
	if len(s) == 0 {
		return nil
	}
	return s
}

func nilIfEmptyMap(m map[string]string) any {
	if len(m) == 0 {
		return nil
	}
	return m
}
