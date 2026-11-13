package explorer_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/rypleshhh/liquidrive/internal/explorer"
)

// Параметр выборки с именем параметра источника — ошибка до обращения к базе (db = nil).
func TestSourceArgsClash(t *testing.T) {
	src := explorer.LiveAsOf(time.Now())
	q := explorer.Query{Where: "l.year >= @src_at", OrderBy: "l.id", Args: map[string]any{"src_at": 2018}}
	if _, err := explorer.Summarize(context.Background(), nil, src, q); err == nil || !strings.Contains(err.Error(), "src_at") {
		t.Errorf("Summarize: err = %v, want clash on src_at", err)
	}
	if _, err := explorer.Listings(context.Background(), nil, src, q, 10); err == nil {
		t.Error("Listings: want clash error")
	}
}
