-- name: StartCrawlRun :one
INSERT INTO crawl_run (source_id, segment, region_code, year_from, year_to, started_at, status)
VALUES (@source_id, @segment, @region_code, @year_from, @year_to, @started_at, 'running')
RETURNING id;

-- name: FinishCrawlRun :exec
UPDATE crawl_run
SET finished_at = @finished_at, status = @status, pages = @pages, listings = @listings,
    total = @total, error = @error
WHERE id = @id;

-- Active listings of a region not seen since the run started: candidates for a card check.
-- Unsplit runs pass the full year range.
-- name: VanishedListings :many
SELECT external_id, url
FROM listing
WHERE source_id = @source_id AND brand_slug = @brand_slug AND model_slug = @model_slug
  AND region_code = @region_code AND status = 'active' AND last_seen_at < @before
  AND coalesce(year, 0) BETWEEN @year_from AND @year_to;

-- name: InsertParseFailure :exec
INSERT INTO parse_failure (url, fetched_at, error, page)
VALUES (@url, @fetched_at, @error, @page);

-- name: DeleteParseFailuresBefore :execrows
DELETE FROM parse_failure WHERE fetched_at < @before;

-- name: CreateObservationPartitions :exec
SELECT create_observation_partitions(@from_month::date, @months::integer);

-- name: QueueDepth :one
SELECT count(*) FROM river_job WHERE state IN ('available', 'retryable', 'scheduled');

-- name: LastSuccessfulCrawls :many
SELECT segment, max(finished_at)::timestamptz AS finished_at
FROM crawl_run
WHERE status = 'done'
GROUP BY segment;

-- Runs left 'running' by a stopped worker. Only one worker runs at a time,
-- so at startup no run can still be in progress.
-- name: FailInterruptedRuns :execrows
UPDATE crawl_run
SET status = 'failed', finished_at = @finished_at,
    error = 'interrupted: worker stopped before the run finished'
WHERE status = 'running';
