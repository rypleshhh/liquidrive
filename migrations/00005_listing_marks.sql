-- +goose Up
-- Признаки из меток выдачи Drom. Заполняются по последнему наблюдению в выдаче;
-- для уже собранных объявлений — командой reprocess.
ALTER TABLE listing
    ADD COLUMN is_new              boolean NOT NULL DEFAULT false, -- новая машина у дилера
    ADD COLUMN location_country_id smallint;                       -- машина за границей: код страны Drom, 31 — Беларусь

-- +goose Down
ALTER TABLE listing
    DROP COLUMN is_new,
    DROP COLUMN location_country_id;
