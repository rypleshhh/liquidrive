package crawler

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseSegments(t *testing.T) {
	got, err := ParseSegments(" lada/vesta@31, 02 ; toyota/camry@77,50; ")
	if err != nil {
		t.Fatalf("ParseSegments: %v", err)
	}
	want := []Segment{
		{Path: "lada/vesta", Regions: []int16{31, 2}},
		{Path: "toyota/camry", Regions: []int16{77, 50}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}

	for _, bad := range []string{
		"",
		";",
		"lada/vesta",
		"lada@31",
		"lada/vesta/sw@31",
		"lada/vesta@",
		"lada/vesta@31,x",
		"lada/vesta@0",
		"lada/vesta@40000",
		"lada/vesta@31;lada/vesta@77",
	} {
		if _, err := ParseSegments(bad); err == nil {
			t.Errorf("ParseSegments(%q): want error", bad)
		}
	}
}

func TestStaleSegments(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	segments := []Segment{{Path: "lada/vesta"}, {Path: "toyota/camry"}, {Path: "kia/rio"}}
	last := map[string]time.Time{
		"lada/vesta":   now.Add(-13 * time.Hour), // давно
		"toyota/camry": now.Add(-time.Hour),      // недавно
	}

	// worker работает сутки: kia/rio ни разу не прошёл
	got := staleSegments(segments, last, now.Add(-24*time.Hour), now, 12*time.Hour)
	var paths []string
	for _, s := range got {
		paths = append(paths, s.path)
	}
	if strings.Join(paths, ",") != "lada/vesta,kia/rio" {
		t.Errorf("stale = %v, want lada/vesta,kia/rio", paths)
	}
	if !got[1].last.IsZero() {
		t.Errorf("kia/rio last = %v, want zero", got[1].last)
	}

	// worker запущен час назад: даём время на первый проход
	if got := staleSegments(segments, last, now.Add(-time.Hour), now, 12*time.Hour); len(got) != 0 {
		t.Errorf("stale right after start = %+v, want none", got)
	}
}
