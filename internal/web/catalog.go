package web

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/rypleshhh/liquidrive/internal/explorer"
)

// loadModels — все «марка/модель» архива и живых данных для подсказки в поле модели.
//
// SELECT DISTINCT по 12 млн строк архива читал бы весь индекс. Рекурсивный запрос прыгает
// по индексу сегмента от модели к следующей (loose index scan): одно обращение к индексу
// на модель, около двух тысяч обращений вместо 12 млн строк.
func loadModels(ctx context.Context, db explorer.DB) ([]string, error) {
	rows, err := db.Query(ctx, `
		WITH RECURSIVE m AS (
		    (SELECT brand_slug, model_slug FROM archive.drom_listing ORDER BY brand_slug, model_slug LIMIT 1)
		    UNION ALL
		    SELECT n.brand_slug, n.model_slug
		    FROM m, LATERAL (
		        SELECT brand_slug, model_slug FROM archive.drom_listing
		        WHERE (brand_slug, model_slug) > (m.brand_slug, m.model_slug)
		        ORDER BY brand_slug, model_slug LIMIT 1
		    ) n
		)
		SELECT brand_slug || '/' || model_slug FROM m
		UNION
		SELECT DISTINCT brand_slug || '/' || model_slug FROM listing
		ORDER BY 1`)
	if err != nil {
		return nil, fmt.Errorf("models: %w", err)
	}
	models, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("models: %w", err)
	}
	return models, nil
}
