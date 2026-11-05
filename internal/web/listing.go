package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/rypleshhh/liquidrive/internal/source/drom"
	"github.com/rypleshhh/liquidrive/internal/store"
)

const sourceDrom int16 = 1

// listingData — всё, что показывает страница объявления.
type listingData struct {
	assets       assets
	l            store.ListingPageRow
	states       []store.ListingStatesRow
	events       []store.ListingEventsRow
	card         *drom.Card // последняя карточка; nil — карточку не скачивали или она 404
	reposts      []int64
	observations int64
	priceChart   string
}

// listing — история одного живого объявления по id Drom.
func (s *server) listing(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	q := store.New(s.db)
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	d := listingData{assets: s.assets}
	d.l, err = q.ListingPage(ctx, store.ListingPageParams{SourceID: sourceDrom, ExternalID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.log.Error("listing page", "id", id, "err", err)
		http.Error(w, "Не удалось загрузить объявление", http.StatusInternalServerError)
		return
	}
	if err := s.loadListingHistory(ctx, q, &d); err != nil {
		s.log.Error("listing history", "id", id, "err", err)
		http.Error(w, "Не удалось загрузить историю объявления", http.StatusInternalServerError)
		return
	}
	d.priceChart = priceHistoryChart(d.states, time.Now())
	s.render(w, r, listingPage(d))
}

func (s *server) loadListingHistory(ctx context.Context, q *store.Queries, d *listingData) error {
	var err error
	if d.states, err = q.ListingStates(ctx, d.l.ID); err != nil {
		return err
	}
	if d.events, err = q.ListingEvents(ctx, d.l.ID); err != nil {
		return err
	}
	if d.reposts, err = q.RepostsOf(ctx, d.l.ID); err != nil {
		return err
	}
	if d.observations, err = q.ListingObservationCount(ctx, d.l.ID); err != nil {
		return err
	}
	payload, err := q.LatestCardPayload(ctx, d.l.ID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	card, err := drom.ParseCardSnapshot(payload)
	if err != nil {
		return err
	}
	d.card = &card
	return nil
}

// priceHistoryChart — цена ступеньками по интервалам состояния, до текущего момента.
func priceHistoryChart(states []store.ListingStatesRow, now time.Time) string {
	var data [][2]any
	for _, st := range states {
		if st.PriceRub == nil {
			continue
		}
		data = append(data, [2]any{st.ValidFrom.UnixMilli(), thousands(float64(*st.PriceRub))})
	}
	if n := len(states); n > 0 && states[n-1].PriceRub != nil {
		end := now
		if !states[n-1].Open {
			end = states[n-1].ValidTo
		}
		data = append(data, [2]any{end.UnixMilli(), thousands(float64(*states[n-1].PriceRub))})
	}
	o := base("", "Цена, тыс. ₽")
	o["legend"] = map[string]any{"show": false}
	o["xAxis"].(map[string]any)["type"] = "time"
	o["yAxis"].(map[string]any)["type"] = "value"
	o["series"] = []map[string]any{{"name": "цена", "type": "line", "step": "end", "showSymbol": true, "data": data}}
	return chartJSON(o)
}
