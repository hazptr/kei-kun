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
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/levels"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/modlog"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// memberData deletes what the bot keeps about a member (ADR 0013, amendment delete-member-data). Each
// package deletes from its own tables, whatever its module's mode; of the running ones, those that hold
// members' data in memory write it first.
type memberData struct {
	pool    *pgxpool.Pool
	settle  []func(context.Context) error
	logging *modlog.Module // nil while it doesn't run
	dir     string         // the attachment directory; "" none
}

// newMemberData finds the modules in mods that hold members' data; a stand-in holds none.
func newMemberData(pool *pgxpool.Pool, dir string, mods []core.Module) *memberData {
	d := &memberData{pool: pool, dir: dir}
	for _, m := range mods {
		switch m := m.(type) {
		case *levels.Module:
			d.settle = append(d.settle, m.Settle)
		case *shadowlog.Service:
			d.settle = append(d.settle, m.Settle)
		case *modlog.Module:
			d.logging = m
		}
	}
	return d
}

// Delete deletes member's data in one transaction, then their files; moderation deletes their moderation
// history too. After a failure it can be called again; dashboard.ErrFilesLeft is one of the files only.
func (d *memberData) Delete(ctx context.Context, member snowflake.ID, moderation bool) error {
	for _, settle := range d.settle {
		if err := settle(ctx); err != nil {
			return err
		}
	}
	var files modlog.Files
	err := db.InTx(ctx, d.pool, func(tx pgx.Tx) error {
		steps := []func(context.Context, db.DBTX, snowflake.ID) error{
			levels.DeleteMember, shadowlog.DeleteMember, mod.DeleteMember, github.DeleteMember, dashboard.DeleteMember,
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
		var err error
		files, err = modlog.DeleteMember(ctx, tx, member, moderation)
		return err //nolint:wrapcheck // names the step, as those above
	})
	if err != nil {
		return fmt.Errorf("delete member data: %w", err)
	}
	if d.logging != nil {
		err = d.logging.DropFiles(ctx, files)
	} else {
		err = modlog.DropFilesIn(ctx, d.dir, d.pool, files)
	}
	if err != nil {
		return fmt.Errorf("delete member data: %w: %w", dashboard.ErrFilesLeft, err)
	}
	return nil
}
