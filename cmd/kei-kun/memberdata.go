package main

import (
	"context"
	"fmt"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/antispam"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/emoji"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/levels"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/modlog"
	"github.com/hazptr/kei-kun/internal/quotes"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/starboard"
)

// memberData deletes what the bot keeps about a member (ADR 0013 §18). Each
// package deletes from its own tables, whatever its module's mode; of the running ones, those that hold
// members' data in memory write it first.
type memberData struct {
	pool   *pgxpool.Pool
	settle []func(context.Context) error
}

// newMemberData finds the modules in mods that hold members' data; a stand-in holds none.
func newMemberData(pool *pgxpool.Pool, mods []core.Module) *memberData {
	d := &memberData{pool: pool}
	for _, m := range mods {
		switch m := m.(type) {
		case *levels.Module:
			d.settle = append(d.settle, m.Settle)
		case *shadowlog.Service:
			d.settle = append(d.settle, m.Settle)
		}
	}
	return d
}

// Delete deletes member's data in one transaction; moderation deletes their moderation history too.
// After a failure nothing is deleted and it can be called again.
func (d *memberData) Delete(ctx context.Context, member snowflake.ID, moderation bool) error {
	for _, settle := range d.settle {
		if err := settle(ctx); err != nil {
			return err
		}
	}
	err := db.InTx(ctx, d.pool, func(tx pgx.Tx) error {
		steps := []func(context.Context, db.DBTX, snowflake.ID) error{
			levels.DeleteMember, shadowlog.DeleteMember, mod.DeleteMember, github.DeleteMember, dashboard.DeleteMember,
			emoji.DeleteMember, quotes.DeleteMember, starboard.DeleteMember,
			func(ctx context.Context, q db.DBTX, member snowflake.ID) error {
				return filing.DeleteMember(ctx, q, member, moderation)
			},
		}
		if moderation {
			steps = append(steps, antispam.DeleteMember, cases.DeleteMember)
		}
		for _, del := range steps {
			if err := del(ctx, tx, member); err != nil {
				return err
			}
		}
		// Last: a delete event waits for the messages' rows from here on only.
		return modlog.DeleteMember(ctx, tx, member, moderation)
	})
	if err != nil {
		return fmt.Errorf("delete member data: %w", err)
	}
	return nil
}
