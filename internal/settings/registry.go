package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
)

// Registry holds the guild's settings groups, stored in guild_settings (one JSON document per
// group, versioned) with every version in guild_settings_audit. Groups are added with Describe
// or Register at start; after that the registry and its groups are safe for concurrent use.
type Registry struct {
	pool    *pgxpool.Pool
	guild   snowflake.ID
	english English
	log     *slog.Logger

	mu     sync.Mutex
	groups []*Group
}

// NewRegistry returns an empty registry for guild's settings, whose groups' text resolves from
// english (CheckSpec refuses a spec whose messages it lacks).
func NewRegistry(pool *pgxpool.Pool, guild snowflake.ID, english English, log *slog.Logger) *Registry {
	return &Registry{pool: pool, guild: guild, english: english, log: log}
}

// Guild is the server whose settings the registry holds.
func (r *Registry) Guild() snowflake.ID { return r.guild }

// Groups returns the groups in the order they were added.
func (r *Registry) Groups() []*Group {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.groups)
}

// Group returns the group named name.
func (r *Registry) Group(name string) (*Group, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, g := range r.groups {
		if g.name == name {
			return g, true
		}
	}
	return nil, false
}

// Stored reports whether the group named name has a row for the registry's guild, reading the
// database only: the group need not be added. The bot asks before registering, so a start
// whose seeds are invalid stores nothing.
func (r *Registry) Stored(ctx context.Context, name string) (bool, error) {
	_, ok, err := readRow(ctx, r.pool, r.guild, name)
	return ok, err
}

// Since is when the setting key of the group name took the value it has now, by the group's
// history; zero without one.
func (r *Registry) Since(ctx context.Context, name, key string) (time.Time, error) {
	return settingSince(ctx, r.pool, r.guild, name, key)
}

// HistoryFilter picks revisions of every group, newest first. Zero fields don't filter.
type HistoryFilter struct {
	Group    string       // one group's
	Except   []string     // but not these groups'
	Actor    snowflake.ID // one member's
	From, To *time.Time   // saved at From or later, before To
	Before   *Position    // older than this row
	Limit    int          // 1 to 1000
}

// Position is a revision's place in the history of every group: by time, then group, then version.
type Position struct {
	At      time.Time
	Group   string
	Version int64
}

// GroupChange is one revision of a group, as History lists them.
type GroupChange struct {
	Group string // its name, a group no longer added included
	Change
	// Unreadable: its document or the one it replaced isn't a JSON object; both are nil.
	Unreadable bool
}

// History reads the groups' revisions from the audit table (db.Read), newest first, each with the
// document it replaced.
func (r *Registry) History(ctx context.Context, f HistoryFilter) ([]GroupChange, error) {
	if f.Limit < 1 || f.Limit > maxHistory {
		return nil, fmt.Errorf("settings history: limit %d, want 1 to %d", f.Limit, maxHistory)
	}
	var out []GroupChange
	err := db.Read(ctx, r.pool, func(q db.DBTX) error {
		var readErr error
		out, readErr = listRevisions(ctx, q, r.guild, f)
		return readErr
	})
	if err != nil {
		return nil, fmt.Errorf("settings history: %w", err)
	}
	return out, nil
}

func (r *Registry) add(g *Group) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, other := range r.groups {
		if other.name == g.name {
			return fmt.Errorf("settings group %q added twice", g.name)
		}
	}
	r.groups = append(r.groups, g)
	return nil
}

// maxLoggedKeys bounds the keys one log record lists.
const maxLoggedKeys = 20

// logDropped warns of the keys a decode of group's document dropped from its records (one log
// record per decode, at most maxLoggedKeys of them listed, with their count).
func (r *Registry) logDropped(ctx context.Context, group string, dropped []string) {
	if len(dropped) == 0 {
		return
	}
	r.log.WarnContext(ctx, "unknown record keys dropped", slog.String("group", group),
		slog.Any("keys", dropped[:min(len(dropped), maxLoggedKeys)]), slog.Int("count", len(dropped)))
}

// Describe adds a spec without touching the database: the CLI's way in. The group has no
// snapshot; use Load and Write.
func Describe[T core.Settings](r *Registry, s Spec[T]) (*Group, error) {
	g, _, err := newGroup(r, s)
	if err != nil {
		return nil, err
	}
	if err := r.add(g); err != nil {
		return nil, err
	}
	return g, nil
}

// Read decodes s's stored document without seeding, registering or installing it: a CLI's typed
// read. A missing row is the defaults. problems are the document's decode and Validate problems;
// with any, v isn't usable.
func Read[T core.Settings](ctx context.Context, r *Registry, s Spec[T]) (v T, problems []core.FieldError, err error) {
	if cerr := CheckSpec(s, r.english); cerr != nil {
		return v, nil, cerr
	}
	cur, ok, err := readRow(ctx, r.pool, r.guild, s.Name)
	if err != nil || !ok {
		return s.Default(), nil, err
	}
	v, _, _, _, problems = loadAs(s, cur.values, true)
	return v, problems, nil
}

// Registered is what Register found besides the live value.
type Registered struct {
	// Problems are the stored document's decode and Validate problems; with any, the live
	// value is nil and the group stays editable (Set) for the next start.
	Problems []core.FieldError
	// Seeded: the group had no row and was seeded now.
	Seeded bool
	// Differs lists the keys (spec order) whose value from seed differs from the stored one,
	// when the row existed already and so seed was ignored: the database wins. The seed's
	// value may be a default; the caller warns only for keys its environment set.
	Differs []string
	// SeedErr is seed's error when the row existed already: nothing needed seeding, so it was
	// not fatal and Differs is empty.
	SeedErr error
}

// Register adds the spec as a group the bot runs on: it loads the group's row, first seeding a
// missing one from seed (nil: the defaults) as version 1 with its audit row. When the stored
// document decodes and validates, live holds it (a stale value, Opts.StaleAsDefault, as its
// default, logged); otherwise live is nil and rep.Problems says why. err is for the database, a
// bad spec (CheckSpec, a message missing from the registry's English included), a name added
// twice, or a seed that fails or doesn't validate when the row is missing (a ValidationError).
func Register[T core.Settings](ctx context.Context, r *Registry, s Spec[T], seed func() (T, error)) (
	live *Live[T], rep Registered, err error,
) {
	g, impl, err := newGroup(r, s)
	if err != nil {
		return nil, Registered{}, err
	}
	cur, ok, err := readRow(ctx, r.pool, r.guild, s.Name)
	if err != nil {
		return nil, Registered{}, err
	}
	switch {
	case !ok:
		var v T
		cur, v, rep.Seeded, err = seedGroup(ctx, r, s, seed)
		if err != nil {
			return nil, Registered{}, err
		}
		if !rep.Seeded && seed != nil {
			// Another process seeded it first, so this seed lost to the stored row too.
			if rep.Differs, err = differs(s, cur.values, v); err != nil {
				return nil, Registered{}, err
			}
		}
	case seed != nil:
		v, serr := seed()
		if serr != nil {
			rep.SeedErr = fmt.Errorf("seed settings group %s: %w", s.Name, serr)
			break
		}
		if rep.Differs, err = differs(s, cur.values, v); err != nil {
			return nil, Registered{}, err
		}
	}
	v, unknown, dropped, stale, problems := loadAs(s, cur.values, true)
	if len(unknown) > 0 {
		r.log.WarnContext(ctx, "unknown settings keys ignored", slog.String("group", s.Name), slog.Any("keys", unknown))
	}
	for _, p := range stale {
		key := core.SettingKey(p.Field())
		r.log.WarnContext(ctx, "stored setting no longer a choice, read as its default", slog.String("group", s.Name),
			slog.String("key", key), slog.String("value", string(cur.values[key])))
	}
	r.logDropped(ctx, s.Name, dropped)
	rep.Problems = problems
	if len(problems) == 0 {
		live = newLive(v)
		impl.live = live
	}
	g.registered = true
	doc := g.docOf(cur, problems)
	doc.Dropped = dropped
	g.snap.Store(&doc)
	if err := r.add(g); err != nil {
		return nil, Registered{}, err
	}
	return live, rep, nil
}

// seedGroup writes version 1 of a group from seed (nil: the defaults) and returns the row and
// the seed's value. If another process seeded it first, the row is that one and seeded false.
// A seed that doesn't decode back from its document or doesn't validate is a ValidationError,
// so a value only the decoder refuses (too long, blank, not a choice) is never stored.
func seedGroup[T core.Settings](ctx context.Context, r *Registry, s Spec[T], seed func() (T, error)) (
	cur row, v T, seeded bool, err error,
) {
	v = s.Default()
	if seed != nil {
		if v, err = seed(); err != nil {
			return row{}, v, false, fmt.Errorf("seed settings group %s: %w", s.Name, err)
		}
	}
	values, err := encode(s, v)
	if err != nil {
		return row{}, v, false, err
	}
	if _, _, _, problems := load(s, values); len(problems) > 0 {
		return row{}, v, false, fmt.Errorf("seed settings group %s: %w", s.Name, ValidationError{Fields: problems})
	}
	err = db.InTx(ctx, r.pool, func(tx pgx.Tx) error {
		cur, seeded, err = seedRow(ctx, tx, r.guild, s.Name, values)
		if err != nil || !seeded {
			return err
		}
		return insertAudit(ctx, tx, r.guild, s.Name, cur, ViaSeed)
	})
	if err != nil {
		return row{}, v, false, fmt.Errorf("seed settings group %s: %w", s.Name, err)
	}
	if seeded {
		r.log.InfoContext(ctx, "seeded settings group", slog.String("group", s.Name))
		return cur, v, true, nil
	}
	cur, ok, err := readRow(ctx, r.pool, r.guild, s.Name)
	if err != nil {
		return row{}, v, false, err
	}
	if !ok {
		return row{}, v, false, fmt.Errorf("seed settings group %s: row gone after a concurrent seed", s.Name)
	}
	return cur, v, false, nil
}

// differs lists the keys, in spec order, where seed's value isn't the stored one. Both sides
// are compared encoded, so equal values written differently ("60m", "1h0m0s", "1h") match; a key
// absent from the document stands for its default, and one that doesn't decode differs.
func differs[T core.Settings](s Spec[T], stored map[string]json.RawMessage, seed T) ([]string, error) {
	cur, _, _, problems := decode(s, stored) // a stale value is a problem, so it differs
	broken := make(map[string]bool, len(problems))
	for _, p := range problems {
		broken[core.SettingKey(p.Field())] = true
	}
	have, err := encode(s, cur)
	if err != nil {
		return nil, err
	}
	want, err := encode(s, seed)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range s.Fields {
		key := f.Info().Key
		if broken[key] || !bytes.Equal(have[key], want[key]) {
			out = append(out, key)
		}
	}
	return out, nil
}

// Decode reads doc (a group's values, as Doc.Values holds them) as s's type: an absent key keeps
// its default, a stale value reads as its default. problems are the document's decode and
// Validate problems; with any, v isn't usable. An editor that owns a group's meaning (the Access
// page for access) reads the snapshot with it.
func Decode[T core.Settings](s Spec[T], doc map[string]json.RawMessage) (v T, problems []core.FieldError) {
	v, _, _, _, problems = loadAs(s, doc, true)
	return v, problems
}

// Encode writes every field of v as s's document, each in its canonical form: the values a Patch
// sets.
func Encode[T core.Settings](s Spec[T], v T) (map[string]json.RawMessage, error) {
	return encode(s, v)
}
