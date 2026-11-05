package ingest

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rypleshhh/liquidrive/internal/store"
)

// ReprocessStats — итог пересборки.
type ReprocessStats struct {
	Listings     int
	Observations int
	Events       int
}

// Reprocess пересобирает состояние наблюдений и события из raw_snapshot. Нужен после
// исправления парсера или нормализации: сами снимки при этом не меняются.
// Каждое объявление пересобирается в своей транзакции, чтобы не держать блокировки на всю таблицу.
func Reprocess(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) (ReprocessStats, error) {
	ids, err := store.New(pool).ListingIDs(ctx)
	if err != nil {
		return ReprocessStats{}, fmt.Errorf("list listings: %w", err)
	}
	var stats ReprocessStats
	for i, id := range ids {
		var obs, events int
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var err error
			obs, events, err = reprocessListing(ctx, store.New(tx), id)
			return err
		})
		if err != nil {
			return stats, fmt.Errorf("reprocess listing %s: %w", id, err)
		}
		stats.Listings++
		stats.Observations += obs
		stats.Events += events
		if (i+1)%1000 == 0 {
			log.Info("reprocess progress", "listings", i+1, "of", len(ids))
		}
	}
	return stats, nil
}

func reprocessListing(ctx context.Context, q *store.Queries, id pgtype.UUID) (observations, events int, err error) {
	rows, err := q.ObservationsWithPayload(ctx, id)
	if err != nil {
		return 0, 0, fmt.Errorf("observations: %w", err)
	}
	if err := q.DeleteListingEvents(ctx, id); err != nil {
		return 0, 0, fmt.Errorf("delete events: %w", err)
	}
	var prev *state
	var prevDesc *string
	var lastAttrs *searchAttrs // признаки берутся из последнего наблюдения в выдаче, как при сборе
	for _, r := range rows {
		obs, err := observationFromSnapshot(r.Kind, r.Payload)
		if err != nil {
			return 0, 0, fmt.Errorf("observation at %s: %w", r.ObservedAt, err)
		}
		if obs.attrs != nil {
			lastAttrs = obs.attrs
		}
		cur := obs.state
		err = q.UpdateObservationState(ctx, store.UpdateObservationStateParams{
			ListingID: id, ObservedAt: r.ObservedAt, Kind: r.Kind,
			Status: cur.Status, PriceRub: cur.PriceRub, MileageKm: cur.MileageKm,
		})
		if err != nil {
			return 0, 0, fmt.Errorf("update observation: %w", err)
		}
		var descBefore *string
		if r.Kind == kindCard {
			descBefore = prevDesc
			prevDesc = cur.Description
		}
		for _, e := range diff(prev, descBefore, cur) {
			err := q.InsertEvent(ctx, store.InsertEventParams{
				ListingID: id, ObservedAt: r.ObservedAt, Kind: e.Kind, OldValue: e.OldValue, NewValue: e.NewValue,
			})
			if err != nil {
				return 0, 0, fmt.Errorf("insert event: %w", err)
			}
			events++
		}
		prev = &cur
		observations++
	}
	if a := lastAttrs; a != nil {
		err := q.SetListingSearchAttrs(ctx, store.SetListingSearchAttrsParams{
			ID: id, IsNew: a.New, LocationCountryID: a.CountryID,
			Transmission: a.Transmission, Fuel: a.Fuel, Drive: a.Drive, Body: a.Body,
			EngineVolumeL: a.EngineVolume, PowerHp: a.PowerHP, Seller: &a.Seller,
		})
		if err != nil {
			return 0, 0, fmt.Errorf("set search attributes: %w", err)
		}
	}
	if err := q.RefreshListingState(ctx, id); err != nil {
		return 0, 0, fmt.Errorf("refresh state: %w", err)
	}
	if err := rebuildStates(ctx, q, id); err != nil {
		return 0, 0, err
	}
	return observations, events, nil
}
