package tags

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
)

// The cores (ADR 0016, ADR 0013 §11): every change to a tag goes through one Prepare, holding
// every check, and its Run, carrying it out; the commands and the dashboard call the same two.

// Via is the surface an actor acts through.
type Via string

// The surfaces.
const (
	ViaCommand   Via = "command"
	ViaDashboard Via = "dashboard"
)

// Actor is who changes tags, as either surface knows them at the moment of the change.
type Actor struct {
	ID     snowflake.ID
	Member core.Member // roles and server-wide permissions, for the manager rule
	Via    Via
}

// op is what a Prepared does.
type op int

const (
	opCreate op = iota + 1
	opEdit
	opDelete
	opAlias
	opUnalias
)

// Prepared is a change whose checks passed; Run carries it out.
type Prepared struct {
	m       *Module
	actor   Actor
	op      op
	id      int64     // the tag, but for opCreate
	name    string    // the tag's primary name (the new one for opCreate)
	alias   string    // opAlias, opUnalias
	content string    // opCreate, opEdit
	since   time.Time // opEdit: the body's last change the editor saw; zero: no check
}

// Outcome is what Run did: the tag's ID and primary name, and the alias for an alias change.
type Outcome struct {
	ID    int64
	Name  string
	Alias string
}

// mayManage is the manager rule (ADR 0016): staff, or a member with a manager role, or with
// Manage Messages while no manager role is set.
func (m *Module) mayManage(a *Actor) bool {
	if m.shared.Current().IsStaff(a.Member) {
		return true
	}
	if roles := m.settings.Current().ManagerRoles; len(roles) > 0 {
		return core.HasAnyRole(a.Member.RoleIDs, roles)
	}
	return a.Member.Permissions.Has(discord.PermissionManageMessages)
}

// PrepareCreate checks a new tag named name with body content. Its one read (the tag count and
// the name) runs on ctx.
func (m *Module) PrepareCreate(ctx context.Context, a Actor, name, content string) (Prepared, core.Msg, error) {
	if !m.mayManage(&a) {
		return Prepared{}, msgNotManager(), nil
	}
	name, content = cleanName(name), cleanContent(content)
	if r := nameRefusal(name); refused(r) {
		return Prepared{}, r, nil
	}
	if r := contentRefusal(content); refused(r) {
		return Prepared{}, r, nil
	}
	var refusal core.Msg
	err := m.read(ctx, func(q db.DBTX) error {
		n, err := countTags(ctx, q, m.guild)
		if err != nil {
			return err
		}
		if n >= MaxTags {
			refusal = msgTagsFull(MaxTags)
			return nil
		}
		if _, taken, err := findName(ctx, q, m.guild, name); err != nil || taken {
			refusal = msgNameTaken(core.Quoted(name))
			return err
		}
		return nil
	})
	if err != nil || refused(refusal) {
		return Prepared{}, refusal, err
	}
	return Prepared{m: m, actor: a, op: opCreate, name: name, content: content}, core.Msg{}, nil
}

// PrepareEdit checks a new body for tag id. since, unless zero, is when the body the editor
// started from was last changed: a tag changed after it is refused as stale, here and in Run.
func (m *Module) PrepareEdit(ctx context.Context, a Actor, id int64, content string, since time.Time,
) (Prepared, core.Msg, error) {
	if !m.mayManage(&a) {
		return Prepared{}, msgNotManager(), nil
	}
	content = cleanContent(content)
	if r := contentRefusal(content); refused(r) {
		return Prepared{}, r, nil
	}
	t, refusal, err := m.existing(ctx, id)
	if err != nil || refused(refusal) {
		return Prepared{}, refusal, err
	}
	if stale(t.UpdatedAt, since) {
		return Prepared{}, msgEditStale(), nil
	}
	return Prepared{m: m, actor: a, op: opEdit, id: id, name: t.Name, content: content, since: since}, core.Msg{}, nil
}

// PrepareDelete checks deleting tag id with its aliases.
func (m *Module) PrepareDelete(ctx context.Context, a Actor, id int64) (Prepared, core.Msg, error) {
	if !m.mayManage(&a) {
		return Prepared{}, msgNotManager(), nil
	}
	t, refusal, err := m.existing(ctx, id)
	if err != nil || refused(refusal) {
		return Prepared{}, refusal, err
	}
	return Prepared{m: m, actor: a, op: opDelete, id: id, name: t.Name}, core.Msg{}, nil
}

// PrepareAlias checks giving tag id the alias alias.
func (m *Module) PrepareAlias(ctx context.Context, a Actor, id int64, alias string) (Prepared, core.Msg, error) {
	if !m.mayManage(&a) {
		return Prepared{}, msgNotManager(), nil
	}
	alias = cleanName(alias)
	if r := nameRefusal(alias); refused(r) {
		return Prepared{}, r, nil
	}
	var (
		t       stored
		refusal core.Msg
	)
	err := m.read(ctx, func(q db.DBTX) error {
		var found bool
		var err error
		if t, found, err = getTag(ctx, q, m.guild, id); err != nil || !found {
			refusal = msgGone()
			return err
		}
		if len(t.Aliases) >= MaxAliases {
			refusal = msgAliasesFull(MaxAliases)
			return nil
		}
		if _, taken, err := findName(ctx, q, m.guild, alias); err != nil || taken {
			refusal = msgNameTaken(core.Quoted(alias))
			return err
		}
		return nil
	})
	if err != nil || refused(refusal) {
		return Prepared{}, refusal, err
	}
	return Prepared{m: m, actor: a, op: opAlias, id: id, name: t.Name, alias: alias}, core.Msg{}, nil
}

// PrepareUnalias checks removing the alias alias from tag id; the tag's primary name is no
// alias.
func (m *Module) PrepareUnalias(ctx context.Context, a Actor, id int64, alias string) (Prepared, core.Msg, error) {
	if !m.mayManage(&a) {
		return Prepared{}, msgNotManager(), nil
	}
	alias = cleanName(alias)
	var (
		t       stored
		refusal core.Msg
	)
	err := m.read(ctx, func(q db.DBTX) error {
		var found bool
		var err error
		if t, found, err = getTag(ctx, q, m.guild, id); err != nil || !found {
			refusal = msgGone()
			return err
		}
		owner, found, err := findName(ctx, q, m.guild, alias)
		if err != nil || !found || owner.TagID != id || owner.Primary {
			refusal = msgNotAlias(core.Quoted(alias))
			return err
		}
		alias = owner.Name
		return nil
	})
	if err != nil || refused(refusal) {
		return Prepared{}, refusal, err
	}
	return Prepared{m: m, actor: a, op: opUnalias, id: id, name: t.Name, alias: alias}, core.Msg{}, nil
}

// existing reads tag id for a Prepare: the tag, or the refusal that it is gone.
func (m *Module) existing(ctx context.Context, id int64) (stored, core.Msg, error) {
	var (
		t     stored
		found bool
	)
	err := m.read(ctx, func(q db.DBTX) error {
		var err error
		t, found, err = getTag(ctx, q, m.guild, id)
		return err
	})
	if err != nil {
		return stored{}, core.Msg{}, err
	}
	if !found {
		return stored{}, msgGone(), nil
	}
	return t, core.Msg{}, nil
}

// stale reports whether a body last changed at updated is newer than the since an editor
// started from (zero: never stale). Postgres keeps microseconds, so they compare at that.
func stale(updated, since time.Time) bool {
	return !since.IsZero() && updated.UnixMicro() != since.UnixMicro()
}

// The races Run refuses: a change since Prepare that its checks would have refused.
var (
	errGone        = errors.New("tag gone")
	errStale       = errors.New("tag changed since the editor opened")
	errTagsFull    = errors.New("tag limit reached")
	errAliasesFull = errors.New("alias limit reached")
)

// Run carries out the change in one transaction, which first takes the server's tag lock (so
// the caps and the stale check hold against concurrent changes) and moves the tag version. A
// name taken, the tag gone or changed, or a cap reached since Prepare is the refusal Prepare
// gives then, with nothing written.
//
// Run doesn't reload the index: at 1,000 tags a reload reads a few MiB, about 0.3 s, which an
// interaction's 3 s answer shouldn't wait for. The caller answers, then calls Reload.
func (p Prepared) Run(ctx context.Context) (Outcome, core.Msg, error) {
	m := p.m
	out := Outcome{ID: p.id, Name: p.name, Alias: p.alias}
	err := m.inTx(ctx, func(q db.DBTX) error {
		if err := lockState(ctx, q, m.guild); err != nil {
			return err
		}
		if err := p.write(ctx, q, &out); err != nil {
			return err
		}
		return bump(ctx, q, m.guild)
	})
	switch {
	case errors.Is(err, errNameTaken):
		taken := p.name
		if p.op == opAlias {
			taken = p.alias
		}
		return Outcome{}, msgNameTaken(core.Quoted(taken)), nil
	case errors.Is(err, errGone):
		return Outcome{}, msgGone(), nil
	case errors.Is(err, errStale):
		return Outcome{}, msgEditStale(), nil
	case errors.Is(err, errTagsFull):
		return Outcome{}, msgTagsFull(MaxTags), nil
	case errors.Is(err, errAliasesFull):
		return Outcome{}, msgAliasesFull(MaxAliases), nil
	case err != nil:
		return Outcome{}, core.Msg{}, err
	}
	m.log.InfoContext(ctx, "tag changed", slog.String("change", p.op.String()), slog.Int64("tag", out.ID),
		slog.String("name", out.Name), slog.Uint64("by", uint64(p.actor.ID)), slog.String("via", string(p.actor.Via)))
	return out, core.Msg{}, nil
}

// Reload reloads the index after a change Run made, on its own bounded context from ctx, so
// prefix calls and autocomplete see it. A failure is logged: the index job catches up within
// 30 s.
func (m *Module) Reload(ctx context.Context) {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	if err := m.index.load(ctx); err != nil {
		m.log.WarnContext(ctx, "reload tags after a change", slog.Any("err", err))
	}
}

// write makes p's change on q, setting out's ID for a new tag.
func (p *Prepared) write(ctx context.Context, q db.DBTX, out *Outcome) error {
	m := p.m
	switch p.op {
	case opCreate:
		if n, err := countTags(ctx, q, m.guild); err != nil || n >= MaxTags {
			if err == nil {
				err = fmt.Errorf("%w: %d tags", errTagsFull, n)
			}
			return err
		}
		id, err := insertTag(ctx, q, m.guild, &newTag{Name: p.name, Content: p.content, OwnerID: p.actor.ID})
		out.ID = id
		return err
	case opEdit:
		if !p.since.IsZero() {
			t, found, err := getTag(ctx, q, m.guild, p.id)
			switch {
			case err != nil:
				return err
			case !found:
				return errGone
			case stale(t.UpdatedAt, p.since):
				return errStale
			}
		}
		return gone(updateContent(ctx, q, m.guild, p.id, p.content, p.actor.ID, false))
	case opDelete:
		return gone(deleteTag(ctx, q, m.guild, p.id))
	case opAlias:
		n, err := countAliases(ctx, q, m.guild, p.id)
		if err != nil {
			return err
		}
		if n >= MaxAliases {
			return fmt.Errorf("%w: %d aliases", errAliasesFull, n)
		}
		return insertName(ctx, q, m.guild, p.id, p.alias, false, p.actor.ID)
	case opUnalias:
		return gone(deleteAlias(ctx, q, m.guild, p.id, p.alias))
	}
	return fmt.Errorf("unknown tag change %d", p.op)
}

// gone turns a write that found no row into errGone.
func gone(ok bool, err error) error {
	if err == nil && !ok {
		return errGone
	}
	return err
}

// String names the change for logs.
func (o op) String() string {
	names := [...]string{"unknown", "create", "edit", "delete", "alias", "unalias"}
	if o < 0 || int(o) >= len(names) {
		return names[0]
	}
	return names[o]
}

// read runs fn in a bounded read-only transaction (db.Read on the pool).
func (m *Module) read(ctx context.Context, fn func(q db.DBTX) error) error {
	return m.reader(ctx, fn)
}

// inTx runs fn in a transaction on the pool.
func (m *Module) inTx(ctx context.Context, fn func(q db.DBTX) error) error {
	return db.InTx(ctx, m.pool, func(tx pgx.Tx) error { return fn(tx) })
}

// refused reports whether a Prepare's refusal is set: the zero Msg is none.
func refused(m core.Msg) bool { return m.ID != "" || m.Pattern != "" }
