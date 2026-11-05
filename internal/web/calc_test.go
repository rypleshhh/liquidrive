package web

import (
	"testing"

	"github.com/rypleshhh/liquidrive/internal/store"
)

func TestEstimate(t *testing.T) {
	adj := []store.CalculationAdjustmentsRow{
		{Kind: "pct", Value: -10}, {Kind: "rub", Value: 50000}, {Kind: "pct", Value: 5}, {Kind: "rub", Value: -20000},
	}
	// проценты складываются и применяются к медиане, рубли — после: 1 000 000 × 0,95 + 30 000
	if got := estimate(1_000_000, adj); got != 980_000 {
		t.Errorf("estimate = %v, want 980000", got)
	}
	if got := estimate(1_000_000, nil); got != 1_000_000 {
		t.Errorf("estimate without adjustments = %v", got)
	}
}

func TestAdjustmentSums(t *testing.T) {
	adj := []store.CalculationAdjustmentsRow{
		{Kind: "pct", Value: -0.02}, {Kind: "pct", Value: -65.32}, {Kind: "pct", Value: -34.66},
		{Kind: "rub", Value: 0.1}, {Kind: "rub", Value: 0.2},
	}
	// в float64 это −99,99999999999999 и 0,30000000000000004
	if pct, rub := adjustmentSums(adj); pct != -100 || rub != 0.3 {
		t.Errorf("adjustmentSums = %v, %v; want -100, 0.3", pct, rub)
	}
}

func TestParseAdjustment(t *testing.T) {
	for _, tc := range []struct {
		kind, value string
		want        float64
	}{
		{"pct", "\u22125,5", -5.5}, {"pct", "-5", -5}, {"pct", "12.345", 12.35},
		{"rub", "50 000", 50000}, {"rub", "-150\u00a0000", -150000},
	} {
		p, err := parseAdjustment("покраска", tc.kind, tc.value)
		if err != nil || p.Value != tc.want || p.Kind != tc.kind || p.Name != "покраска" {
			t.Errorf("parseAdjustment(%s, %q) = %+v, %v; want %v", tc.kind, tc.value, p, err, tc.want)
		}
	}
	for _, bad := range [][3]string{
		{"", "pct", "5"}, {"  ", "pct", "5"}, {"x", "usd", "5"}, {"x", "pct", "пять"}, {"x", "pct", "0"},
		{"\xef\xee\xea", "pct", "5"}, {"x", "pct", "-100"}, {"x", "pct", "1001"},
		{"x", "pct", "-99,996"}, {"x", "pct", "0,001"}, {"x", "rub", "-0.004"}, {"x", "pct", "NaN"}, {"x", "rub", "Inf"}, {"x", "rub", "1e10"},
	} {
		if _, err := parseAdjustment(bad[0], bad[1], bad[2]); err == nil {
			t.Errorf("parseAdjustment(%q): want error", bad)
		} else if _, ok := err.(userError); !ok {
			t.Errorf("parseAdjustment(%q): %T, want userError", bad, err)
		}
	}
}

func TestTitleCase(t *testing.T) {
	for in, want := range map[string]string{"toyota": "Toyota", "land_rover": "Land Rover", "лада": "Лада", "": ""} {
		if got := titleCase(in); got != want {
			t.Errorf("titleCase(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRowKey(t *testing.T) {
	for _, tc := range []struct {
		src       Source
		key, want string
	}{
		{SourceArchive, "007", "7"},
		{SourceArchive, " 12 ", "12"},
		{SourceLive, "0193A5E1-7B3C-7DEF-8ABC-0123456789AB", "0193a5e1-7b3c-7def-8abc-0123456789ab"},
	} {
		if got, err := rowKey(tc.src, tc.key); err != nil || got != tc.want {
			t.Errorf("rowKey(%s, %q) = %q, %v; want %q", tc.src, tc.key, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		src Source
		key string
	}{
		{SourceArchive, "-1"}, {SourceArchive, "1; DROP TABLE calculation"}, {SourceArchive, ""},
		{SourceLive, "12"}, {SourceLive, "0193a5e1-7b3c-7def-8abc-0123456789ab' OR '1'='1"},
	} {
		if _, err := rowKey(tc.src, tc.key); err == nil {
			t.Errorf("rowKey(%s, %q): want error", tc.src, tc.key)
		}
	}
}
