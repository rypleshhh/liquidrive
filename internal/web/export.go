package web

import (
	"context"
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/rypleshhh/liquidrive/internal/explorer"
)

// exportLimit — потолок выгрузки: больше в Excel всё равно не смотрят, а запрос не должен
// часами держать соединение.
const exportLimit = 100_000

// exportTimeout — предел выгрузки целиком. Он больше общих пределов сервера (запись ответа
// 30 с, statement_timeout пула 15 с), поэтому оба продлеваются только для этого запроса.
const exportTimeout = 2 * time.Minute

// exportCSV выгружает выборку в CSV для Excel: точка с запятой, UTF-8 с BOM. Строки идут
// потоком из базы в ответ, в памяти не собираются.
func (s *server) exportCSV(w http.ResponseWriter, r *http.Request) {
	req, src, q, err := s.selection(r)
	if err != nil {
		// иначе браузер сохранит страницу с ошибкой под именем .csv
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), exportTimeout)
	defer cancel()
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(exportTimeout)); err != nil {
		s.log.Warn("export csv: write deadline", "err", err)
	}
	// Строки отдаются клиенту по мере чтения: медленный клиент растягивает запрос, и общий
	// statement_timeout оборвал бы выгрузку. Транзакция только читающая, SET LOCAL живёт до её конца.
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		s.failPlain(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = '"+strconv.Itoa(int(exportTimeout/time.Millisecond))+"'"); err != nil {
		s.failPlain(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+exportName(req)+`"`)
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF}) // BOM: без него Excel читает UTF-8 как cp1251
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	_ = cw.Write([]string{"id_drom", "url", "год", "цена_руб", "пробег_км", "регион", "коробка", "топливо",
		"привод", "кузов", "объём_л", "мощность_лс", "продавец", "дата"})
	err = explorer.EachListing(ctx, tx, src, q, exportLimit, func(row explorer.Row) error {
		return cw.Write([]string{
			optInt(row.ExternalID), csvURL(row.URL), optInt(row.Year), strconv.FormatInt(row.PriceRub, 10),
			optInt(row.MileageKm), regionName(row.RegionCode), csvLabel(transmissionLabels, row.Transmission),
			csvLabel(fuelLabels, row.Fuel), csvLabel(driveLabels, row.Drive), csvLabel(bodyLabels, row.Body),
			optFloat(row.EngineVolume, 1), optFloat(row.PowerHP, 0), csvLabel(sellerLabels, row.Seller),
			row.Date.In(time.Local).Format(time.DateOnly),
		})
	})
	cw.Flush()
	if err == nil {
		err = cw.Error()
	}
	if err != nil {
		// заголовки уже отправлены: обрыв выгрузки виден только в логе и по неполному файлу
		s.log.Error("export csv", "query", r.URL.RawQuery, "err", err)
	}
}

// failPlain — ошибка сервера до начала выгрузки: подробности в лог, клиенту — 500.
func (s *server) failPlain(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("export csv", "query", r.URL.RawQuery, "err", err)
	http.Error(w, "Не удалось выполнить запрос, подробности в логе сервера.", http.StatusInternalServerError)
}

// csvURL — ссылка только на Drom. Остальные поля выгрузки — числа и значения из справочника,
// а ссылка приходит с чужого сайта: строку вида «=HYPERLINK(...)» Excel выполнил бы как формулу.
func csvURL(s string) string {
	if u := dromURL(s); u != "#" {
		return string(u)
	}
	return ""
}

// csvLabel — подпись значения, как в таблице; нет значения — пустая ячейка, а не «—».
func csvLabel(options []option, v *string) string {
	if v == nil {
		return ""
	}
	return label(options, v)
}

func optInt[T int16 | int32 | int64](v *T) string {
	if v == nil {
		return ""
	}
	return strconv.FormatInt(int64(*v), 10)
}

// optFloat пишет дробь с запятой: русский Excel, который делит столбцы по «;», точку
// в числе не узнаёт и читает «1.6» как текст или дату.
func optFloat(v *float64, prec int) string {
	if v == nil {
		return ""
	}
	return strings.Replace(strconv.FormatFloat(*v, 'f', prec, 64), ".", ",", 1)
}

// exportName — имя файла по выборке: liquidrive-toyota-camry-archive.csv. В заголовок
// Content-Disposition попадают только латиница, цифры и дефис.
func exportName(r Request) string {
	parts := []string{"liquidrive", r.Filter.Brand, r.Filter.Model}
	switch {
	case r.Source == SourceArchive:
		parts = append(parts, "archive")
	case !r.AsOf.IsZero():
		parts = append(parts, r.AsOf.In(time.Local).Format("2006-01-02-1504"))
	}
	var b strings.Builder
	for _, p := range parts {
		p = strings.Map(func(c rune) rune {
			if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' {
				return c
			}
			return -1
		}, strings.ToLower(p))
		if p != "" {
			if b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteString(p)
		}
	}
	return b.String() + ".csv"
}
