//go:build integration

package crawler

import (
	"context"
	"testing"
	"time"

	"github.com/rypleshhh/liquidrive/internal/store"
	"github.com/rypleshhh/liquidrive/internal/testdb"
)

func TestFailInterruptedRuns(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	q := store.New(pool)
	start := func(region int16) {
		t.Helper()
		if _, err := q.StartCrawlRun(ctx, store.StartCrawlRunParams{
			SourceID: sourceDrom, Segment: "lada/vesta", RegionCode: region, StartedAt: time.Now(),
		}); err != nil {
			t.Fatalf("start run: %v", err)
		}
	}
	start(2)
	start(16)
	if _, err := pool.Exec(ctx, "UPDATE crawl_run SET status = 'done', finished_at = now() WHERE region_code = 16"); err != nil {
		t.Fatalf("finish run: %v", err)
	}

	n, err := FailInterruptedRuns(ctx, pool)
	if err != nil {
		t.Fatalf("FailInterruptedRuns: %v", err)
	}
	if n != 1 {
		t.Errorf("marked %d runs, want 1", n)
	}
	var status string
	var finished bool
	err = pool.QueryRow(ctx, "SELECT status, finished_at IS NOT NULL FROM crawl_run WHERE region_code = 2").Scan(&status, &finished)
	if err != nil || status != "failed" || !finished {
		t.Errorf("interrupted run: status=%q finished=%v err=%v", status, finished, err)
	}
	if again, _ := FailInterruptedRuns(ctx, pool); again != 0 {
		t.Errorf("second call marked %d runs, want 0", again)
	}
}

func TestLastSuccessfulCrawls(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	for _, r := range []struct {
		segment string
		status  string
		at      time.Time
	}{
		{"lada/vesta", "done", t0},
		{"lada/vesta", "done", t0.Add(time.Hour)},
		{"lada/vesta", "failed", t0.Add(2 * time.Hour)},
		{"toyota/camry", "failed", t0.Add(time.Hour)},
	} {
		_, err := pool.Exec(ctx, `INSERT INTO crawl_run (source_id, segment, region_code, status, started_at, finished_at)
			VALUES (1, $1, 77, $2, $3, $3)`, r.segment, r.status, r.at)
		if err != nil {
			t.Fatalf("insert run: %v", err)
		}
	}

	rows, err := store.New(pool).LastSuccessfulCrawls(ctx)
	if err != nil {
		t.Fatalf("LastSuccessfulCrawls: %v", err)
	}
	if len(rows) != 1 || rows[0].Segment != "lada/vesta" || !rows[0].FinishedAt.Equal(t0.Add(time.Hour)) {
		t.Errorf("rows = %+v, want only lada/vesta at %s", rows, t0.Add(time.Hour))
	}
}
