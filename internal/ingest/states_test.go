package ingest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/rypleshhh/liquidrive/internal/store"
)

func TestIntervals(t *testing.T) {
	t0 := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	obs := func(h int, kind, status string, price *int64, mileage *int32) store.ObservationStatesRow {
		return store.ObservationStatesRow{ObservedAt: at(h), Kind: kind, Status: status, PriceRub: price, MileageKm: mileage}
	}
	p := func(v int64) *int64 { return &v }
	m := func(v int32) *int32 { return &v }

	tests := []struct {
		name string
		rows []store.ObservationStatesRow
		want string
	}{
		{"no observations", nil, ""},
		{
			"checks without changes merge into one open interval",
			[]store.ObservationStatesRow{
				obs(0, "search", "active", p(900), m(50)),
				obs(6, "search", "active", p(900), m(50)),
				obs(12, "search", "active", p(900), m(50)),
			},
			"[0,) active 900 50",
		},
		{
			"price drop closes the interval",
			[]store.ObservationStatesRow{
				obs(0, "search", "active", p(900), m(50)),
				obs(6, "search", "active", p(850), m(50)),
			},
			"[0,6) active 900 50; [6,) active 850 50",
		},
		{
			"404 keeps the last known price and mileage",
			[]store.ObservationStatesRow{
				obs(0, "search", "active", p(900), m(50)),
				obs(7, "card", "removed", nil, nil),
			},
			"[0,7) active 900 50; [7,) removed 900 50",
		},
		{
			"missing mileage in search does not change the state",
			[]store.ObservationStatesRow{
				obs(0, "card", "active", p(900), m(0)),
				obs(6, "search", "active", p(900), nil),
			},
			"[0,) active 900 0",
		},
		{
			"sold and back to active",
			[]store.ObservationStatesRow{
				obs(0, "search", "active", p(900), m(50)),
				obs(6, "search", "sold", p(900), m(50)),
				obs(12, "search", "active", p(900), m(50)),
			},
			"[0,6) active 900 50; [6,12) sold 900 50; [12,) active 900 50",
		},
		{
			"same moment: the later kind wins, no empty interval",
			[]store.ObservationStatesRow{
				obs(0, "search", "active", p(900), m(50)),
				obs(6, "card", "sold", p(900), m(50)),
				obs(6, "search", "active", p(880), m(50)),
			},
			"[0,6) active 900 50; [6,) active 880 50",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatIntervals(intervals(tt.rows), t0); got != tt.want {
				t.Errorf("intervals\n got: %s\nwant: %s", got, tt.want)
			}
		})
	}
}

func formatIntervals(ivs []interval, t0 time.Time) string {
	hours := func(t time.Time) int { return int(t.Sub(t0).Hours()) }
	parts := make([]string, 0, len(ivs))
	for _, iv := range ivs {
		to := ""
		if !iv.open {
			to = fmt.Sprint(hours(iv.to))
		}
		parts = append(parts, fmt.Sprintf("[%d,%s) %s %s %s", hours(iv.from), to, iv.status,
			fmtPtr(iv.priceRub), fmtPtr(iv.mileageKm)))
	}
	return strings.Join(parts, "; ")
}

func fmtPtr[T any](v *T) string {
	if v == nil {
		return "nil"
	}
	return fmt.Sprint(*v)
}
