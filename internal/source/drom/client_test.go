package drom

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func testClient() *Client {
	c := NewClient(time.Millisecond, 2, ClientMetrics{
		Requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "r"}, []string{"code"}),
		Duration: prometheus.NewHistogram(prometheus.HistogramOpts{Name: "d"}),
	})
	c.backoff = time.Millisecond
	return c
}

func TestClientGet(t *testing.T) {
	tests := []struct {
		name      string
		codes     []int // ответы сервера по порядку, последний повторяется
		wantErr   error
		wantCalls int32
	}{
		{"ok", []int{200}, nil, 1},
		{"retry after 429", []int{429, 200}, nil, 2},
		{"retry after 502", []int{502, 503, 200}, nil, 3},
		{"gives up", []int{429}, nil, 3},
		{"not found", []int{404}, ErrNotFound, 1},
		{"blocked is not retried", []int{403}, ErrBlocked, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := int(calls.Add(1)) - 1
				w.WriteHeader(tt.codes[min(n, len(tt.codes)-1)])
				_, _ = w.Write([]byte("page"))
			}))
			defer srv.Close()

			body, err := testClient().Get(context.Background(), srv.URL)
			switch {
			case tt.name == "gives up":
				if err == nil {
					t.Error("expected error after retries")
				}
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("err = %v, want %v", err, tt.wantErr)
				}
			case err != nil || string(body) != "page":
				t.Errorf("body = %q, err = %v", body, err)
			}
			if calls.Load() != tt.wantCalls {
				t.Errorf("calls = %d, want %d", calls.Load(), tt.wantCalls)
			}
		})
	}
}

func TestClientRateLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	c := testClient()
	c.interval = 50 * time.Millisecond
	started := time.Now()
	for range 3 {
		if _, err := c.Get(context.Background(), srv.URL); err != nil {
			t.Fatalf("Get: %v", err)
		}
	}
	// первый запрос сразу, ещё два — через интервал
	if elapsed := time.Since(started); elapsed < 100*time.Millisecond {
		t.Errorf("3 requests took %s, want at least 100ms", elapsed)
	}
}

func TestSearchURL(t *testing.T) {
	tests := []struct {
		region         int16
		page           int
		yearFrom, year int16
		want           string
	}{
		{2, 1, 0, 0, "https://auto.drom.ru/region02/lada/vesta/"},
		{77, 3, 0, 0, "https://auto.drom.ru/region77/lada/vesta/page3/"},
		{16, 2, 2015, 2019, "https://auto.drom.ru/region16/lada/vesta/page2/?maxyear=2019&minyear=2015"},
	}
	for _, tt := range tests {
		if got := SearchURL("lada/vesta", tt.region, tt.page, tt.yearFrom, tt.year); got != tt.want {
			t.Errorf("SearchURL = %s, want %s", got, tt.want)
		}
	}
}
