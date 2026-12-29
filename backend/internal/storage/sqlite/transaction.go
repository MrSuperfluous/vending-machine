package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"vending/internal/domain"
	"vending/internal/service"
)

type repository struct{ tx *sql.Tx }

type scanner interface{ Scan(...any) error }

func (db *DB) Read(ctx context.Context, fn func(service.Repository) error) error {
	return db.readTx(ctx, func(repo repository) error { return fn(repo) })
}

func (db *DB) Write(ctx context.Context, fn func(service.Repository) error) error {
	return db.writeTx(ctx, func(repo repository) error { return fn(repo) })
}

func (db *DB) readTx(ctx context.Context, fn func(repository) error) error {
	return inTransaction(ctx, db.read, &sql.TxOptions{ReadOnly: true}, fn)
}

func (db *DB) writeTx(ctx context.Context, fn func(repository) error) error {
	return inTransaction(ctx, db.write, nil, fn)
}

func inTransaction(ctx context.Context, pool *sql.DB, options *sql.TxOptions, fn func(repository) error) error {
	tx, err := pool.BeginTx(ctx, options)
	if err != nil {
		return fmt.Errorf("begin SQLite transaction: %w", err)
	}
	defer tx.Rollback()
	if err := fn(repository{tx: tx}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit SQLite transaction: %w", err)
	}
	return nil
}

func lookupError(operation string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%s: %w", operation, domain.ErrNotFound)
	}
	return fmt.Errorf("%s: %w", operation, err)
}
