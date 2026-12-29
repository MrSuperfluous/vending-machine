package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"vending/migrations"
)

type DB struct {
	read, write  *sql.DB
	providerMode string
}

func Open(ctx context.Context, path string, modes ...string) (*DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	write, err := openPool(ctx, absolute, true, 1)
	if err != nil {
		return nil, err
	}
	read, err := openPool(ctx, absolute, false, 4)
	if err != nil {
		_ = write.Close()
		return nil, err
	}
	mode := "groq"
	if len(modes) > 0 && modes[0] != "" {
		mode = modes[0]
	}
	return &DB{read: read, write: write, providerMode: mode}, nil
}

func openPool(ctx context.Context, path string, writer bool, connections int) (*sql.DB, error) {
	address := url.URL{Scheme: "file", Path: path}
	params := url.Values{
		"_busy_timeout": {"3000"},
		"_foreign_keys": {"on"},
		"_journal_mode": {"WAL"},
	}
	if writer {
		params.Set("_txlock", "immediate")
	} else {
		params.Set("_query_only", "on")
	}
	address.RawQuery = params.Encode()
	pool, err := sql.Open("sqlite3", address.String())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	pool.SetMaxOpenConns(connections)
	pool.SetMaxIdleConns(connections)
	if err := pool.PingContext(ctx); err != nil {
		_ = pool.Close()
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	return pool, nil
}

func (db *DB) Close() {
	_ = db.read.Close()
	_ = db.write.Close()
}

func (db *DB) Migrate(ctx context.Context) error {
	return db.writeTx(ctx, func(repo repository) error {
		var version int
		if err := repo.tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return fmt.Errorf("read migration version: %w", err)
		}
		ordered := []string{migrations.Initial, migrations.Commercial, migrations.InventoryBatches, migrations.Instrumentation,
			migrations.DispensingMaintenance}
		if version < 0 || version > len(ordered) {
			return fmt.Errorf("unsupported database schema version %d", version)
		}
		for index, migration := range ordered[version:] {
			next := version + index + 1
			if _, err := repo.tx.ExecContext(ctx, migration); err != nil {
				return fmt.Errorf("apply migration %d: %w", next, err)
			}
			if _, err := repo.tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", next)); err != nil {
				return fmt.Errorf("set migration version %d: %w", next, err)
			}
		}
		return nil
	})
}

// Fixed-width UTC values preserve chronological ordering in TEXT indexes.
const timestampLayout = "2006-01-02T15:04:05.000000000Z"

func timestamp(t time.Time) string { return t.UTC().Format(timestampLayout) }

func timestampOrNull(t *time.Time) any {
	if t == nil {
		return nil
	}
	return timestamp(*t)
}

type scanTime struct{ value time.Time }

func (s *scanTime) Scan(value any) error {
	if value == nil {
		s.value = time.Time{}
		return nil
	}
	raw, ok := value.(string)
	if !ok {
		return fmt.Errorf("scan UTC timestamp from %T", value)
	}
	var err error
	s.value, err = time.Parse(timestampLayout, raw)
	return err
}

func (s scanTime) pointer() *time.Time {
	if s.value.IsZero() {
		return nil
	}
	return &s.value
}

func jsonText(value []byte) any {
	if len(value) == 0 {
		return nil
	}
	return string(value)
}
