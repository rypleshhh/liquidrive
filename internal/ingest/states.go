package ingest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/rypleshhh/liquidrive/internal/store"
)

// interval — состояние объявления в [from, to); open — интервал открыт справа, to не задан.
type interval struct {
	from, to  time.Time
	open      bool
	status    string
	priceRub  *int64
	mileageKm *int32
}

// intervals сворачивает наблюдения (по времени; при равном времени последним идёт то,
// что считается более поздним) в интервалы состояния. Цена и пробег переносятся
// с последнего наблюдения, где они были: у 404 их нет, а объявление стоило столько же.
// Наблюдения с одинаковым временем дают одно состояние — последнее из них.
func intervals(rows []store.ObservationStatesRow) []interval {
	var out []interval
	var price *int64
	var mileage *int32
	for i, r := range rows {
		if r.PriceRub != nil {
			price = r.PriceRub
		}
		if r.MileageKm != nil {
			mileage = r.MileageKm
		}
		if i+1 < len(rows) && rows[i+1].ObservedAt.Equal(r.ObservedAt) {
			continue // следующее наблюдение в тот же момент перекрывает это
		}
		if n := len(out); n > 0 && sameState(out[n-1], r.Status, price, mileage) {
			continue
		}
		if n := len(out); n > 0 {
			out[n-1].to, out[n-1].open = r.ObservedAt, false
		}
		out = append(out, interval{from: r.ObservedAt, open: true, status: r.Status, priceRub: price, mileageKm: mileage})
	}
	return out
}

func sameState(iv interval, status string, price *int64, mileage *int32) bool {
	return iv.status == status && equalPtr(iv.priceRub, price) && equalPtr(iv.mileageKm, mileage)
}

func equalPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// rebuildStates пересчитывает интервалы объявления из всех его наблюдений.
func rebuildStates(ctx context.Context, q *store.Queries, listingID pgtype.UUID) error {
	rows, err := q.ObservationStates(ctx, listingID)
	if err != nil {
		return fmt.Errorf("observation states: %w", err)
	}
	if err := q.DeleteListingStates(ctx, listingID); err != nil {
		return fmt.Errorf("delete states: %w", err)
	}
	for _, iv := range intervals(rows) {
		var to *time.Time
		if !iv.open {
			to = &iv.to
		}
		err := q.InsertListingState(ctx, store.InsertListingStateParams{
			ListingID: listingID, ValidFrom: iv.from, ValidTo: to,
			Status: iv.status, PriceRub: iv.priceRub, MileageKm: iv.mileageKm,
		})
		if err != nil {
			return fmt.Errorf("insert state: %w", err)
		}
	}
	return nil
}

// updateStates поддерживает интервалы после записи наблюдения at. Пересчёт нужен, только если
// состояние изменилось или наблюдение пришло не по порядку: обычная проверка без изменений
// ничего не пишет, текущий интервал и так открыт.
func updateStates(ctx context.Context, q *store.Queries, listingID pgtype.UUID, at time.Time, cur state) error {
	later, err := q.ObservedAfter(ctx, store.ObservedAfterParams{ListingID: listingID, ObservedAt: at})
	if err != nil {
		return fmt.Errorf("later observation: %w", err)
	}
	if !later {
		open, err := q.OpenListingState(ctx, listingID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return fmt.Errorf("open state: %w", err)
		default:
			price, mileage := cur.PriceRub, cur.MileageKm
			if price == nil {
				price = open.PriceRub
			}
			if mileage == nil {
				mileage = open.MileageKm
			}
			if open.Status == cur.Status && equalPtr(open.PriceRub, price) && equalPtr(open.MileageKm, mileage) {
				return nil
			}
		}
	}
	return rebuildStates(ctx, q, listingID)
}
