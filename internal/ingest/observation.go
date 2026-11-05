// Package ingest превращает разобранные страницы в объявления, снимки, наблюдения и события.
package ingest

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/rypleshhh/liquidrive/internal/source/drom"
)

const (
	sourceDrom int16 = 1

	kindSearch = "search"
	kindCard   = "card"

	statusActive   = "active"
	statusSold     = "sold"
	statusRemoved  = "removed"
	statusArchived = "archived"
)

// notFoundPayload — снимок удалённого объявления: статус тоже выводится из снимка,
// поэтому reprocess восстанавливает и его.
var notFoundPayload = []byte(`{"notFound": true}`)

// state — то, что сравнивается между соседними наблюдениями.
type state struct {
	Status      string
	PriceRub    *int64
	MileageKm   *int32
	Description *string // только у карточки
}

type observation struct {
	kind    string
	payload []byte
	hash    []byte
	state   state
	marks   *marks // только у выдачи
}

// marks — признаки объявления из меток выдачи, хранятся в listing.
type marks struct {
	New       bool
	CountryID *int16
}

// searchObservation: hash считается по полям, которые несут смысл. Порядок фото,
// продвижение и относительная дата меняются без изменения машины.
func searchObservation(item drom.SearchItem) (observation, error) {
	normalized := struct {
		Price      int64
		Mileage    *int
		Sold       bool
		Dealer     bool
		Title      string
		Subtitle   string
		Location   string
		Attributes []string
		// omitempty: у объявлений без меток hash остался прежним, иначе каждое получило бы второй снимок
		New       bool `json:",omitempty"`
		CountryID *int `json:",omitempty"`
	}{item.PriceRub, item.MileageKm, item.Sold, item.Dealer, item.Title, item.Subtitle, item.Location, item.Attributes,
		item.New, item.CountryID}
	hash, err := hashOf(normalized)
	if err != nil {
		return observation{}, err
	}
	st := state{Status: statusActive, PriceRub: &item.PriceRub, MileageKm: toInt32(item.MileageKm)}
	if item.Sold {
		st.Status = statusSold
	}
	m := &marks{New: item.New, CountryID: toInt16(item.CountryID)}
	return observation{kind: kindSearch, payload: item.Raw, hash: hash, state: st, marks: m}, nil
}

// cardObservation: просмотры растут при каждом заходе и в hash не входят.
func cardObservation(card drom.Card) (observation, error) {
	normalized := card
	normalized.Raw, normalized.Views = nil, nil
	hash, err := hashOf(normalized)
	if err != nil {
		return observation{}, err
	}
	st := state{Status: statusActive, PriceRub: &card.PriceRub, MileageKm: toInt32(card.MileageKm)}
	switch {
	case card.Sold:
		st.Status = statusSold
	case card.Archived:
		st.Status = statusArchived
	}
	if card.Description != "" {
		st.Description = &card.Description
	}
	return observation{kind: kindCard, payload: card.Raw, hash: hash, state: st}, nil
}

func notFoundObservation() observation {
	sum := sha256.Sum256(notFoundPayload)
	return observation{kind: kindCard, payload: notFoundPayload, hash: sum[:], state: state{Status: statusRemoved}}
}

// observationFromSnapshot восстанавливает наблюдение из сохранённого снимка для reprocess.
func observationFromSnapshot(kind string, payload []byte) (observation, error) {
	switch kind {
	case kindSearch:
		item, err := drom.ParseSearchItem(payload)
		if err != nil {
			return observation{}, fmt.Errorf("search snapshot: %w", err)
		}
		item.Raw = payload
		return searchObservation(item)
	case kindCard:
		var probe struct {
			NotFound bool `json:"notFound"`
		}
		if json.Unmarshal(payload, &probe) == nil && probe.NotFound {
			return notFoundObservation(), nil
		}
		card, err := drom.ParseCardSnapshot(payload)
		if err != nil {
			return observation{}, fmt.Errorf("card snapshot: %w", err)
		}
		return cardObservation(card)
	default:
		return observation{}, fmt.Errorf("unknown snapshot kind %q", kind)
	}
}

type event struct {
	Kind     string
	OldValue *string
	NewValue *string
}

// diff вычисляет события между соседними наблюдениями. prev — предыдущее наблюдение
// любого вида, prevDescription — описание из предыдущей карточки.
func diff(prev *state, prevDescription *string, cur state) []event {
	if prev == nil {
		return []event{{Kind: "appeared", NewValue: formatInt(cur.PriceRub)}}
	}
	var out []event
	if prev.Status != cur.Status {
		out = append(out, event{Kind: "status", OldValue: &prev.Status, NewValue: &cur.Status})
	}
	if prev.PriceRub != nil && cur.PriceRub != nil && *prev.PriceRub != *cur.PriceRub {
		out = append(out, event{Kind: "price", OldValue: formatInt(prev.PriceRub), NewValue: formatInt(cur.PriceRub)})
	}
	// у новых машин в выдаче нет пробега, nil → число событием не считается
	if prev.MileageKm != nil && cur.MileageKm != nil && *prev.MileageKm != *cur.MileageKm {
		out = append(out, event{Kind: "mileage", OldValue: formatInt(prev.MileageKm), NewValue: formatInt(cur.MileageKm)})
	}
	if prevDescription != nil && cur.Description != nil && *prevDescription != *cur.Description {
		out = append(out, event{Kind: "description", OldValue: prevDescription, NewValue: cur.Description})
	}
	return out
}

// changed: изменилось то, ради чего стоит запросить карточку.
func changed(events []event) bool {
	for _, e := range events {
		switch e.Kind {
		case "appeared", "status", "price", "mileage":
			return true
		}
	}
	return false
}

func hashOf(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("hash: %w", err)
	}
	sum := sha256.Sum256(b)
	return sum[:], nil
}

func toInt32(v *int) *int32 {
	if v == nil {
		return nil
	}
	n := int32(*v)
	return &n
}

func formatInt[T int32 | int64](v *T) *string {
	if v == nil {
		return nil
	}
	s := strconv.FormatInt(int64(*v), 10)
	return &s
}
