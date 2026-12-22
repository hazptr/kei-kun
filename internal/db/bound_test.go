package db_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestBound: Bound's context ends HandlerTimeout (2 s) after it was derived, on the bubble's
// fake clock; an earlier deadline or a cancellation of the parent still wins.
func TestBound(t *testing.T) {
	t.Parallel()
	if db.HandlerTimeout != 2*time.Second {
		t.Errorf("HandlerTimeout %v, want 2s (ADR 0014 §3)", db.HandlerTimeout)
	}
	t.Run("ends at 2 s", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			ctx, cancel := db.Bound(t.Context())
			defer cancel()
			if dl, ok := ctx.Deadline(); !ok || !dl.Equal(start.Add(db.HandlerTimeout)) {
				t.Errorf("deadline %v (set %v), want %v", dl, ok, start.Add(db.HandlerTimeout))
			}
			time.Sleep(db.HandlerTimeout - time.Nanosecond)
			synctest.Wait()
			if err := ctx.Err(); err != nil {
				t.Errorf("1 ns before the bound: %v, want live", err)
			}
			<-ctx.Done()
			if got := time.Since(start); got != db.HandlerTimeout {
				t.Errorf("ended after %v, want %v", got, db.HandlerTimeout)
			}
			if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Errorf("err %v, want DeadlineExceeded", ctx.Err())
			}
		})
	})
	t.Run("earlier parent deadline", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			parent, cancelParent := context.WithTimeout(t.Context(), time.Second)
			defer cancelParent()
			ctx, cancel := db.Bound(parent)
			defer cancel()
			<-ctx.Done()
			if got := time.Since(start); got != time.Second {
				t.Errorf("ended after %v, want the parent's 1s", got)
			}
		})
	})
	t.Run("parent cancelled", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			parent, cancelParent := context.WithCancel(t.Context())
			ctx, cancel := db.Bound(parent)
			defer cancel()
			cancelParent()
			<-ctx.Done()
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Errorf("err %v, want Canceled", ctx.Err())
			}
		})
	})
}

// TestBoundRealPool: on a real pool, a statement Postgres doesn't finish (pg_sleep) returns at
// Bound's 2 s with the deadline's error, and the pool serves the next statement.
func TestBoundRealPool(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	if got := pool.Config().MaxConns; got != db.MaxConns {
		t.Errorf("pool of %d connections, want db.MaxConns (%d)", got, db.MaxConns)
	}
	start := time.Now() // before Bound, whose deadline runs from its call
	ctx, cancel := db.Bound(t.Context())
	defer cancel()
	_, err := pool.Exec(ctx, `SELECT pg_sleep(30)`)
	took := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err %v, want DeadlineExceeded", err)
	}
	if took < db.HandlerTimeout || took > db.HandlerTimeout+2*time.Second {
		t.Errorf("returned after %v, want about %v", took, db.HandlerTimeout)
	}
	var one int
	if err := pool.QueryRow(t.Context(), `SELECT 1`).Scan(&one); err != nil || one != 1 {
		t.Errorf("next statement: %d, %v", one, err)
	}
}
