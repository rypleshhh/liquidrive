-- +goose Up
-- Отдельной миграцией: индексы строятся после загрузки, COPY в голую таблицу быстрее.

-- Срезы сегмента: модель → годы. INCLUDE даёт index-only scan для квантилей цены.
CREATE INDEX drom_listing_segment_idx
    ON archive.drom_listing (brand_slug, model_slug, year)
    INCLUDE (price_rub, mileage_km, region, published_on);

CREATE INDEX drom_listing_external_id_idx ON archive.drom_listing (external_id);

-- +goose Down
DROP INDEX archive.drom_listing_external_id_idx;
DROP INDEX archive.drom_listing_segment_idx;
