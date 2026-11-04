package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/rypleshhh/liquidrive/internal/archive"
)

const usage = `usage: liquidrive <command> [flags]

commands:
  import-archive   load the Drom archive CSV into archive.drom_listing`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	switch args[0] {
	case "import-archive":
		return importArchive(ctx, log, args[1:])
	default:
		return fmt.Errorf("unknown command %q\n\n%s", args[0], usage)
	}
}

func importArchive(ctx context.Context, log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("import-archive", flag.ContinueOnError)
	file := fs.String("file", os.Getenv("DROM_ARCHIVE_CSV"), "path to the archive CSV (env DROM_ARCHIVE_CSV)")
	truncate := fs.Bool("truncate", false, "replace existing rows")
	rejectsPath := fs.String("rejects", "", "where to write rejected rows (default: <file>.rejects.csv)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *file == "" {
		return errors.New("archive path is not set: use -file or DROM_ARCHIVE_CSV")
	}
	if *rejectsPath == "" {
		*rejectsPath = *file + ".rejects.csv"
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("DATABASE_URL is not set")
	}

	src, err := os.Open(*file)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer src.Close()

	rejects, err := os.Create(*rejectsPath)
	if err != nil {
		return fmt.Errorf("create rejects file: %w", err)
	}
	defer rejects.Close()

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.Close(context.Background())

	log.Info("import started", "file", *file, "truncate", *truncate)
	started := time.Now()
	stats, err := archive.Load(ctx, conn, src, rejects, *truncate, log)
	if errors.Is(err, archive.ErrNotEmpty) {
		return fmt.Errorf("%w: rerun with -truncate to replace", err)
	}
	if err != nil {
		return fmt.Errorf("import archive: %w", err)
	}
	log.Info("import finished",
		"read", stats.Read, "loaded", stats.Loaded, "rejected", stats.Rejected,
		"corrections_unmapped", stats.CorrectionsUnmapped,
		"elapsed", time.Since(started).Round(time.Second), "rejects_file", *rejectsPath)
	return rejects.Close()
}
