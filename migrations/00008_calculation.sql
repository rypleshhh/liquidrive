-- +goose Up
-- Сохранённый расчёт Explorer (этап 2, Р8): выборка, исключённые аналоги, поправки и снимок
-- результата. Выборка хранится каноническим адресом (web.Request.Encode) — тем же форматом,
-- что ссылка Explorer, и разбирается тем же кодом. У живых данных в адресе всегда есть момент
-- (at): расчёт считается на него и не меняется вместе с рынком.
CREATE TABLE calculation (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name         text NOT NULL CHECK (name <> ''),
    query        text NOT NULL,
    brand_slug   text NOT NULL,
    model_slug   text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    -- результат после последнего изменения: список расчётов показывается без пересчёта
    analogs      bigint NOT NULL DEFAULT 0,
    median_rub   bigint,
    estimate_rub bigint
);

-- Объявления, исключённые из аналогов. Ключ — Columns.ID источника текстом: row_num архива
-- или uuid живого объявления.
CREATE TABLE calculation_exclusion (
    calculation_id bigint NOT NULL REFERENCES calculation ON DELETE CASCADE,
    row_key        text   NOT NULL,
    PRIMARY KEY (calculation_id, row_key)
);

-- Поправки к оценке: оценка = медиана аналогов × (1 + Σ процентов / 100) + Σ рублей.
CREATE TABLE calculation_adjustment (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    calculation_id bigint         NOT NULL REFERENCES calculation ON DELETE CASCADE,
    name           text           NOT NULL CHECK (name <> ''),
    kind           text           NOT NULL CHECK (kind IN ('rub', 'pct')),
    value          numeric(14, 2) NOT NULL CHECK (kind = 'rub' OR value > -100)
);
CREATE INDEX calculation_adjustment_calc_idx ON calculation_adjustment (calculation_id);

-- +goose Down
DROP TABLE calculation_adjustment, calculation_exclusion, calculation;
