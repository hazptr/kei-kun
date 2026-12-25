package tags

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// bulk stores n tags named bulk<id> straight in the database, then reloads the index.
func (e *env) bulk(n int) {
	e.t.Helper()
	_, err := e.pool.Exec(e.t.Context(), `
		WITH t AS (INSERT INTO tags (guild_id, content, owner_id) SELECT $1, 'b', $3 FROM generate_series(1, $2) RETURNING id)
		INSERT INTO tag_names (guild_id, name, tag_id, is_primary) SELECT $1, 'bulk' || id, id, true FROM t`,
		int64(discordtest.GuildID), n, int64(ownerID))
	if err != nil {
		e.t.Fatal(err)
	}
}

// wantRefusal fails unless err refuses a change with want.
func wantRefusal(t *testing.T, what string, err error, want core.Msg) {
	t.Helper()
	if got, ok := refusal(err); !ok || english(got) != english(want) {
		t.Errorf("%s = %v, want %q", what, err, english(want))
	}
}

func TestCreate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	before := e.version()
	out := e.must(e.m.create(ctx, e.actor(modID), "  Rules ", Body{Content: "Be nice.\n\n"}, Options{}))
	if out.Name != "Rules" || out.ID == 0 {
		t.Fatalf("create = %+v", out)
	}
	got, ok := e.tag(out.ID)
	if !ok || got.Name != "Rules" || got.Content != "Be nice." || got.OwnerID != modID || got.UpdatedBy != nil ||
		got.Uses != 0 || got.Review || len(got.Aliases) != 0 {
		t.Errorf("stored %+v", got)
	}
	if e.version() != before+1 {
		t.Errorf("version %d, want %d", e.version(), before+1)
	}
	if _, ok := e.m.index.get().lookup("rules"); ok {
		t.Error("create reloaded the index: the caller answers first, then reloads")
	}
	e.m.Reload(ctx)
	if hit, ok := e.m.index.get().lookup("rules"); !ok || hit.id != out.ID {
		t.Error("index not reloaded after create")
	}
	// Any case of a taken name is taken, and an alias's too.
	e.create("cf", "Cloudflare", "cloudflare")
	v := e.version()
	for _, name := range []string{"RULES", "Cloudflare", "CF"} {
		_, err := e.m.create(ctx, e.actor(staffID), name, Body{Content: "x"}, Options{})
		wantRefusal(t, "create "+name, err, msgNameTaken(core.Quoted(name)))
	}
	for name, want := range map[string]core.Msg{
		" ":                            msgNameEmpty(),
		"two words":                    msgNameChars(),
		strings.Repeat("n", MaxName+1): msgNameLong(MaxName),
		".":                            msgNameDots(),
		"..":                           msgNameDots(),
		"nul\x00":                      msgNameChars(),
	} {
		_, err := e.m.create(ctx, e.actor(staffID), name, Body{Content: "x"}, Options{})
		wantRefusal(t, "create "+name, err, want)
	}
	_, err := e.m.create(ctx, e.actor(staffID), "new", Body{Content: " \n"}, Options{})
	wantRefusal(t, "create blank", err, msgContentEmpty())
	_, err = e.m.create(ctx, e.actor(staffID), "new", Body{Content: strings.Repeat("x", MaxContent+1)}, Options{})
	wantRefusal(t, "create long", err, msgContentLong(MaxContent))
	e.m.Reload(ctx)
	if e.version() != v || e.m.index.get().tags != 2 {
		t.Errorf("a refused create wrote: version %d → %d, %d tags", v, e.version(), e.m.index.get().tags)
	}
}

func TestEditAndDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	id := e.create("cf", "old", "cloudflare")
	if _, err := e.pool.Exec(ctx, `UPDATE tags SET review = true WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	opened, _ := e.tag(id)
	out := e.must(e.m.edit(ctx, e.actor(modID), id, Body{Content: "new {user}  \n"}, Options{}, opened.UpdatedAt))
	if out.Name != "cf" || out.ID != id {
		t.Fatalf("edit = %+v", out)
	}
	e.m.Reload(ctx)
	got, _ := e.tag(id)
	if got.Content != "new {user}" || got.Review || got.UpdatedBy == nil || *got.UpdatedBy != modID || got.OwnerID != staffID {
		t.Errorf("edited %+v", got)
	}
	if hit, _ := e.m.index.get().lookup("cloudflare"); hit.content != "new {user}" {
		t.Errorf("index body %q", hit.content)
	}
	_, err := e.m.edit(ctx, e.actor(staffID), id, Body{Content: ""}, Options{}, got.UpdatedAt)
	wantRefusal(t, "edit blank", err, msgContentEmpty())

	if out := e.must(e.m.remove(ctx, e.actor(staffID), id)); out.Name != "cf" {
		t.Fatalf("remove = %+v", out)
	}
	e.m.Reload(ctx)
	if _, ok := e.tag(id); ok {
		t.Error("tag still stored")
	}
	for _, n := range []string{"cf", "cloudflare"} {
		if _, ok := e.m.index.get().lookup(n); ok {
			t.Errorf("%s still indexed", n)
		}
	}
	_, err = e.m.edit(ctx, e.actor(staffID), id, Body{Content: "late"}, Options{}, got.UpdatedAt)
	wantRefusal(t, "edit after the delete", err, msgGone())
	_, err = e.m.remove(ctx, e.actor(staffID), id)
	wantRefusal(t, "remove after the delete", err, msgGone())
	_, err = e.m.alias(ctx, e.actor(staffID), id, "x")
	wantRefusal(t, "alias after the delete", err, msgGone())
	_, err = e.m.unalias(ctx, e.actor(staffID), id, "cloudflare")
	wantRefusal(t, "unalias after the delete", err, msgGone())
	// The freed names can be used again.
	e.create("CloudFlare", "again")
}

func TestAliases(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	cf := e.create("cf", "Cloudflare")
	rules := e.create("rules", "Rules", "r")
	staff := e.actor(staffID)
	if out := e.must(e.m.alias(ctx, staff, cf, " CloudFlare ")); out.Alias != "CloudFlare" || out.Name != "cf" {
		t.Fatalf("alias = %+v", out)
	}
	e.m.Reload(ctx)
	if hit, ok := e.m.index.get().lookup("cloudflare"); !ok || hit.id != cf {
		t.Error("alias not indexed")
	}
	for alias, want := range map[string]core.Msg{
		"R":          msgNameTaken(core.Quoted("R")),
		"RULES":      msgNameTaken(core.Quoted("RULES")),
		"cloudflare": msgNameTaken(core.Quoted("cloudflare")),
		"a b":        msgNameChars(),
	} {
		_, err := e.m.alias(ctx, staff, cf, alias)
		wantRefusal(t, "alias "+alias, err, want)
	}

	// Unalias: only an alias of that tag, matched in any case; never the primary name.
	for _, alias := range []string{"cf", "r", "zz"} {
		_, err := e.m.unalias(ctx, staff, cf, alias)
		wantRefusal(t, "unalias "+alias, err, msgNotAlias(core.Quoted(alias)))
	}
	if out := e.must(e.m.unalias(ctx, staff, cf, "CLOUDFLARE")); out.Alias != "CloudFlare" {
		t.Fatalf("unalias = %+v", out)
	}
	e.m.Reload(ctx)
	if _, ok := e.m.index.get().lookup("cloudflare"); ok {
		t.Error("removed alias still indexed")
	}
	if got, _ := e.tag(rules); !slices.Equal(got.Aliases, []string{"r"}) {
		t.Errorf("rules aliases %q", got.Aliases)
	}
	for i := range MaxAliases {
		e.must(e.m.alias(ctx, staff, cf, "a"+string(rune('a'+i))))
	}
	_, err := e.m.alias(ctx, staff, cf, "over")
	wantRefusal(t, "alias at the cap", err, msgAliasesFull(MaxAliases))
}

func TestTagsFullUnderConcurrentCreates(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	e.bulk(MaxTags - 2)
	var (
		wg   sync.WaitGroup
		made atomic.Int32
		full atomic.Int32
	)
	const n = 6
	for i := range n {
		wg.Go(func() {
			_, err := e.m.create(ctx, e.actor(staffID), "race"+string(rune('a'+i)), Body{Content: "x"}, Options{})
			switch msg, ok := refusal(err); {
			case err == nil:
				made.Add(1)
			case ok && msg.ID == msgTagsFull(MaxTags).ID:
				full.Add(1)
			default:
				t.Errorf("create %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	if made.Load() != 2 || full.Load() != n-2 {
		t.Errorf("%d created, %d refused full", made.Load(), full.Load())
	}
	var count int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM tags WHERE guild_id = $1`, int64(discordtest.GuildID)).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != MaxTags {
		t.Errorf("%d tags stored", count)
	}
}

func TestEditRefusesAStaleSave(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	id := e.create("cf", "first")
	opened, _ := e.tag(id)
	e.must(e.m.edit(ctx, e.actor(modID), id, Body{Content: "other"}, Options{}, opened.UpdatedAt))
	for what, base := range map[string]time.Time{"edit after another save": opened.UpdatedAt, "edit without a base": {}} {
		_, err := e.m.edit(ctx, e.actor(staffID), id, Body{Content: "third"}, Options{}, base)
		wantRefusal(t, what, err, msgEditStale())
	}
	if got, _ := e.tag(id); got.Content != "other" {
		t.Errorf("stored %q", got.Content)
	}
}
