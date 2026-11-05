-- +goose Up
-- Признаки машины в общем словаре internal/vehicle: одинаковые значения в архиве и в живых данных,
-- по ним фильтрует Explorer.

-- Живые объявления: признаки из атрибутов последней выдачи, как метки.
ALTER TABLE listing
    ADD COLUMN transmission    text CHECK (transmission IN ('manual', 'automatic', 'cvt', 'robot', 'reducer')),
    ADD COLUMN fuel            text CHECK (fuel IN ('petrol', 'diesel', 'hybrid', 'electric', 'gas')),
    ADD COLUMN drive           text CHECK (drive IN ('fwd', 'rwd', 'awd')),
    ADD COLUMN body            text CHECK (body IN ('sedan', 'hatchback', 'liftback', 'wagon', 'suv', 'minivan',
                                                    'coupe', 'pickup', 'convertible', 'commercial')),
    ADD COLUMN engine_volume_l numeric(3, 1),
    ADD COLUMN power_hp        smallint,
    ADD COLUMN seller          text CHECK (seller IN ('private', 'dealer'));

-- Архив: импортёр пишет значения словаря вместо подписей Drom. Уже загруженные строки
-- миграция не переписывает, архив перезаливается: import-archive -truncate.
-- Ограничения NOT VALID: старые строки не проверяются, новые — проверяются.
ALTER TABLE archive.drom_listing RENAME COLUMN engine_type TO fuel;
ALTER TABLE archive.drom_listing RENAME COLUMN seller_type TO seller;
ALTER TABLE archive.drom_listing
    ADD COLUMN body        text,
    ADD COLUMN region_code smallint, -- код региона Drom; NULL — регион за пределами России
    ADD CONSTRAINT drom_listing_transmission_check
        CHECK (transmission IN ('manual', 'automatic', 'cvt', 'robot', 'reducer')) NOT VALID,
    ADD CONSTRAINT drom_listing_fuel_check
        CHECK (fuel IN ('petrol', 'diesel', 'hybrid', 'electric', 'gas')) NOT VALID,
    ADD CONSTRAINT drom_listing_drive_check CHECK (drive IN ('fwd', 'rwd', 'awd')) NOT VALID,
    ADD CONSTRAINT drom_listing_seller_check CHECK (seller IN ('private', 'dealer')) NOT VALID,
    ADD CONSTRAINT drom_listing_body_check
        CHECK (body IN ('sedan', 'hatchback', 'liftback', 'wagon', 'suv', 'minivan',
                        'coupe', 'pickup', 'convertible', 'commercial')) NOT VALID;

-- +goose Down
ALTER TABLE archive.drom_listing
    DROP CONSTRAINT drom_listing_transmission_check,
    DROP CONSTRAINT drom_listing_fuel_check,
    DROP CONSTRAINT drom_listing_drive_check,
    DROP CONSTRAINT drom_listing_seller_check,
    DROP CONSTRAINT drom_listing_body_check,
    DROP COLUMN body,
    DROP COLUMN region_code;
ALTER TABLE archive.drom_listing RENAME COLUMN seller TO seller_type;
ALTER TABLE archive.drom_listing RENAME COLUMN fuel TO engine_type;

ALTER TABLE listing
    DROP COLUMN transmission,
    DROP COLUMN fuel,
    DROP COLUMN drive,
    DROP COLUMN body,
    DROP COLUMN engine_volume_l,
    DROP COLUMN power_hp,
    DROP COLUMN seller;
