package tags

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// rowsOf is stored rows as allTags gives them, folded with strings.ToLower (agreeing with SQL's
// lower() for these names).
func rowsOf(tags ...[]string) []stored {
	out := make([]stored, len(tags))
	for i, names := range tags {
		out[i] = stored{ID: int64(i + 1), Name: names[0], Aliases: names[1:], Content: "body " + names[0]}
		for _, n := range names {
			out[i].Folds = append(out[i].Folds, strings.ToLower(n))
		}
	}
	return out
}

func TestSnapshotLookupAndMatch(t *testing.T) {
	t.Parallel()
	s := build(3, rowsOf([]string{"Rules", "r", "rulez"}, []string{"cf", "cloudflare"}, []string{"ua"}, []string{"Extensions", "ext"}))
	if s.tags != 4 || s.version != 3 {
		t.Fatalf("snapshot %d tags, version %d", s.tags, s.version)
	}
	for typed, want := range map[string]string{"rules": "Rules", "RULEZ": "Rules", "R": "Rules", "CloudFlare": "cf", "ua": "ua"} {
		e, ok := s.lookup(typed)
		if !ok || e.name != want || e.content != "body "+want {
			t.Errorf("lookup(%q) = %+v, %v; want %q", typed, e, ok, want)
		}
	}
	if _, ok := s.lookup("nope"); ok {
		t.Error("lookup(nope) found a tag")
	}
	primaries := make([]string, len(s.primaries))
	for i, e := range s.primaries {
		primaries[i] = e.name
	}
	if want := []string{"cf", "Extensions", "Rules", "ua"}; !reflect.DeepEqual(primaries, want) {
		t.Errorf("primaries = %q, want %q", primaries, want)
	}
	for _, c := range []struct {
		typed string
		limit int
		want  []string
	}{
		{"", 25, []string{"cf", "cloudflare", "ext", "Extensions", "r", "Rules", "rulez", "ua"}},
		{"", 2, []string{"cf", "cloudflare"}},
		{"ru", 25, []string{"Rules", "rulez"}},
		{"  RU ", 25, []string{"Rules", "rulez"}},
		{"u", 25, []string{"ua", "cloudflare", "Rules", "rulez"}}, // prefix matches first, then the rest
		{"u", 2, []string{"ua", "cloudflare"}},
		{"flare", 25, []string{"cloudflare"}},
		{"zz", 25, []string{}},
	} {
		if got := s.match(c.typed, c.limit, nil); !reflect.DeepEqual(got, c.want) {
			t.Errorf("match(%q, %d) = %q, want %q", c.typed, c.limit, got, c.want)
		}
	}
	var none *snapshot
	if _, ok := none.lookup("cf"); ok || none.match("", 5, nil) != nil {
		t.Error("an unloaded index answered")
	}
}

// TestSnapshotSortsRoles: the index holds a tag's allowed roles ascending whatever order they
// were stored in, so user.may's binary search finds each.
func TestSnapshotSortsRoles(t *testing.T) {
	t.Parallel()
	rows := rowsOf([]string{"cf"})
	rows[0].AllowedRoles = []snowflake.ID{modRole, staffRole, mgrRole}
	e, _ := build(1, rows).lookup("cf")
	if want := []snowflake.ID{staffRole, mgrRole, modRole}; !reflect.DeepEqual(e.roles, want) {
		t.Errorf("roles %v, want %v", e.roles, want)
	}
	if !(&user{member: &discord.Member{RoleIDs: []snowflake.ID{staffRole}}}).may(e) {
		t.Error("the lowest role doesn't open the tag")
	}
}

func TestIndexLoad(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOpts{noLoad: true})
	ctx := t.Context()
	if e.m.index.get() != nil {
		t.Fatal("loaded before load")
	}
	if stale, err := e.m.index.stale(ctx); err != nil || !stale {
		t.Fatalf("stale before load = %v, %v", stale, err)
	}
	e.load()
	if s := e.m.index.get(); s == nil || s.tags != 0 || s.version != 0 {
		t.Fatalf("empty server snapshot %+v", s)
	}
	id := e.create("Rules", "Be nice, {user}.", "r")
	s := e.m.index.get()
	if got, ok := s.lookup("R"); !ok || got.id != id || got.content != "Be nice, {user}." {
		t.Fatalf("after create lookup = %+v, %v", got, ok)
	}
	if s.version != e.version() {
		t.Errorf("index version %d, stored %d", s.version, e.version())
	}
	// A write by another process (the import) moves the version; the job's refresh catches it.
	if err := db.InTx(ctx, e.pool, func(q pgx.Tx) error { return bump(ctx, q, discordtest.GuildID) }); err != nil {
		t.Fatal(err)
	}
	if stale, err := e.m.index.stale(ctx); err != nil || !stale {
		t.Fatalf("stale after a bump = %v, %v", stale, err)
	}
	if err := e.m.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if e.m.index.get() == s || e.m.index.get().version != e.version() {
		t.Error("refresh kept the old snapshot")
	}
	cur := e.m.index.get()
	if err := e.m.refresh(ctx); err != nil || e.m.index.get() != cur {
		t.Errorf("refresh at the same version swapped the snapshot (%v)", err)
	}
}

// TestIndexConcurrentLoads runs loads, writes and lookups at once (under -race): every reader
// sees a whole snapshot, and the last load publishes the last version.
func TestIndexConcurrentLoads(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	var wg sync.WaitGroup
	staff := e.actor(staffID)
	for range 4 {
		wg.Go(func() {
			for range 5 {
				if err := e.m.index.load(ctx); err != nil {
					t.Error(err)
				}
				if s := e.m.index.get(); s != nil && len(s.byName) < s.tags {
					t.Errorf("snapshot %d tags, %d names", s.tags, len(s.byName))
				}
			}
		})
	}
	for i := range 6 {
		wg.Go(func() {
			p, refusal, err := e.m.PrepareCreate(ctx, staff, "tag"+string(rune('a'+i)), Body{Content: "body"}, Options{})
			if err == nil && !refused(refusal) {
				_, refusal, err = p.Run(ctx)
			}
			if err != nil || refused(refusal) {
				t.Errorf("create %d: %v %q", i, err, refusal.English())
			}
		})
	}
	wg.Wait()
	if err := e.m.index.load(ctx); err != nil {
		t.Fatal(err)
	}
	if s := e.m.index.get(); s.tags != 6 || s.version != e.version() {
		t.Errorf("final snapshot %d tags at %d, stored %d", s.tags, s.version, e.version())
	}
}

func TestIndexLoadFailure(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	x := newIndex(discordtest.GuildID, func(context.Context, func(db.DBTX) error) error { return boom })
	if err := x.load(t.Context()); !errors.Is(err, boom) || x.get() != nil {
		t.Errorf("load = %v, snapshot %v", err, x.get())
	}
	if stale, err := x.stale(t.Context()); err != nil || !stale {
		t.Errorf("stale unloaded = %v, %v", stale, err)
	}
	x.cur.Store(build(1, nil))
	if _, err := x.stale(t.Context()); !errors.Is(err, boom) {
		t.Errorf("stale = %v", err)
	}
}
