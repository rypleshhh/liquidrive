package ingest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/rypleshhh/liquidrive/internal/source/drom"
	"github.com/rypleshhh/liquidrive/internal/store"
)

// Окно поиска перепубликаций: прежнее объявление пропало не раньше, чем за столько дней,
// а пробег за время между публикациями вырос не больше чем на repostMileageGrowth.
const (
	repostWindow        = 60 * 24 * time.Hour
	repostMileageGrowth = 5000
)

// Outcome — что произошло с объявлением после записи наблюдения.
type Outcome struct {
	ListingID pgtype.UUID
	New       bool // объявление встретилось впервые
	Recorded  bool // наблюдение записано; false при повторной обработке той же проверки
	Changed   bool // новое объявление или изменились статус, цена, пробег
}

// RecordSearchItem записывает объявление из выдачи региона. Транзакцией управляет
// вызывающий: задача River ставит следующие задачи в той же транзакции.
func RecordSearchItem(ctx context.Context, tx pgx.Tx, region int16, item drom.SearchItem, at time.Time) (Outcome, error) {
	u, err := drom.ParseListingURL(item.URL)
	if err != nil {
		return Outcome{}, err
	}
	q := store.New(tx)
	var year *int16
	if item.Year > 0 {
		y := int16(item.Year)
		year = &y
	}
	var city *string
	if item.Location != "" {
		city = &item.Location
	}
	obs, err := searchObservation(item)
	if err != nil {
		return Outcome{}, err
	}
	row, err := q.UpsertListing(ctx, store.UpsertListingParams{
		SourceID: sourceDrom, ExternalID: item.ID, Url: item.URL, BrandSlug: u.Brand, ModelSlug: u.Model,
		RegionCode: region, City: city, Year: year, SeenAt: at,
		IsNew: obs.attrs.New, LocationCountryID: obs.attrs.CountryID,
		Transmission: obs.attrs.Transmission, Fuel: obs.attrs.Fuel, Drive: obs.attrs.Drive, Body: obs.attrs.Body,
		EngineVolumeL: obs.attrs.EngineVolume, PowerHp: obs.attrs.PowerHP, Seller: &obs.attrs.Seller,
	})
	if err != nil {
		return Outcome{}, fmt.Errorf("upsert listing %d: %w", item.ID, err)
	}
	out := Outcome{ListingID: row.ID, New: row.Inserted}
	out.Recorded, out.Changed, err = record(ctx, q, row.ID, obs, at)
	if err != nil {
		return Outcome{}, fmt.Errorf("listing %d: %w", item.ID, err)
	}
	return out, nil
}

// RecordCard записывает карточку уже известного объявления.
func RecordCard(ctx context.Context, tx pgx.Tx, card drom.Card, at time.Time) (Outcome, error) {
	q := store.New(tx)
	l, err := q.ListingByExternalID(ctx, store.ListingByExternalIDParams{SourceID: sourceDrom, ExternalID: card.ID})
	if err != nil {
		return Outcome{}, fmt.Errorf("listing %d: %w", card.ID, err)
	}
	obs, err := cardObservation(card)
	if err != nil {
		return Outcome{}, err
	}
	out := Outcome{ListingID: l.ID}
	if out.Recorded, out.Changed, err = record(ctx, q, l.ID, obs, at); err != nil {
		return Outcome{}, fmt.Errorf("listing %d: %w", card.ID, err)
	}

	var specID pgtype.UUID
	if card.Year > 0 {
		if specID, err = q.UpsertVehicleSpec(ctx, specParams(l.BrandSlug, l.ModelSlug, card)); err != nil {
			return Outcome{}, fmt.Errorf("vehicle spec %d: %w", card.ID, err)
		}
	}
	err = q.SetListingCard(ctx, store.SetListingCardParams{
		ID: l.ID, VehicleSpecID: specID, PublishedOn: card.PublishedOn, City: nonEmpty(card.City), FetchedAt: at,
	})
	if err != nil {
		return Outcome{}, fmt.Errorf("set card %d: %w", card.ID, err)
	}
	if l.CardFetchedAt == nil {
		if err := markRepostCandidate(ctx, q, l, card, at); err != nil {
			return Outcome{}, err
		}
	}
	return out, nil
}

// RecordNotFound отмечает, что карточка объявления отдаёт 404.
func RecordNotFound(ctx context.Context, tx pgx.Tx, externalID int64, at time.Time) (Outcome, error) {
	q := store.New(tx)
	l, err := q.ListingByExternalID(ctx, store.ListingByExternalIDParams{SourceID: sourceDrom, ExternalID: externalID})
	if err != nil {
		return Outcome{}, fmt.Errorf("listing %d: %w", externalID, err)
	}
	out := Outcome{ListingID: l.ID}
	if out.Recorded, out.Changed, err = record(ctx, q, l.ID, notFoundObservation(), at); err != nil {
		return Outcome{}, fmt.Errorf("listing %d: %w", externalID, err)
	}
	return out, nil
}

// record пишет снимок (если содержимое новое), наблюдение и события, затем обновляет
// текущее состояние объявления. Повтор той же проверки ничего не добавляет.
func record(ctx context.Context, q *store.Queries, listingID pgtype.UUID, obs observation, at time.Time) (recorded, isChanged bool, err error) {
	snapID, err := q.UpsertSnapshot(ctx, store.UpsertSnapshotParams{
		ListingID: listingID, Kind: obs.kind, ContentHash: obs.hash, Payload: obs.payload, SeenAt: at,
	})
	if err != nil {
		return false, false, fmt.Errorf("snapshot: %w", err)
	}
	n, err := q.InsertObservation(ctx, store.InsertObservationParams{
		ListingID: listingID, ObservedAt: at, Kind: obs.kind, SnapshotID: snapID,
		Status: obs.state.Status, PriceRub: obs.state.PriceRub, MileageKm: obs.state.MileageKm,
	})
	if err != nil {
		return false, false, fmt.Errorf("observation: %w", err)
	}
	if n == 0 {
		return false, false, nil
	}

	prev, err := previousState(ctx, q, listingID, at)
	if err != nil {
		return false, false, err
	}
	var prevDesc *string
	if obs.kind == kindCard {
		if prevDesc, err = previousDescription(ctx, q, listingID, at); err != nil {
			return false, false, err
		}
	}
	events := diff(prev, prevDesc, obs.state)
	for _, e := range events {
		err := q.InsertEvent(ctx, store.InsertEventParams{
			ListingID: listingID, ObservedAt: at, Kind: e.Kind, OldValue: e.OldValue, NewValue: e.NewValue,
		})
		if err != nil {
			return false, false, fmt.Errorf("event %s: %w", e.Kind, err)
		}
	}
	if err := q.RefreshListingState(ctx, listingID); err != nil {
		return false, false, fmt.Errorf("refresh state: %w", err)
	}
	if err := updateStates(ctx, q, listingID, at, obs.state); err != nil {
		return false, false, err
	}
	return true, changed(events), nil
}

func previousState(ctx context.Context, q *store.Queries, listingID pgtype.UUID, at time.Time) (*state, error) {
	p, err := q.PreviousObservation(ctx, store.PreviousObservationParams{ListingID: listingID, ObservedAt: at})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("previous observation: %w", err)
	}
	return &state{Status: p.Status, PriceRub: p.PriceRub, MileageKm: p.MileageKm}, nil
}

func previousDescription(ctx context.Context, q *store.Queries, listingID pgtype.UUID, at time.Time) (*string, error) {
	payload, err := q.PreviousCardPayload(ctx, store.PreviousCardPayloadParams{ListingID: listingID, ObservedAt: at})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("previous card: %w", err)
	}
	obs, err := observationFromSnapshot(kindCard, payload)
	if err != nil {
		return nil, err
	}
	return obs.state.Description, nil
}

func markRepostCandidate(ctx context.Context, q *store.Queries, l store.ListingByExternalIDRow, card drom.Card, at time.Time) error {
	if card.MileageKm == nil || l.Year == nil || card.City == "" {
		return nil
	}
	maxMileage := int32(*card.MileageKm)
	minMileage := maxMileage - repostMileageGrowth
	candidate, err := q.FindRepostCandidate(ctx, store.FindRepostCandidateParams{
		ListingID: l.ID, BrandSlug: l.BrandSlug, ModelSlug: l.ModelSlug, Year: l.Year, City: &card.City,
		ComplectationID: card.ComplectationID, MinMileage: &minMileage, MaxMileage: &maxMileage,
		SeenAfter: at.Add(-repostWindow),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find repost candidate: %w", err)
	}
	if err := q.SetRepostCandidate(ctx, store.SetRepostCandidateParams{ID: l.ID, CandidateID: candidate}); err != nil {
		return fmt.Errorf("set repost candidate: %w", err)
	}
	return nil
}

func specParams(brand, model string, c drom.Card) store.UpsertVehicleSpecParams {
	return store.UpsertVehicleSpecParams{
		SourceID: sourceDrom, BrandSlug: brand, ModelSlug: model, Year: int16(c.Year),
		Generation: nonEmpty(c.Generation), Complectation: nonEmpty(c.Complectation),
		ComplectationID: c.ComplectationID, ModificationID: toInt32(c.ModificationID),
		FuelCode: toInt16(c.FuelCode), EngineVolumeL: c.EngineVolumeL, PowerHp: toInt16(c.PowerHP),
		TransmissionCode: toInt16(c.TransmissionCode), DriveCode: toInt16(c.DriveCode),
		FrameTypeCode: toInt16(c.FrameTypeCode),
	}
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func toInt16(v *int) *int16 {
	if v == nil {
		return nil
	}
	n := int16(*v)
	return &n
}
