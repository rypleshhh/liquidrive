package archive

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

var table = pgx.Identifier{"archive", "drom_listing"}

// ErrNotEmpty: таблица уже заполнена, а перезаливка не запрошена.
var ErrNotEmpty = errors.New("archive.drom_listing is not empty")

// Stats — итог загрузки.
type Stats struct {
	Read                int64 // записей в CSV без заголовка
	Loaded              int64
	Rejected            int64
	CorrectionsUnmapped int64            // загружены без corrected_from
	Unmapped            map[string]int64 // по колонке: подписей, которых нет в словаре vehicle
}

// Load загружает CSV одной транзакцией: при ошибке в таблице остаётся прежнее содержимое.
// Отклонённые строки пишутся в rejects и загрузку не прерывают.
func Load(ctx context.Context, conn *pgx.Conn, src io.Reader, rejects io.Writer, truncate bool, log *slog.Logger) (Stats, error) {
	reader := csv.NewReader(src)
	reader.ReuseRecord = true
	reader.FieldsPerRecord = -1 // число полей проверяет parseRecord, строка уходит в отказы

	header, err := reader.Read()
	if err != nil {
		return Stats{}, fmt.Errorf("read header: %w", err)
	}
	if err := checkHeader(header); err != nil {
		return Stats{}, fmt.Errorf("header: %w", err)
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		return Stats{}, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx) // после Commit — no-op

	if truncate {
		if _, err := tx.Exec(ctx, "TRUNCATE archive.drom_listing"); err != nil {
			return Stats{}, fmt.Errorf("truncate: %w", err)
		}
	} else {
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM archive.drom_listing)").Scan(&exists); err != nil {
			return Stats{}, fmt.Errorf("check table: %w", err)
		}
		if exists {
			return Stats{}, ErrNotEmpty
		}
	}

	source := &rowSource{ctx: ctx, csv: reader, rejects: csv.NewWriter(rejects), log: log, started: time.Now()}
	if err := source.rejects.Write([]string{"record", "line", "reason", "url"}); err != nil {
		return Stats{}, fmt.Errorf("write rejects header: %w", err)
	}

	copied, err := tx.CopyFrom(ctx, table, copyColumns, source)
	source.rejects.Flush()
	if err != nil {
		return source.stats, fmt.Errorf("copy: %w", err)
	}
	if err := source.rejects.Error(); err != nil {
		return source.stats, fmt.Errorf("write rejects: %w", err)
	}
	if copied != source.stats.Loaded {
		return source.stats, fmt.Errorf("copied %d rows, expected %d", copied, source.stats.Loaded)
	}
	if err := tx.Commit(ctx); err != nil {
		return source.stats, fmt.Errorf("commit: %w", err)
	}

	// ANALYZE — статистика для планировщика. VACUUM заполняет visibility map: без неё
	// index-only scan ходит в кучу за каждой строкой (замер: 10 млн heap fetches, 2,5 с → 34 с).
	if _, err := conn.Exec(ctx, "VACUUM (ANALYZE) archive.drom_listing"); err != nil {
		return source.stats, fmt.Errorf("vacuum: %w", err)
	}
	return source.stats, nil
}

const progressEvery = 1_000_000

// rowSource отдаёт строки в COPY по одной, не держа файл в памяти.
type rowSource struct {
	ctx     context.Context
	csv     *csv.Reader
	rejects *csv.Writer
	log     *slog.Logger
	started time.Time
	stats   Stats
	current []any
	err     error
}

func (s *rowSource) Next() bool {
	for {
		if err := s.ctx.Err(); err != nil {
			s.err = err
			return false
		}
		fields, err := s.csv.Read()
		if errors.Is(err, io.EOF) {
			return false
		}
		s.stats.Read++
		if s.stats.Read%progressEvery == 0 {
			s.log.Info("import progress", "read", s.stats.Read, "rejected", s.stats.Rejected,
				"rows_per_sec", int(float64(s.stats.Read)/time.Since(s.started).Seconds()))
		}

		var parseErr *csv.ParseError
		if errors.As(err, &parseErr) {
			s.reject(parseErr.Line, err, "")
			continue
		}
		if err != nil {
			s.err = fmt.Errorf("read record %d: %w", s.stats.Read, err)
			return false
		}

		rec, err := parseRecord(fields)
		if err != nil {
			line, _ := s.csv.FieldPos(0)
			s.reject(line, err, field(fields, colURL))
			continue
		}
		rec.RowNum = s.stats.Read
		if rec.correctionsUnmapped() {
			s.stats.CorrectionsUnmapped++
		}
		for _, col := range rec.Unmapped {
			if s.stats.Unmapped == nil {
				s.stats.Unmapped = map[string]int64{}
			}
			s.stats.Unmapped[col]++
		}
		s.stats.Loaded++
		s.current = rec.values()
		return true
	}
}

func (s *rowSource) Values() ([]any, error) { return s.current, nil }

func (s *rowSource) Err() error { return s.err }

func (s *rowSource) reject(line int, reason error, url string) {
	s.stats.Rejected++
	// ошибку записи проверяем один раз в конце через csv.Writer.Error
	_ = s.rejects.Write([]string{strconv.FormatInt(s.stats.Read, 10), strconv.Itoa(line), reason.Error(), url})
}

func field(fields []string, i int) string {
	if i < len(fields) {
		return fields[i]
	}
	return ""
}
