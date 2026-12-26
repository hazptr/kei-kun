package tags

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The cores (ADR 0016 §3): every change to a tag, made by the commands and the dashboard alike.
// Each cleans its input, then checks the limits and writes in one transaction. A change that can't
// be made is webapi.Refusals, errGone or errStale (refusal), with nothing written.

// Via is the surface an actor acts through.
type Via string

// The surfaces.
const (
	ViaCommand   Via = "command"
	ViaDashboard Via = "dashboard"
)

// Actor is who changes tags, and through which surface. Both surfaces gate the changes on
// tags.manage before a core runs (the host's gate, the route's Need), so the cores trust it.
type Actor struct {
	ID  snowflake.ID
	Via Via
}

// Outcome is what a core did: the tag's ID and primary name, and the alias for an alias change.
type Outcome struct {
	ID    int64
	Name  string
	Alias string
}

// The fields a refusal can name, as the requests call them.
const (
	fieldName    = "name"
	fieldContent = "content"
	fieldEmbed   = "embed"
	fieldRoles   = "allowedRoles"
	fieldAlias   = "alias"
)

var (
	errGone  = errors.New("tag gone")
	errStale = errors.New("tag changed since the editor opened")
)

// refusal is the message of err when a core refused the change (its first refusal, the tag gone or
// changed); false for any other error, and for nil.
func refusal(err error) (core.Msg, bool) {
	if bad, ok := errors.AsType[webapi.Refusals](err); ok {
		return bad[0].Msg, true
	}
	switch {
	case errors.Is(err, errGone):
		return msgGone(), true
	case errors.Is(err, errStale):
		return msgEditStale(), true
	}
	return core.Msg{}, false
}

// create saves a new tag of a's, named name, with body b and options o.
func (m *Module) create(ctx context.Context, a Actor, name string, b Body, o Options) (Outcome, error) {
	name = cleanName(name)
	b, o, bad := cleanFields(b, o, m.guild)
	if err := withName(bad, name).Err(); err != nil {
		return Outcome{}, err
	}
	return m.write(ctx, a, "create", func(q db.DBTX) (Outcome, error) {
		n, err := countTags(ctx, q, m.guild)
		if err != nil {
			return Outcome{}, err
		}
		if n >= MaxTags {
			return Outcome{}, webapi.Refusals{{Msg: msgTagsFull(MaxTags)}}
		}
		id, err := insertTag(ctx, q, m.guild, &newTag{Name: name, Body: b, OwnerID: a.ID, Options: o})
		return Outcome{ID: id, Name: name}, taken(err, fieldName, name)
	})
}

// edit replaces tag id's body and options, if the tag is still as of base, its last change when the
// editor opened.
func (m *Module) edit(ctx context.Context, a Actor, id int64, b Body, o Options, base time.Time) (Outcome, error) {
	b, o, bad := cleanFields(b, o, m.guild)
	if err := bad.Err(); err != nil {
		return Outcome{}, err
	}
	return m.write(ctx, a, "edit", func(q db.DBTX) (Outcome, error) {
		t, err := existing(ctx, q, m.guild, id)
		if err != nil {
			return Outcome{}, err
		}
		// Postgres keeps microseconds.
		if t.UpdatedAt.UnixMicro() != base.UnixMicro() {
			return Outcome{}, errStale
		}
		return Outcome{ID: id, Name: t.Name}, gone(updateTag(ctx, q, m.guild, id, b, o, a.ID, false, nil))
	})
}

// remove deletes tag id with its aliases.
func (m *Module) remove(ctx context.Context, a Actor, id int64) (Outcome, error) {
	return m.write(ctx, a, "delete", func(q db.DBTX) (Outcome, error) {
		t, err := existing(ctx, q, m.guild, id)
		if err != nil {
			return Outcome{}, err
		}
		return Outcome{ID: id, Name: t.Name}, gone(deleteTag(ctx, q, m.guild, id))
	})
}

// alias gives tag id the alias name.
func (m *Module) alias(ctx context.Context, a Actor, id int64, name string) (Outcome, error) {
	name = cleanName(name)
	if r := nameRefusal(name); refused(r) {
		return Outcome{}, webapi.Refusals{{Field: fieldAlias, Msg: r}}
	}
	return m.write(ctx, a, "alias", func(q db.DBTX) (Outcome, error) {
		t, err := existing(ctx, q, m.guild, id)
		if err != nil {
			return Outcome{}, err
		}
		if len(t.Aliases) >= MaxAliases {
			return Outcome{}, webapi.Refusals{{Msg: msgAliasesFull(MaxAliases)}}
		}
		err = insertName(ctx, q, m.guild, id, name, false, a.ID)
		return Outcome{ID: id, Name: t.Name, Alias: name}, taken(err, fieldAlias, name)
	})
}

// unalias removes the alias name from tag id; the tag's primary name is no alias. The outcome has the
// alias as it was stored.
func (m *Module) unalias(ctx context.Context, a Actor, id int64, name string) (Outcome, error) {
	name = cleanName(name)
	return m.write(ctx, a, "unalias", func(q db.DBTX) (Outcome, error) {
		t, err := existing(ctx, q, m.guild, id)
		if err != nil {
			return Outcome{}, err
		}
		owner, found, err := findName(ctx, q, m.guild, name)
		if err != nil {
			return Outcome{}, err
		}
		if !found || owner.TagID != id || owner.Primary {
			return Outcome{}, webapi.Refusals{{Msg: msgNotAlias(core.Quoted(name))}}
		}
		return Outcome{ID: id, Name: t.Name, Alias: owner.Name}, gone(deleteAlias(ctx, q, m.guild, id, owner.Name))
	})
}

// write runs fn in one transaction, which first takes the server's tag lock (so what fn checks holds
// against concurrent changes, the import's too) and moves the tag version, and logs the change what
// of a's.
//
// It doesn't reload the index: at 1,000 tags a reload reads a few MiB, about 0.3 s, which an
// interaction's 3 s answer shouldn't wait for. The caller answers, then calls Reload.
func (m *Module) write(ctx context.Context, a Actor, what string, fn func(q db.DBTX) (Outcome, error)) (Outcome, error) {
	var out Outcome
	err := db.InTx(ctx, m.pool, func(tx pgx.Tx) error {
		if err := lockState(ctx, tx, m.guild); err != nil {
			return err
		}
		var err error
		if out, err = fn(tx); err != nil {
			return err
		}
		return bump(ctx, tx, m.guild)
	})
	if err != nil {
		return Outcome{}, fmt.Errorf("%s tag: %w", what, err)
	}
	m.log.InfoContext(ctx, "tag changed", slog.String("change", what), slog.Int64("tag", out.ID),
		slog.String("name", out.Name), slog.Uint64("by", uint64(a.ID)), slog.String("via", string(a.Via)))
	return out, nil
}

// Reload reloads the index after a change that was stored, so prefix calls and autocomplete see it.
// It is bounded by itself and doesn't end with ctx: a closed page mustn't leave the old text in use.
// A failure is logged: the index job catches up within 30 s. Nothing while the feature is Off.
func (m *Module) Reload(ctx context.Context) {
	if m.off {
		return
	}
	ctx, cancel := db.Bound(context.WithoutCancel(ctx))
	defer cancel()
	if err := m.index.load(ctx); err != nil {
		m.log.WarnContext(ctx, "reload tags after a change", slog.Any("err", err))
	}
}

// existing is getTag with errGone for no tag.
func existing(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) (stored, error) {
	t, found, err := getTag(ctx, q, guild, id)
	return t, gone(found, err)
}

// gone turns a statement that found no row into errGone.
func gone(ok bool, err error) error {
	if err == nil && !ok {
		return errGone
	}
	return err
}

// taken is err, or the refusal of name at field when err says that a tag has it.
func taken(err error, field, name string) error {
	if errors.Is(err, errNameTaken) {
		return webapi.Refusals{{Field: field, Msg: msgNameTaken(core.Quoted(name))}}
	}
	return err
}

// read runs fn in a bounded read-only transaction (db.Read on the pool).
func (m *Module) read(ctx context.Context, fn func(q db.DBTX) error) error {
	return m.reader(ctx, fn)
}

// refused reports whether a check's refusal is set: the zero Msg is none.
func refused(m core.Msg) bool { return m.ID != "" || m.Pattern != "" }
