package drom

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// PageSize — объявлений на странице выдачи.
const PageSize = 20

// SearchPage — одна страница выдачи.
type SearchPage struct {
	Total int // объявлений по запросу всего
	Page  int
	// PageLimit — сколько страниц Drom отдаёт по одному запросу (на 2026-11 — 100).
	// За пределом лимита Items пуст.
	PageLimit int
	Items     []SearchItem
}

// SearchItem — объявление в выдаче.
type SearchItem struct {
	ID         int64
	URL        string
	Title      string
	Subtitle   string // комплектация
	Year       int    // из заголовка «Лада Веста, 2024»; 0, если не разобрался
	PriceRub   int64
	MileageKm  *int // у новых машин пробега нет
	Attributes []string
	Sold       bool
	Dealer     bool
	Location   string
	FrameType  int             // код типа кузова Drom; 0 — не указан
	New        bool            // метка «новая машина у дилера»
	CountryID  *int            // машина за границей: код страны Drom, 31 — Беларусь; nil — в России
	Raw        json.RawMessage // исходный объект Drom, идёт в raw_snapshot
}

// Метки объявления в выдаче (marks[].type). Разобраны только нужные: 4, 7 и 14 пока не используются.
const (
	markNew    = 2  // новая машина у официального дилера
	markAbroad = 13 // машина за границей, страна в locationCountryId; город в выдаче — город размещения объявления
)

type searchState struct {
	BullList struct {
		BullsData []struct {
			Bulls      []json.RawMessage `json:"bulls"`
			Pagination struct {
				Page  int `json:"page"`
				Total int `json:"total"`
			} `json:"pagination"`
		} `json:"bullsData"`
	} `json:"bullList"`
	OverflowMessage *struct {
		PageLimit   int `json:"pageLimit"`
		CurrentPage int `json:"currentPage"`
	} `json:"overflowMessage"`
}

type bull struct {
	BullID        int64   `json:"bullId"`
	Price         int64   `json:"price"`
	URL           string  `json:"url"`
	Title         string  `json:"title"`
	Subtitle      *string `json:"subtitle"`
	Sold          bool    `json:"sold"`
	HasDealerName bool    `json:"hasDealerName"`
	Location      string  `json:"location"`
	Attributes    []struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	} `json:"attributes"`
	FrameType int `json:"frameType"`
	Marks     []struct {
		Type      int  `json:"type"`
		CountryID *int `json:"locationCountryId"`
	} `json:"marks"`
}

var (
	titleYearRe = regexp.MustCompile(`, (\d{4})$`)
	mileageRe   = regexp.MustCompile(`^([\d\s\x{a0}]+)км$`)
)

// ParseSearch разбирает страницу выдачи.
func ParseSearch(page []byte) (SearchPage, error) {
	page, err := toUTF8(page)
	if err != nil {
		return SearchPage{}, err
	}
	body, ok := findScript(page, "application/json", `"bullList"`)
	if !ok {
		return SearchPage{}, ErrNoData
	}
	var state searchState
	if err := json.Unmarshal(body, &state); err != nil {
		return SearchPage{}, fmt.Errorf("search state: %w", err)
	}

	var res SearchPage
	if o := state.OverflowMessage; o != nil {
		res.PageLimit, res.Page = o.PageLimit, o.CurrentPage
	}
	if len(state.BullList.BullsData) == 0 {
		return res, nil
	}
	data := state.BullList.BullsData[0]
	res.Total, res.Page = data.Pagination.Total, data.Pagination.Page
	for i, raw := range data.Bulls {
		item, err := ParseSearchItem(raw)
		if err != nil {
			return SearchPage{}, fmt.Errorf("bull %d: %w", i, err)
		}
		res.Items = append(res.Items, item)
	}
	return res, nil
}

// ParseSearchItem разбирает один объект выдачи. Нужен и reprocess: в raw_snapshot лежит именно он.
func ParseSearchItem(raw json.RawMessage) (SearchItem, error) {
	var b bull
	if err := json.Unmarshal(raw, &b); err != nil {
		return SearchItem{}, err
	}
	if b.BullID == 0 || b.URL == "" {
		return SearchItem{}, fmt.Errorf("missing id or url")
	}
	item := SearchItem{
		ID:        b.BullID,
		URL:       b.URL,
		Title:     b.Title,
		PriceRub:  b.Price,
		Sold:      b.Sold,
		Dealer:    b.HasDealerName,
		Location:  b.Location,
		FrameType: b.FrameType,
		Raw:       raw,
	}
	if b.Subtitle != nil {
		item.Subtitle = *b.Subtitle
	}
	if m := titleYearRe.FindStringSubmatch(b.Title); m != nil {
		item.Year, _ = strconv.Atoi(m[1])
	}
	for _, mark := range b.Marks {
		switch mark.Type {
		case markNew:
			item.New = true
		case markAbroad:
			item.CountryID = mark.CountryID
		}
	}
	for _, a := range b.Attributes {
		var text string
		if json.Unmarshal(a.Payload, &text) != nil {
			continue // цвет приходит числовым кодом
		}
		item.Attributes = append(item.Attributes, text)
		if km, ok := parseMileage(text); ok {
			item.MileageKm = &km
		}
	}
	return item, nil
}

// parseMileage: «103 487 км» → 103487.
func parseMileage(s string) (int, bool) {
	m := mileageRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, m[1])
	km, err := strconv.Atoi(digits)
	return km, err == nil
}

// ListingURL — части адреса объявления: https://auto.drom.ru/{город}/{марка}/{модель}/{id}.html
type ListingURL struct {
	City  string
	Brand string
	Model string
	ID    int64
}

// ParseListingURL разбирает адрес объявления.
func ParseListingURL(u string) (ListingURL, error) {
	parts := strings.Split(u, "/")
	if len(parts) != 7 || parts[0] != "https:" || !strings.HasSuffix(parts[2], "drom.ru") {
		return ListingURL{}, fmt.Errorf("unexpected listing url %q", u)
	}
	idPart, ok := strings.CutSuffix(parts[6], ".html")
	if !ok {
		return ListingURL{}, fmt.Errorf("unexpected listing url %q", u)
	}
	id, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil {
		return ListingURL{}, fmt.Errorf("listing id in %q: %w", u, err)
	}
	return ListingURL{City: parts[3], Brand: parts[4], Model: parts[5], ID: id}, nil
}
