package drom

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// ErrBlocked: Drom отказал в доступе (403). Капчи не обходим, задачу надо остановить.
var ErrBlocked = errors.New("drom: access blocked")

const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0 Safari/537.36"

// ClientMetrics — счётчики запросов к Drom.
type ClientMetrics struct {
	Requests *prometheus.CounterVec // по коду ответа; "error" — сетевая ошибка
	Duration prometheus.Histogram
}

// Client ходит в Drom не чаще одного запроса за interval на все горутины сразу.
//
// Обычный net/http: на 2026-11 Drom не проверяет TLS-отпечаток (отвечает и curl).
// Если начнёт, меняется только этот файл.
type Client struct {
	http       *http.Client
	interval   time.Duration
	maxRetries int
	backoff    time.Duration // первая пауза перед повтором, дальше удваивается
	metrics    ClientMetrics

	mu   sync.Mutex
	next time.Time
}

// NewClient создаёт клиента. maxRetries — повторы на 429, 5xx и сетевые ошибки.
func NewClient(interval time.Duration, maxRetries int, metrics ClientMetrics) *Client {
	return &Client{
		http:       &http.Client{Timeout: 30 * time.Second},
		interval:   interval,
		maxRetries: maxRetries,
		backoff:    10 * time.Second,
		metrics:    metrics,
	}
}

// Get скачивает страницу. 404 → ErrNotFound, 403 → ErrBlocked.
func (c *Client) Get(ctx context.Context, pageURL string) ([]byte, error) {
	backoff := c.backoff
	var lastErr error
	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if attempt > 0 {
			if err := sleep(ctx, backoff); err != nil {
				return nil, err
			}
			backoff *= 2
		}
		body, retry, err := c.do(ctx, pageURL)
		if !retry {
			return body, err
		}
		lastErr = err
	}
	return nil, fmt.Errorf("%s: giving up after %d attempts: %w", pageURL, c.maxRetries+1, lastErr)
}

func (c *Client) do(ctx context.Context, pageURL string) (body []byte, retry bool, err error) {
	if err := c.wait(ctx); err != nil {
		return nil, false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil, false, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9")

	started := time.Now()
	resp, err := c.http.Do(req)
	c.metrics.Duration.Observe(time.Since(started).Seconds())
	if err != nil {
		c.metrics.Requests.WithLabelValues("error").Inc()
		return nil, ctx.Err() == nil, fmt.Errorf("get %s: %w", pageURL, err)
	}
	defer resp.Body.Close()
	c.metrics.Requests.WithLabelValues(strconv.Itoa(resp.StatusCode)).Inc()

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, false, ErrNotFound
	case resp.StatusCode == http.StatusForbidden:
		return nil, false, ErrBlocked
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return nil, true, fmt.Errorf("get %s: status %d", pageURL, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, false, fmt.Errorf("get %s: status %d", pageURL, resp.StatusCode)
	}
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		return nil, true, fmt.Errorf("read %s: %w", pageURL, err)
	}
	return body, false, nil
}

// wait резервирует ближайшее окно для запроса. Окна раздаются по очереди, поэтому
// параллельные задачи вместе не превышают лимит.
func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	at := time.Now()
	if c.next.After(at) {
		at = c.next
	}
	c.next = at.Add(c.interval)
	c.mu.Unlock()
	return sleep(ctx, time.Until(at))
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// SearchURL — страница выдачи модели в регионе. Годы 0 — без ограничения.
// Регион задаётся двузначным кодом: region02 — Башкортостан.
func SearchURL(segment string, region int16, page int, yearFrom, yearTo int16) string {
	u := fmt.Sprintf("https://auto.drom.ru/region%02d/%s/", region, segment)
	if page > 1 {
		u += fmt.Sprintf("page%d/", page)
	}
	q := url.Values{}
	if yearFrom > 0 {
		q.Set("minyear", strconv.Itoa(int(yearFrom)))
	}
	if yearTo > 0 {
		q.Set("maxyear", strconv.Itoa(int(yearTo)))
	}
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}
