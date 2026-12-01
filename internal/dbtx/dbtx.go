// Package dbtx provides a single transaction helper so services do not depend
// on pgxpool's method set and tests can substitute a pool.
package dbtx

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// BeginFunc runs fn in a transaction, committing on nil error and rolling back
// otherwise. The rollback uses a background context so it still runs when the
// request context was already cancelled.
func BeginFunc(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
