package drom

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Seller — тип продавца. Имена и контакты не собираются.
type Seller string

const (
	SellerPrivate        Seller = "private"
	SellerDealer         Seller = "dealer"
	SellerOfficialDealer Seller = "official_dealer"
)

// Card — карточка объявления. Коды справочников Drom (топливо, коробка, кузов)
// хранятся как есть: их расшифровка не нужна для истории и не должна гадаться.
type Card struct {
	ID               int64
	PriceRub         int64
	Year             int
	FuelCode         *int
	EngineVolumeL    *float64
	PowerHP          *int
	TransmissionCode *int
	DriveCode        *int
	FrameTypeCode    *int
	ColorCode        *int
	WheelCode        *int
	MileageKm        *int
	NoMileageInRF    bool   // «без пробега по РФ»
	Owners           string // как отдаёт Drom: one, two, ...
	HasDamage        bool
	HasDocs          bool
	Generation       string // «1 поколение, рестайлинг»
	Complectation    string
	ComplectationID  *int64 // id комплектации в каталоге Drom
	ModificationID   *int
	VINMask          string
	Description      string
	PublishedOn      *time.Time // календарная дата Drom, по всей видимости по Владивостоку
	Views            *int
	Seller           Seller
	SellerTenure     string // «6 месяцев на Дроме»
	MarketPriceRub   *int64 // оценка рыночной цены от Drom
	Sold             bool
	Archived         bool
	City             string
	PreviousListings *int // из краткого VIN-отчёта
	Registrations    *int
	Raw              json.RawMessage // нужные разделы JSON страницы, идут в raw_snapshot
}

// Разделы JSON карточки, которые сохраняются в raw_snapshot. Шапка, отзывы и контакты отбрасываются.
var cardSections = []string{
	"bullDescription", "additionalInfo", "geoInfo", "bullCounters", "priceWidgetData", "report",
	"soldNotification", "bullToArchiveNotification", "deletionReasonNotification",
	"constants", "privatePersonCard", "dealerCard",
}

type cardState struct {
	BullDescription struct {
		Fields []struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		} `json:"fields"`
	} `json:"bullDescription"`
	AdditionalInfo *struct {
		Visible string `json:"visible"`
	} `json:"additionalInfo"`
	GeoInfo []struct {
		Ftid string `json:"ftid"`
		Text string `json:"text"`
	} `json:"geoInfo"`
	BullCounters *struct {
		BullDate   string `json:"bullDate"`
		TotalViews *int   `json:"totalViews"`
	} `json:"bullCounters"`
	PriceWidgetData *struct {
		GoodDealConfig *struct {
			MarketPrice *int64 `json:"marketPrice"`
		} `json:"goodDealConfig"`
	} `json:"priceWidgetData"`
	Report *struct {
		Fields []struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"fields"`
	} `json:"report"`
	SoldNotification json.RawMessage `json:"soldNotification"`
	Constants        struct {
		BullID     int64 `json:"bullId"`
		Price      int64 `json:"price"`
		IsArchived bool  `json:"isArchived"`
	} `json:"constants"`
	PrivatePersonCard *struct {
		Age string `json:"age"`
	} `json:"privatePersonCard"`
	DealerCard *struct {
		Official bool   `json:"official"`
		Age      string `json:"age"`
	} `json:"dealerCard"`
}

var (
	notFoundMarker   = []byte("страница не существует")
	catalogIDRe      = regexp.MustCompile(`/(\d+)/?$`)
	previousListRe   = regexp.MustCompile(`^(\d+) предыдущ`)
	registrationsRe  = regexp.MustCompile(`^(\d+) запис\S* о регистрации`)
	nbspReplacer     = strings.NewReplacer(" ", " ")
	publishedDateFmt = "02.01.2006"
)

// ParseCard разбирает карточку объявления.
func ParseCard(page []byte) (Card, error) {
	page, err := toUTF8(page)
	if err != nil {
		return Card{}, err
	}
	body, ok := findScript(page, `data-drom-module="bull-page"`, `"bullDescription"`)
	if !ok {
		if bytes.Contains(page, notFoundMarker) {
			return Card{}, ErrNotFound
		}
		return Card{}, ErrNoData
	}
	return ParseCardSnapshot(body)
}

// ParseCardSnapshot разбирает JSON карточки: целиком со страницы или урезанный снимок из raw_snapshot.
func ParseCardSnapshot(body []byte) (Card, error) {
	var st cardState
	if err := json.Unmarshal(body, &st); err != nil {
		return Card{}, fmt.Errorf("card state: %w", err)
	}
	if st.Constants.BullID == 0 {
		return Card{}, fmt.Errorf("card state: missing bullId")
	}

	c := Card{
		ID:       st.Constants.BullID,
		PriceRub: st.Constants.Price,
		Archived: st.Constants.IsArchived,
		Sold:     len(st.SoldNotification) > 0 && string(st.SoldNotification) != "null",
	}
	if err := c.applyFields(st); err != nil {
		return Card{}, err
	}
	c.applyMeta(st)
	raw, err := cardSnapshot(body)
	if err != nil {
		return Card{}, err
	}
	c.Raw = raw
	return c, nil
}

func (c *Card) applyFields(st cardState) error {
	for _, f := range st.BullDescription.Fields {
		var err error
		switch f.Type {
		case "year":
			err = json.Unmarshal(f.Payload, &c.Year)
		case "engine":
			var p struct {
				Fuel   *int     `json:"fuel"`
				Volume *float64 `json:"volume"`
			}
			err = json.Unmarshal(f.Payload, &p)
			c.FuelCode, c.EngineVolumeL = p.Fuel, p.Volume
		case "power":
			var p struct {
				Power *int `json:"power"`
			}
			err = json.Unmarshal(f.Payload, &p)
			c.PowerHP = p.Power
		case "transmission":
			err = json.Unmarshal(f.Payload, &c.TransmissionCode)
		case "drive":
			err = json.Unmarshal(f.Payload, &c.DriveCode)
		case "frameType":
			err = json.Unmarshal(f.Payload, &c.FrameTypeCode)
		case "wheel":
			err = json.Unmarshal(f.Payload, &c.WheelCode)
		case "color":
			var p struct {
				Color *int `json:"color"`
			}
			err = json.Unmarshal(f.Payload, &p)
			c.ColorCode = p.Color
		case "mileage":
			var p struct {
				Mileage                *int `json:"mileage"`
				WithoutMileageInRussia bool `json:"withoutMileageInRussia"`
			}
			err = json.Unmarshal(f.Payload, &p)
			c.MileageKm, c.NoMileageInRF = p.Mileage, p.WithoutMileageInRussia
		case "numberOfOwners":
			err = json.Unmarshal(f.Payload, &c.Owners)
		case "specialDescription":
			var p struct {
				HasDamage bool `json:"hasDamage"`
				HasDocs   bool `json:"hasDocs"`
			}
			err = json.Unmarshal(f.Payload, &p)
			c.HasDamage, c.HasDocs = p.HasDamage, p.HasDocs
		case "generation":
			var p struct {
				Name string `json:"generationName"`
			}
			err = json.Unmarshal(f.Payload, &p)
			c.Generation = p.Name
		case "complectation":
			var p struct {
				Name string `json:"complectationName"`
				URL  string `json:"catalogComplectationUrl"`
			}
			err = json.Unmarshal(f.Payload, &p)
			c.Complectation = p.Name
			c.ComplectationID = catalogID(p.URL)
		case "frame":
			var p struct {
				Number string `json:"frameNumber"`
			}
			err = json.Unmarshal(f.Payload, &p)
			c.VINMask = p.Number
		case "modificationId":
			err = json.Unmarshal(f.Payload, &c.ModificationID)
		}
		if err != nil {
			return fmt.Errorf("field %s: %w", f.Type, err)
		}
	}
	return nil
}

func (c *Card) applyMeta(st cardState) {
	if st.AdditionalInfo != nil {
		c.Description = st.AdditionalInfo.Visible
	}
	for _, g := range st.GeoInfo {
		if g.Ftid == "city" {
			c.City = g.Text
		}
	}
	if bc := st.BullCounters; bc != nil {
		c.Views = bc.TotalViews
		if d, err := time.Parse(publishedDateFmt, bc.BullDate); err == nil {
			c.PublishedOn = &d
		}
	}
	if pw := st.PriceWidgetData; pw != nil && pw.GoodDealConfig != nil {
		c.MarketPriceRub = pw.GoodDealConfig.MarketPrice
	}
	switch {
	case st.DealerCard != nil && st.DealerCard.Official:
		c.Seller, c.SellerTenure = SellerOfficialDealer, st.DealerCard.Age
	case st.DealerCard != nil:
		c.Seller, c.SellerTenure = SellerDealer, st.DealerCard.Age
	case st.PrivatePersonCard != nil:
		c.Seller, c.SellerTenure = SellerPrivate, st.PrivatePersonCard.Age
	}
	c.SellerTenure = nbspReplacer.Replace(c.SellerTenure)
	if st.Report != nil {
		for _, f := range st.Report.Fields {
			if f.Type != "report_item" {
				continue
			}
			if n, ok := leadingCount(previousListRe, f.Value); ok {
				c.PreviousListings = &n
			}
			if n, ok := leadingCount(registrationsRe, f.Value); ok {
				c.Registrations = &n
			}
		}
	}
}

func catalogID(url string) *int64 {
	m := catalogIDRe.FindStringSubmatch(url)
	if m == nil {
		return nil
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return nil
	}
	return &id
}

func leadingCount(re *regexp.Regexp, s string) (int, bool) {
	m := re.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// cardSnapshot оставляет нужные разделы и убирает аватар. Ключи map при маршалинге
// сортируются, поэтому снимок детерминирован.
func cardSnapshot(body []byte) (json.RawMessage, error) {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(body, &all); err != nil {
		return nil, fmt.Errorf("card snapshot: %w", err)
	}
	keep := make(map[string]json.RawMessage, len(cardSections))
	for _, k := range cardSections {
		if v, ok := all[k]; ok {
			keep[k] = v
		}
	}
	if ppc, ok := keep["privatePersonCard"]; ok && string(ppc) != "null" {
		var p map[string]json.RawMessage
		if err := json.Unmarshal(ppc, &p); err != nil {
			return nil, fmt.Errorf("card snapshot: privatePersonCard: %w", err)
		}
		delete(p, "avatar")
		b, err := json.Marshal(p)
		if err != nil {
			return nil, fmt.Errorf("card snapshot: %w", err)
		}
		keep["privatePersonCard"] = b
	}
	out, err := json.Marshal(keep)
	if err != nil {
		return nil, fmt.Errorf("card snapshot: %w", err)
	}
	return out, nil
}
