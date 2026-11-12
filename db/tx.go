package db

import (
	"context"
	"database/sql"
	"fmt"
)

type txKey struct{}

type txState struct {
	db    *DB
	tx    *sql.Tx
	depth int
	prev  *txState
}

func txFrom(ctx context.Context, d *DB) *txState {
	if ctx == nil {
		return nil
	}
	for st, _ := ctx.Value(txKey{}).(*txState); st != nil; st = st.prev {
		if st.db == d {
			return st
		}
	}
	return nil
}

// InTx reports whether ctx carries a transaction of d.
func (d *DB) InTx(ctx context.Context) bool { return txFrom(ctx, d) != nil }

// Tx runs fn inside a transaction. Every query made with the ctx passed to fn
// (db.*, model.*) uses the transaction. If fn returns an error or panics the
// transaction is rolled back. Nested calls use SAVEPOINTs.
//
//	err := db.Tx(ctx, func(ctx context.Context) error {
//	    if err := model.Create(ctx, &order); err != nil { return err }
//	    _, err := db.Exec(ctx, "UPDATE stock SET qty = qty - ? WHERE id = ?", 1, id)
//	    return err
//	})
func (d *DB) Tx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if st := txFrom(ctx, d); st != nil {
		return d.savepoint(ctx, st, fn)
	}
	tx, err := d.w.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("db: begin: %w", err)
	}
	prev, _ := ctx.Value(txKey{}).(*txState)
	st := &txState{db: d, tx: tx, prev: prev}
	tctx := context.WithValue(ctx, txKey{}, st)
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()
	if err = fn(tctx); err != nil {
		if rb := tx.Rollback(); rb != nil && rb != sql.ErrTxDone {
			return fmt.Errorf("%w (rollback: %v)", err, rb)
		}
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("db: commit: %w", err)
	}
	return nil
}

func (d *DB) savepoint(ctx context.Context, st *txState, fn func(ctx context.Context) error) (err error) {
	st.depth++
	name := fmt.Sprintf("bb_sp_%d", st.depth)
	defer func() { st.depth-- }()
	if _, err = st.tx.ExecContext(ctx, "SAVEPOINT "+name); err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_, _ = st.tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+name)
			panic(p)
		}
	}()
	if err = fn(ctx); err != nil {
		_, _ = st.tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+name)
		return err
	}
	_, err = st.tx.ExecContext(ctx, "RELEASE SAVEPOINT "+name)
	return err
}
