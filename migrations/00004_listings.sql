-- +goose Up
-- Живые данные площадок. Объявление и физический автомобиль — разные сущности,
-- сырые снимки не перезаписываются, всё производное пересобирается командой reprocess.

CREATE TABLE source (
    id   smallint PRIMARY KEY,
    code text NOT NULL UNIQUE
);
INSERT INTO source (id, code) VALUES (1, 'drom');

-- Спецификация из карточки. Коды справочников Drom хранятся как есть, без расшифровки.
CREATE TABLE vehicle_spec (
    id                uuid PRIMARY KEY DEFAULT uuidv7(),
    source_id         smallint NOT NULL REFERENCES source,
    brand_slug        text NOT NULL,
    model_slug        text NOT NULL,
    year              smallint NOT NULL,
    generation        text,
    complectation     text,
    complectation_id  bigint,
    modification_id   integer,
    fuel_code         smallint,
    engine_volume_l   numeric(3, 1),
    power_hp          smallint,
    transmission_code smallint,
    drive_code        smallint,
    frame_type_code   smallint,
    UNIQUE NULLS NOT DISTINCT (source_id, brand_slug, model_slug, year, generation, complectation,
        complectation_id, modification_id, fuel_code, engine_volume_l, power_hp,
        transmission_code, drive_code, frame_type_code)
);

CREATE TABLE listing (
    id                  uuid PRIMARY KEY DEFAULT uuidv7(),
    source_id           smallint NOT NULL REFERENCES source,
    external_id         bigint NOT NULL,
    url                 text NOT NULL,
    brand_slug          text NOT NULL,
    model_slug          text NOT NULL,
    region_code         smallint NOT NULL,   -- регион выдачи, в которой объявление видели последним
    city                text,
    year                smallint,
    vehicle_spec_id     uuid REFERENCES vehicle_spec,
    status              text NOT NULL CHECK (status IN ('active', 'sold', 'removed', 'archived')),
    price_rub           bigint,              -- по последнему наблюдению
    mileage_km          integer,
    first_seen_at       timestamptz NOT NULL,
    last_seen_at        timestamptz NOT NULL, -- последний раз в выдаче
    published_on        date,                 -- из карточки, календарная дата Drom
    card_fetched_at     timestamptz,
    repost_candidate_of uuid REFERENCES listing, -- похожее объявление, пропавшее незадолго до этого
    UNIQUE (source_id, external_id)
);

-- Последнее состояние активных объявлений сегмента и поиск пропавших после прохода по региону.
CREATE INDEX listing_active_idx ON listing (brand_slug, model_slug, region_code, last_seen_at)
    WHERE status = 'active';

-- Снимок пишется только при смене content_hash. Hash считается по нормализованным полям:
-- разметка и порядок фото меняются на каждый запрос, а снимок нужен только при смене данных.
CREATE TABLE raw_snapshot (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    listing_id    uuid NOT NULL REFERENCES listing,
    kind          text NOT NULL CHECK (kind IN ('search', 'card')),
    content_hash  bytea NOT NULL,
    payload       jsonb COMPRESSION lz4 NOT NULL,
    first_seen_at timestamptz NOT NULL,
    UNIQUE (listing_id, kind, content_hash)
);

-- Узкая строка на каждую проверку. Цена, пробег и статус выводятся из снимка и
-- пересчитываются reprocess. Партиции помесячные, их создаёт периодическая задача.
-- PK (listing_id, observed_at, ...) обслуживает историю одного объявления;
-- срез за период отсекает партиции по observed_at.
CREATE TABLE listing_observation (
    listing_id  uuid NOT NULL REFERENCES listing,
    observed_at timestamptz NOT NULL,
    kind        text NOT NULL CHECK (kind IN ('search', 'card')),
    snapshot_id uuid NOT NULL REFERENCES raw_snapshot,
    status      text NOT NULL,
    price_rub   bigint,
    mileage_km  integer,
    PRIMARY KEY (listing_id, observed_at, kind)
) PARTITION BY RANGE (observed_at);

-- +goose StatementBegin
CREATE FUNCTION create_observation_partitions(from_month date, months integer) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    m date;
BEGIN
    FOR i IN 0 .. months - 1 LOOP
        m := (date_trunc('month', from_month) + make_interval(months => i))::date;
        -- границы в UTC, чтобы не зависеть от TimeZone сессии
        EXECUTE format(
            'CREATE TABLE IF NOT EXISTS %I PARTITION OF listing_observation FOR VALUES FROM (%L) TO (%L)',
            'listing_observation_' || to_char(m, 'YYYY_MM'),
            m::timestamp AT TIME ZONE 'UTC',
            (m + interval '1 month')::timestamp AT TIME ZONE 'UTC');
    END LOOP;
END
$$;
-- +goose StatementEnd

SELECT create_observation_partitions(current_date, 3);

-- Производные изменения между соседними наблюдениями одного вида.
CREATE TABLE listing_event (
    listing_id  uuid NOT NULL REFERENCES listing,
    observed_at timestamptz NOT NULL,
    kind        text NOT NULL CHECK (kind IN ('appeared', 'price', 'mileage', 'status', 'description')),
    old_value   text,
    new_value   text,
    PRIMARY KEY (listing_id, observed_at, kind)
);

-- Проход по выдаче одного региона. Пропавшие объявления ищутся только после прохода
-- со статусом done: незавершённый проход не повод считать объявление снятым.
CREATE TABLE crawl_run (
    id          uuid PRIMARY KEY DEFAULT uuidv7(),
    source_id   smallint NOT NULL REFERENCES source,
    segment     text NOT NULL,       -- lada/vesta
    region_code smallint NOT NULL,
    year_from   smallint,
    year_to     smallint,
    started_at  timestamptz NOT NULL,
    finished_at timestamptz,
    status      text NOT NULL CHECK (status IN ('running', 'done', 'failed', 'blocked', 'split')),
    pages       integer NOT NULL DEFAULT 0,
    listings    integer NOT NULL DEFAULT 0,
    total       integer,             -- сколько объявлений заявил Drom
    error       text
);
CREATE INDEX crawl_run_finished_idx ON crawl_run (finished_at) WHERE status = 'done';

-- Страницы, которые не удалось разобрать. Хранятся 14 дней для отладки парсера.
CREATE TABLE parse_failure (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    url        text NOT NULL,
    fetched_at timestamptz NOT NULL,
    error      text NOT NULL,
    page       bytea COMPRESSION lz4 NOT NULL
);
CREATE INDEX parse_failure_fetched_idx ON parse_failure (fetched_at);

-- +goose Down
DROP TABLE parse_failure;
DROP TABLE crawl_run;
DROP TABLE listing_event;
DROP TABLE listing_observation;
DROP FUNCTION create_observation_partitions(date, integer);
DROP TABLE raw_snapshot;
DROP TABLE listing;
DROP TABLE vehicle_spec;
DROP TABLE source;
