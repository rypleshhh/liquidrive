package ingest

import (
	"bytes"
	"encoding/hex"
	"reflect"
	"testing"

	"github.com/rypleshhh/liquidrive/internal/source/drom"
)

func ptr[T any](v T) *T { return &v }

func TestDiff(t *testing.T) {
	base := state{Status: statusActive, PriceRub: ptr(int64(1000000)), MileageKm: ptr(int32(50000))}
	with := func(f func(s *state)) state {
		s := base
		f(&s)
		return s
	}
	tests := []struct {
		name     string
		prev     *state
		prevDesc *string
		cur      state
		want     []event
	}{
		{
			name: "first observation",
			cur:  base,
			want: []event{{Kind: "appeared", NewValue: ptr("1000000")}},
		},
		{
			name: "nothing changed",
			prev: &base, cur: base,
		},
		{
			name: "price drop",
			prev: &base,
			cur:  with(func(s *state) { s.PriceRub = ptr(int64(950000)) }),
			want: []event{{Kind: "price", OldValue: ptr("1000000"), NewValue: ptr("950000")}},
		},
		{
			name: "sold with new price",
			prev: &base,
			cur:  with(func(s *state) { s.Status = statusSold; s.PriceRub = ptr(int64(990000)) }),
			want: []event{
				{Kind: "status", OldValue: ptr(statusActive), NewValue: ptr(statusSold)},
				{Kind: "price", OldValue: ptr("1000000"), NewValue: ptr("990000")},
			},
		},
		{
			name: "mileage rolled back",
			prev: &base,
			cur:  with(func(s *state) { s.MileageKm = ptr(int32(30000)) }),
			want: []event{{Kind: "mileage", OldValue: ptr("50000"), NewValue: ptr("30000")}},
		},
		{
			name: "mileage appears for a new car",
			prev: ptr(with(func(s *state) { s.MileageKm = nil })),
			cur:  base,
		},
		{
			name: "removed: no price in observation",
			prev: &base,
			cur:  state{Status: statusRemoved},
			want: []event{{Kind: "status", OldValue: ptr(statusActive), NewValue: ptr(statusRemoved)}},
		},
		{
			name:     "description edited",
			prev:     &base,
			prevDesc: ptr("один владелец"),
			cur:      with(func(s *state) { s.Description = ptr("один владелец, торг") }),
			want:     []event{{Kind: "description", OldValue: ptr("один владелец"), NewValue: ptr("один владелец, торг")}},
		},
		{
			name: "first card description is not an event",
			prev: &base,
			cur:  with(func(s *state) { s.Description = ptr("один владелец") }),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := diff(tt.prev, tt.prevDesc, tt.cur)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("diff = %s, want %s", fmtEvents(got), fmtEvents(tt.want))
			}
		})
	}
}

func fmtEvents(es []event) string {
	var b bytes.Buffer
	for _, e := range es {
		b.WriteString(e.Kind + ":" + deref(e.OldValue) + "→" + deref(e.NewValue) + " ")
	}
	return "[" + b.String() + "]"
}

func deref(s *string) string {
	if s == nil {
		return "nil"
	}
	return *s
}

func TestSearchObservationHash(t *testing.T) {
	item := drom.SearchItem{
		ID: 1, URL: "https://auto.drom.ru/kazan/lada/vesta/1.html", Title: "Лада Веста, 2019",
		PriceRub: 900000, MileageKm: ptr(80000), Attributes: []string{"1.6 л (106 л.с.)", "80 000 км"},
		Raw: []byte(`{"bullId":1,"images":{"total":5}}`),
	}
	base, err := searchObservation(item)
	if err != nil {
		t.Fatalf("searchObservation: %v", err)
	}
	// Хэш уже сохранённых снимков: при смене формата каждое объявление получит второй снимок.
	if got := hex.EncodeToString(base.hash); got != "c6018c80b8aaff04e33c56829feea0181b63c17164531597724790262144b9cc" {
		t.Errorf("hash of an unmarked item changed: %s", got)
	}

	for name, f := range map[string]func(*drom.SearchItem){
		"new":    func(i *drom.SearchItem) { i.New = true },
		"abroad": func(i *drom.SearchItem) { i.CountryID = ptr(31) },
	} {
		marked := item
		f(&marked)
		got, _ := searchObservation(marked)
		if bytes.Equal(got.hash, base.hash) {
			t.Errorf("%s: hash did not change with marks", name)
		}
		if got.attrs.New != marked.New || (got.attrs.CountryID == nil) != (marked.CountryID == nil) {
			t.Errorf("%s: attrs = %+v", name, *got.attrs)
		}
	}

	sameData := item
	sameData.Raw = []byte(`{"bullId":1,"images":{"total":7},"promotionStatus":3}`)
	if got, _ := searchObservation(sameData); !bytes.Equal(got.hash, base.hash) {
		t.Error("hash changed when only photos and promotion changed")
	}

	cheaper := item
	cheaper.PriceRub = 850000
	if got, _ := searchObservation(cheaper); bytes.Equal(got.hash, base.hash) {
		t.Error("hash did not change with price")
	}

	sold := item
	sold.Sold = true
	if got, _ := searchObservation(sold); got.state.Status != statusSold {
		t.Errorf("status = %s, want sold", got.state.Status)
	}
}

func TestSearchAttrs(t *testing.T) {
	item := drom.SearchItem{
		Attributes: []string{"1.6 л (106 л.с.)", "бензин", "механика", "передний", "80 000 км"},
		FrameType:  3, Dealer: true,
	}
	a := attrsOf(item)
	if deref(a.Transmission) != "manual" || deref(a.Fuel) != "petrol" || deref(a.Drive) != "fwd" ||
		deref(a.Body) != "wagon" || a.Seller != "dealer" ||
		a.EngineVolume == nil || *a.EngineVolume != 1.6 || a.PowerHP == nil || *a.PowerHP != 106 {
		t.Errorf("attrs = %+v", *a)
	}

	// незнакомый код кузова и пустые атрибуты дают NULL, продавец по умолчанию — частник
	a = attrsOf(drom.SearchItem{FrameType: 99})
	if a.Body != nil || a.Transmission != nil || a.EngineVolume != nil || a.Seller != "private" {
		t.Errorf("empty attrs = %+v", *a)
	}
}

func TestCardObservationIgnoresViews(t *testing.T) {
	card := drom.Card{ID: 1, PriceRub: 900000, Year: 2019, Views: ptr(10), Description: "торг"}
	a, err := cardObservation(card)
	if err != nil {
		t.Fatalf("cardObservation: %v", err)
	}
	card.Views = ptr(250)
	b, _ := cardObservation(card)
	if !bytes.Equal(a.hash, b.hash) {
		t.Error("views changed the hash")
	}
	card.Archived = true
	c, _ := cardObservation(card)
	if c.state.Status != statusArchived || bytes.Equal(a.hash, c.hash) {
		t.Errorf("archived card: status=%s, hash changed=%v", c.state.Status, !bytes.Equal(a.hash, c.hash))
	}
}
