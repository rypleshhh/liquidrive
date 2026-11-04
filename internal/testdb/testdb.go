// Package testdb даёт интеграционным тестам чистую базу с применёнными миграциями.
//
// Миграции применяются один раз к базе-шаблону, имя которой зависит от содержимого
// миграций. Каждый тест получает копию шаблона (CREATE DATABASE ... TEMPLATE): это
// быстрее, чем прогонять миграции заново.
package testdb

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rypleshhh/liquidrive/migrations"
)

// New возвращает пул к новой базе. Без TEST_DATABASE_URL тест пропускается.
// Роли из TEST_DATABASE_URL нужно право CREATEDB.
func New(t *testing.T) *pgxpool.Pool {
	t.Helper()
	adminURL := os.Getenv("TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	defer admin.Close(ctx)

	tmpl, err := ensureTemplate(ctx, admin, adminURL)
	if err != nil {
		t.Fatalf("template db: %v", err)
	}

	name := "liquidrive_test_" + randomSuffix(t)
	if _, err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s", name, tmpl)); err != nil {
		t.Fatalf("create test db: %v", err)
	}
	dsn, err := withDatabase(adminURL, name)
	if err != nil {
		t.Fatalf("test db url: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		conn, err := pgx.Connect(context.Background(), adminURL)
		if err != nil {
			t.Errorf("cleanup connect: %v", err)
			return
		}
		defer conn.Close(context.Background())
		if _, err := conn.Exec(context.Background(), fmt.Sprintf("DROP DATABASE %s WITH (FORCE)", name)); err != nil {
			t.Errorf("drop test db: %v", err)
		}
	})
	return pool
}

// ensureTemplate создаёт шаблон под advisory lock: пакеты тестов идут параллельными процессами.
func ensureTemplate(ctx context.Context, admin *pgx.Conn, adminURL string) (string, error) {
	sum, err := migrationsHash()
	if err != nil {
		return "", err
	}
	name := "liquidrive_tmpl_" + sum[:12]

	if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock(hashtext('liquidrive_testdb'))"); err != nil {
		return "", fmt.Errorf("lock: %w", err)
	}
	defer func() {
		// при ошибке lock всё равно снимется вместе с соединением
		_, _ = admin.Exec(ctx, "SELECT pg_advisory_unlock(hashtext('liquidrive_testdb'))")
	}()

	var exists bool
	if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil {
		return "", fmt.Errorf("check template: %w", err)
	}
	if exists {
		return name, nil
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		return "", fmt.Errorf("create template: %w", err)
	}
	dsn, err := withDatabase(adminURL, name)
	if err != nil {
		return "", err
	}
	if err := migrations.Up(ctx, dsn); err != nil {
		_, _ = admin.Exec(ctx, "DROP DATABASE "+name)
		return "", err
	}
	return name, nil
}

// withDatabase подменяет базу в URL: pgx ConnString() отдаёт исходную строку, а не собранную из полей.
func withDatabase(rawURL, name string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("parse TEST_DATABASE_URL: %w", err)
	}
	u.Path = "/" + name
	return u.String(), nil
}

func migrationsHash() (string, error) {
	h := sha256.New()
	err := fs.WalkDir(migrations.FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(migrations.FS, path)
		if err != nil {
			return err
		}
		h.Write([]byte(path))
		h.Write(b)
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("hash migrations: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func randomSuffix(t *testing.T) string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("random: %v", err)
	}
	return hex.EncodeToString(b)
}
