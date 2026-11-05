-- sqlc treats any at-sign word as a named parameter, including inside comments.

-- Identity, location and search attributes; the latest search observation wins.
-- Price, mileage and status come from RefreshListingState, so out-of-order
-- processing never moves the state backwards.
-- name: UpsertListing :one
INSERT INTO listing (source_id, external_id, url, brand_slug, model_slug, region_code, city, year,
                     is_new, location_country_id, transmission, fuel, drive, body, engine_volume_l,
                     power_hp, seller, status, first_seen_at, last_seen_at)
VALUES (@source_id, @external_id, @url, @brand_slug, @model_slug, @region_code, @city, @year,
        @is_new, @location_country_id, @transmission, @fuel, @drive, @body, @engine_volume_l,
        @power_hp, @seller, 'active', @seen_at, @seen_at)
ON CONFLICT (source_id, external_id) DO UPDATE SET
    url           = EXCLUDED.url,
    region_code   = CASE WHEN EXCLUDED.last_seen_at >= listing.last_seen_at THEN EXCLUDED.region_code ELSE listing.region_code END,
    city          = CASE WHEN EXCLUDED.last_seen_at >= listing.last_seen_at THEN EXCLUDED.city ELSE listing.city END,
    is_new        = CASE WHEN EXCLUDED.last_seen_at >= listing.last_seen_at THEN EXCLUDED.is_new ELSE listing.is_new END,
    location_country_id = CASE WHEN EXCLUDED.last_seen_at >= listing.last_seen_at
                               THEN EXCLUDED.location_country_id ELSE listing.location_country_id END,
    transmission = CASE WHEN EXCLUDED.last_seen_at >= listing.last_seen_at THEN EXCLUDED.transmission ELSE listing.transmission END,
    fuel = CASE WHEN EXCLUDED.last_seen_at >= listing.last_seen_at THEN EXCLUDED.fuel ELSE listing.fuel END,
    drive = CASE WHEN EXCLUDED.last_seen_at >= listing.last_seen_at THEN EXCLUDED.drive ELSE listing.drive END,
    body = CASE WHEN EXCLUDED.last_seen_at >= listing.last_seen_at THEN EXCLUDED.body ELSE listing.body END,
    engine_volume_l = CASE WHEN EXCLUDED.last_seen_at >= listing.last_seen_at THEN EXCLUDED.engine_volume_l ELSE listing.engine_volume_l END,
    power_hp = CASE WHEN EXCLUDED.last_seen_at >= listing.last_seen_at THEN EXCLUDED.power_hp ELSE listing.power_hp END,
    seller = CASE WHEN EXCLUDED.last_seen_at >= listing.last_seen_at THEN EXCLUDED.seller ELSE listing.seller END,
    year          = coalesce(EXCLUDED.year, listing.year),
    first_seen_at = least(listing.first_seen_at, EXCLUDED.first_seen_at),
    last_seen_at  = greatest(listing.last_seen_at, EXCLUDED.last_seen_at)
RETURNING id, (xmax = 0)::bool AS inserted;

-- name: ListingByExternalID :one
SELECT id, brand_slug, model_slug, year, city, mileage_km, card_fetched_at
FROM listing
WHERE source_id = @source_id AND external_id = @external_id;

-- DO UPDATE instead of DO NOTHING so RETURNING yields the id on retries too.
-- name: UpsertSnapshot :one
INSERT INTO raw_snapshot (listing_id, kind, content_hash, payload, first_seen_at)
VALUES (@listing_id, @kind, @content_hash, @payload, @seen_at)
ON CONFLICT (listing_id, kind, content_hash) DO UPDATE SET
    first_seen_at = least(raw_snapshot.first_seen_at, EXCLUDED.first_seen_at)
RETURNING id;

-- name: InsertObservation :execrows
INSERT INTO listing_observation (listing_id, observed_at, kind, snapshot_id, status, price_rub, mileage_km)
VALUES (@listing_id, @observed_at, @kind, @snapshot_id, @status, @price_rub, @mileage_km)
ON CONFLICT DO NOTHING;

-- Previous observation of any kind, so price/mileage/status events are not
-- duplicated between search and card observations.
-- name: PreviousObservation :one
SELECT o.observed_at, o.kind, o.status, o.price_rub, o.mileage_km
FROM listing_observation o
WHERE o.listing_id = @listing_id AND o.observed_at < @observed_at
ORDER BY o.observed_at DESC
LIMIT 1;

-- name: PreviousCardPayload :one
SELECT s.payload
FROM listing_observation o
JOIN raw_snapshot s ON s.id = o.snapshot_id
WHERE o.listing_id = @listing_id AND o.kind = 'card' AND o.observed_at < @observed_at
ORDER BY o.observed_at DESC
LIMIT 1;

-- name: InsertEvent :exec
INSERT INTO listing_event (listing_id, observed_at, kind, old_value, new_value)
VALUES (@listing_id, @observed_at, @kind, @old_value, @new_value)
ON CONFLICT DO NOTHING;

-- Status from the latest observation; price and mileage from the latest one that has them:
-- a 404 observation carries neither, and the last known price must survive removal.
-- name: RefreshListingState :exec
UPDATE listing l
SET status = (SELECT o.status FROM listing_observation o
              WHERE o.listing_id = @listing_id
              ORDER BY o.observed_at DESC, o.kind DESC LIMIT 1),
    price_rub = (SELECT o.price_rub FROM listing_observation o
                 WHERE o.listing_id = @listing_id AND o.price_rub IS NOT NULL
                 ORDER BY o.observed_at DESC, o.kind DESC LIMIT 1),
    mileage_km = (SELECT o.mileage_km FROM listing_observation o
                  WHERE o.listing_id = @listing_id AND o.mileage_km IS NOT NULL
                  ORDER BY o.observed_at DESC, o.kind DESC LIMIT 1)
WHERE l.id = @listing_id;

-- name: UpsertVehicleSpec :one
INSERT INTO vehicle_spec (source_id, brand_slug, model_slug, year, generation, complectation,
                          complectation_id, modification_id, fuel_code, engine_volume_l, power_hp,
                          transmission_code, drive_code, frame_type_code)
VALUES (@source_id, @brand_slug, @model_slug, @year, @generation, @complectation,
        @complectation_id, @modification_id, @fuel_code, @engine_volume_l, @power_hp,
        @transmission_code, @drive_code, @frame_type_code)
ON CONFLICT (source_id, brand_slug, model_slug, year, generation, complectation, complectation_id,
             modification_id, fuel_code, engine_volume_l, power_hp, transmission_code, drive_code,
             frame_type_code)
DO UPDATE SET brand_slug = EXCLUDED.brand_slug
RETURNING id;

-- name: SetListingCard :exec
UPDATE listing
SET vehicle_spec_id = coalesce(@vehicle_spec_id, vehicle_spec_id),
    published_on    = coalesce(@published_on, published_on),
    city            = coalesce(@city, city),
    card_fetched_at = greatest(card_fetched_at, @fetched_at::timestamptz)
WHERE id = @id;

-- Same car under a new id: same city, year and complectation, previous listing gone
-- recently (seen_after), mileage within [min_mileage, max_mileage].
-- name: FindRepostCandidate :one
SELECT l.id
FROM listing l
JOIN vehicle_spec s ON s.id = l.vehicle_spec_id
WHERE l.id <> @listing_id
  AND l.brand_slug = @brand_slug AND l.model_slug = @model_slug
  AND l.year = @year AND l.city = @city
  AND s.complectation_id IS NOT DISTINCT FROM @complectation_id
  AND l.mileage_km BETWEEN @min_mileage AND @max_mileage
  AND l.status <> 'active'
  AND l.last_seen_at > @seen_after
ORDER BY l.last_seen_at DESC
LIMIT 1;

-- name: SetRepostCandidate :exec
UPDATE listing SET repost_candidate_of = @candidate_id
WHERE id = @id AND repost_candidate_of IS NULL;

-- name: ListingIDs :many
SELECT id FROM listing ORDER BY id;

-- name: ObservationsWithPayload :many
SELECT o.observed_at, o.kind, s.payload
FROM listing_observation o
JOIN raw_snapshot s ON s.id = o.snapshot_id
WHERE o.listing_id = @listing_id
ORDER BY o.observed_at, o.kind;

-- name: SetListingSearchAttrs :exec
UPDATE listing
SET is_new = @is_new, location_country_id = @location_country_id,
    transmission = @transmission, fuel = @fuel, drive = @drive, body = @body,
    engine_volume_l = @engine_volume_l, power_hp = @power_hp, seller = @seller
WHERE id = @id;

-- name: UpdateObservationState :exec
UPDATE listing_observation
SET status = @status, price_rub = @price_rub, mileage_km = @mileage_km
WHERE listing_id = @listing_id AND observed_at = @observed_at AND kind = @kind;

-- name: DeleteListingEvents :exec
DELETE FROM listing_event WHERE listing_id = @listing_id;

-- All observations of a listing in time order. At equal observed_at the search
-- observation comes last, as in RefreshListingState.
-- name: ObservationStates :many
SELECT observed_at, kind, status, price_rub, mileage_km
FROM listing_observation
WHERE listing_id = @listing_id
ORDER BY observed_at, kind;

-- Is there an observation later than this one? The bound on observed_at lets the executor
-- skip earlier monthly partitions; max() would probe every one of them.
-- name: ObservedAfter :one
SELECT EXISTS (
    SELECT 1 FROM listing_observation WHERE listing_id = @listing_id AND observed_at > @observed_at
) AS later;

-- name: DeleteListingStates :exec
DELETE FROM listing_state WHERE listing_id = @listing_id;

-- A NULL upper bound leaves the interval open.
-- name: InsertListingState :exec
INSERT INTO listing_state (listing_id, valid_during, status, price_rub, mileage_km)
VALUES (@listing_id, tstzrange(@valid_from::timestamptz, sqlc.narg(valid_to)::timestamptz, '[)'),
        @status, @price_rub, @mileage_km);

-- name: OpenListingState :one
SELECT status, price_rub, mileage_km
FROM listing_state
WHERE listing_id = @listing_id AND upper_inf(valid_during);
