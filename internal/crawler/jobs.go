// Package crawler — задачи River для сбора объявлений Drom.
//
// Проход по выдаче раз в Config.Interval даёт наблюдения по всем объявлениям.
// Карточка запрашивается только у новых, изменившихся и пропавших из выдачи:
// полный проход по карточкам в сутки не помещается.
package crawler

import (
	"time"

	"github.com/riverqueue/river"
)

const (
	queueCrawl = "crawl"
	queueCards = "cards"
)

// CrawlAllArgs ставит проход по всем регионам сегмента.
type CrawlAllArgs struct{}

func (CrawlAllArgs) Kind() string { return "crawl_all" }

func (CrawlAllArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: queueCrawl, UniqueOpts: river.UniqueOpts{ByPeriod: time.Hour}}
}

// CrawlRegionArgs — проход по выдаче одного региона. Годы 0 — без ограничения.
type CrawlRegionArgs struct {
	Segment  string `json:"segment"`
	Region   int16  `json:"region"`
	YearFrom int16  `json:"year_from,omitempty"`
	YearTo   int16  `json:"year_to,omitempty"`
}

func (CrawlRegionArgs) Kind() string { return "crawl_region" }

func (CrawlRegionArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       queueCrawl,
		MaxAttempts: 3,
		UniqueOpts:  river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour},
	}
}

// FetchCardArgs — запрос карточки. Одна карточка не чаще раза в 6 часов,
// даже если объявление менялось на каждом проходе.
type FetchCardArgs struct {
	ExternalID int64  `json:"external_id" river:"unique"`
	URL        string `json:"url"`
}

func (FetchCardArgs) Kind() string { return "fetch_card" }

func (FetchCardArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       queueCards,
		MaxAttempts: 5,
		UniqueOpts:  river.UniqueOpts{ByArgs: true, ByPeriod: 6 * time.Hour},
	}
}

// MaintenanceArgs — партиции наблюдений наперёд и очистка старых страниц с ошибками разбора.
type MaintenanceArgs struct{}

func (MaintenanceArgs) Kind() string { return "maintenance" }
