-- +goose Up
-- btree_gist нужен для EXCLUDE по паре «uuid = и диапазон &&». Расширение доверенное,
-- владелец базы ставит его без суперпользователя.
CREATE EXTENSION IF NOT EXISTS btree_gist;

-- Состояние объявления интервалами: статус, цена и пробег, действовавшие в [начало, конец).
-- Границы — моменты наших наблюдений, поэтому состояние на момент T — ровно то, что было
-- известно на T. Строка на каждое изменение; последний интервал открыт справа.
-- Производная от listing_observation, пересобирается reprocess.
-- Цена и пробег переносятся с последнего наблюдения, где они были: у 404 их нет.
CREATE TABLE listing_state (
    listing_id   uuid      NOT NULL REFERENCES listing,
    valid_during tstzrange NOT NULL CHECK (NOT isempty(valid_during)),
    status       text      NOT NULL,
    price_rub    bigint,
    mileage_km   integer,
    -- у одного объявления интервалы не пересекаются; индекс ограничения обслуживает
    -- историю одного объявления
    CONSTRAINT listing_state_no_overlap EXCLUDE USING gist (listing_id WITH =, valid_during WITH &&)
);

-- «Рынок на дату»: все интервалы, содержащие момент T (valid_during @> T).
CREATE INDEX listing_state_valid_idx ON listing_state USING gist (valid_during);

-- +goose Down
DROP TABLE listing_state;
