-- Listing page of the Explorer: one listing with its specification and repost candidate.
-- name: ListingPage :one
SELECT l.id, l.external_id, l.url, l.brand_slug, l.model_slug, l.year, l.region_code, l.city, l.status,
       l.price_rub, l.mileage_km, l.first_seen_at, l.last_seen_at, l.published_on, l.card_fetched_at,
       l.is_new, l.location_country_id, l.transmission, l.fuel, l.drive, l.body, l.engine_volume_l,
       l.power_hp, l.seller, s.generation, s.complectation, c.external_id AS repost_of
FROM listing l
LEFT JOIN vehicle_spec s ON s.id = l.vehicle_spec_id
LEFT JOIN listing c ON c.id = l.repost_candidate_of
WHERE l.source_id = @source_id AND l.external_id = @external_id;

-- Listings that point to this one as their probable earlier publication.
-- name: RepostsOf :many
SELECT external_id FROM listing WHERE repost_candidate_of = @listing_id ORDER BY first_seen_at;

-- name: ListingStates :many
SELECT lower(valid_during)::timestamptz AS valid_from,
       coalesce(upper(valid_during), lower(valid_during))::timestamptz AS valid_to,
       upper_inf(valid_during)::bool AS open, status, price_rub, mileage_km
FROM listing_state
WHERE listing_id = @listing_id
ORDER BY lower(valid_during);

-- name: ListingEvents :many
SELECT observed_at, kind, old_value, new_value
FROM listing_event
WHERE listing_id = @listing_id
ORDER BY observed_at, kind;

-- name: LatestCardPayload :one
SELECT s.payload
FROM listing_observation o
JOIN raw_snapshot s ON s.id = o.snapshot_id
WHERE o.listing_id = @listing_id AND o.kind = 'card' AND NOT (s.payload ? 'notFound')
ORDER BY o.observed_at DESC
LIMIT 1;

-- name: ListingObservationCount :one
SELECT count(*) FROM listing_observation WHERE listing_id = @listing_id;
