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
