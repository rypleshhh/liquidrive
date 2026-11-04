-- +goose Up
-- Архив Drom 2007–2025 (Hugging Face, zavzyatiy/cars_from_drom.ru_archive_2007-2025).
-- Один снимок на объявление, истории цен нет. С живыми данными не смешивается.
CREATE SCHEMA archive;

CREATE TABLE archive.drom_listing (
    row_num             bigint PRIMARY KEY,  -- номер записи в CSV: external_id не уникален
    external_id         bigint NOT NULL,
    url                 text NOT NULL,
    city_slug           text NOT NULL,
    brand_slug          text NOT NULL,
    model_slug          text NOT NULL,
    name                text NOT NULL,
    year                smallint NOT NULL,
    published_on        date NOT NULL,
    price_rub           bigint NOT NULL,
    views               integer,
    hidden              boolean,             -- снято по сроку публикации
    engine_volume_l     numeric(3, 1),
    engine_type         text,
    power_hp            numeric(5, 1),       -- дробные значения — средние, подставленные авторами датасета
    transmission        text,
    drive               text,
    mileage_km          integer,
    steering            text,
    generation          smallint,
    restyling           smallint,
    color               text,
    configurations      text[],              -- все комплектации, подходящие под характеристики
    seller_type         text,
    seller_tenure       text,
    special_marks       text,
    body_types          text[],
    vin_mask            text,
    inspection          text,
    body_number_mask    text,
    city                text NOT NULL,
    region              text NOT NULL,
    macro_region        text NOT NULL,
    owners_count        smallint,            -- 4 означает «4 и более»
    imputed             text[],              -- колонки, заполненные авторами датасета
    corrected           text[],              -- колонки, исправленные авторами датасета
    corrected_from      jsonb,               -- колонка → исходное значение; NULL, если разбор неоднозначен
    no_reference_config boolean NOT NULL     -- модели нет в справочнике конфигураций датасета
);

-- +goose Down
DROP SCHEMA archive CASCADE;
