-- Saved Explorer calculations: selection, excluded analogs, adjustments, result snapshot.

-- name: CreateCalculation :one
INSERT INTO calculation (name, query, brand_slug, model_slug)
VALUES (@name, @query, @brand_slug, @model_slug)
RETURNING id;

-- name: GetCalculation :one
SELECT id, name, query, created_at, updated_at FROM calculation WHERE id = @id;

-- name: ListCalculations :many
SELECT id, name, query, brand_slug, model_slug, created_at, updated_at, analogs, median_rub, estimate_rub
FROM calculation
ORDER BY updated_at DESC, id DESC
LIMIT 500;

-- name: DeleteCalculation :exec
DELETE FROM calculation WHERE id = @id;

-- name: SaveCalculationResult :exec
UPDATE calculation
SET analogs = @analogs, median_rub = @median_rub, estimate_rub = @estimate_rub, updated_at = now()
WHERE id = @id;

-- name: CalculationExclusions :many
SELECT row_key FROM calculation_exclusion WHERE calculation_id = @calculation_id ORDER BY row_key;

-- name: ExcludeAnalog :exec
INSERT INTO calculation_exclusion (calculation_id, row_key)
VALUES (@calculation_id, @row_key)
ON CONFLICT DO NOTHING;

-- name: IncludeAnalog :exec
DELETE FROM calculation_exclusion WHERE calculation_id = @calculation_id AND row_key = @row_key;

-- name: CalculationAdjustments :many
SELECT id, name, kind, value FROM calculation_adjustment WHERE calculation_id = @calculation_id ORDER BY id;

-- name: AddAdjustment :exec
INSERT INTO calculation_adjustment (calculation_id, name, kind, value)
VALUES (@calculation_id, @name, @kind, @value);

-- name: DeleteAdjustment :exec
DELETE FROM calculation_adjustment WHERE calculation_id = @calculation_id AND id = @id;
