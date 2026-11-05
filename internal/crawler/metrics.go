package crawler

import (
	"context"
	"math"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rypleshhh/liquidrive/internal/source/drom"
	"github.com/rypleshhh/liquidrive/internal/store"
)

// Metrics — метрики сборщика. Регистрируются в переданном реестре, глобальный не используется.
type Metrics struct {
	Client          drom.ClientMetrics
	ListingsNew     *prometheus.CounterVec // по сегменту
	ListingsChanged *prometheus.CounterVec // по сегменту
	ParseErrors     prometheus.Counter
	Blocked         prometheus.Counter
	CrawlRuns       *prometheus.CounterVec // по сегменту и итогу
}

// NewMetrics создаёт метрики и регистрирует их, включая длину очереди River.
func NewMetrics(reg prometheus.Registerer, pool *pgxpool.Pool) *Metrics {
	m := &Metrics{
		Client: drom.ClientMetrics{
			Requests: prometheus.NewCounterVec(prometheus.CounterOpts{
				Name: "drom_requests_total", Help: "Requests to Drom by response code.",
			}, []string{"code"}),
			Duration: prometheus.NewHistogram(prometheus.HistogramOpts{
				Name: "drom_request_duration_seconds", Help: "Drom response time.",
				Buckets: []float64{0.1, 0.25, 0.5, 1, 2, 5, 10, 30},
			}),
		},
		ListingsNew: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "listings_new_total", Help: "Listings seen for the first time.",
		}, []string{"segment"}),
		ListingsChanged: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "listings_changed_total", Help: "Listings with changed price, mileage or status.",
		}, []string{"segment"}),
		ParseErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "drom_parse_errors_total", Help: "Pages that could not be parsed.",
		}),
		Blocked: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "drom_blocked_total", Help: "Jobs cancelled because Drom denied access.",
		}),
		CrawlRuns: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "crawl_runs_total", Help: "Region crawl runs by segment and final status.",
		}, []string{"segment", "status"}),
	}
	queueDepth := prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "river_queue_depth", Help: "River jobs waiting to run.",
	}, func() float64 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		n, err := store.New(pool).QueueDepth(ctx)
		if err != nil {
			return math.NaN()
		}
		return float64(n)
	})
	reg.MustRegister(m.Client.Requests, m.Client.Duration, m.ListingsNew, m.ListingsChanged,
		m.ParseErrors, m.Blocked, m.CrawlRuns, queueDepth)
	return m
}
