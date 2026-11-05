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
		"toyota/camry@77,50,77",
	} {
		if _, err := ParseSegments(bad); err == nil {
			t.Errorf("ParseSegments(%q): want error", bad)
		}
	}
}

func TestAlertDue(t *testing.T) {
	t0 := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	vesta := []staleSegment{{path: "lada/vesta"}}
	both := []staleSegment{{path: "lada/vesta"}, {path: "toyota/camry"}}
	alerted := map[string]time.Time{}
	steps := []struct {
		at    time.Time
		stale []staleSegment
		want  bool
	}{
		{t0, vesta, true},                     // первая поломка
		{t0.Add(time.Hour), vesta, false},     // повтор раньше 6 часов
		{t0.Add(2 * time.Hour), both, true},   // сломался ещё сегмент — сообщаем сразу
		{t0.Add(3 * time.Hour), both, false},  // оба уже сообщены
		{t0.Add(4 * time.Hour), nil, false},   // всё восстановилось
		{t0.Add(5 * time.Hour), vesta, true},  // новая поломка не ждёт старого ограничения
		{t0.Add(11 * time.Hour), vesta, true}, // прошло 6 часов
	}
	for i, s := range steps {
		if got := alertDue(alerted, s.stale, s.at); got != s.want {
			t.Errorf("step %d: alertDue = %v, want %v", i, got, s.want)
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
