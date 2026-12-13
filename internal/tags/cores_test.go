package tags

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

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

// wantRefusal fails unless a Prepare or Run refused with want and no error.
func wantRefusal(t *testing.T, what string, got core.Msg, err error, want core.Msg) {
	t.Helper()
	if err != nil || got.ID != want.ID {
		t.Errorf("%s = %q (%v), want %q", what, got.ID, err, want.ID)
	}
}

func TestCreate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	before := e.version()
	p, refusal, err := e.m.PrepareCreate(ctx, e.actor(modID), "  Rules ", "Be nice.\n\n")
	if err != nil || refused(refusal) {
		t.Fatalf("PrepareCreate = %v %q", err, refusal.English())
	}
	out, refusal, err := p.Run(ctx)
	if err != nil || refused(refusal) || out.Name != "Rules" || out.ID == 0 {
		t.Fatalf("Run = %+v, %v %q", out, err, refusal.English())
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
		t.Error("Run reloaded the index: the caller answers first, then reloads")
	}
	e.m.Reload(ctx)
	if hit, ok := e.m.index.get().lookup("rules"); !ok || hit.id != out.ID {
		t.Error("index not reloaded after create")
	}
	// Any case of a taken name is taken, and an alias's too.
	e.create("cf", "Cloudflare", "cloudflare")
	for _, name := range []string{"RULES", "Cloudflare", "CF"} {
		_, msg, gotErr := e.m.PrepareCreate(ctx, e.actor(staffID), name, "x")
		wantRefusal(t, "PrepareCreate "+name, msg, gotErr, msgNameTaken(core.Quoted(name)))
	}
	for name, want := range map[string]core.Msg{
		" ":                            msgNameEmpty(),
		"two words":                    msgNameChars(),
		strings.Repeat("n", MaxName+1): msgNameLong(MaxName),
		".":                            msgNameDots(),
		"..":                           msgNameDots(),
		"nul\x00":                      msgNameChars(),
	} {
		_, msg, gotErr := e.m.PrepareCreate(ctx, e.actor(staffID), name, "x")
		wantRefusal(t, "PrepareCreate "+name, msg, gotErr, want)
	}
	_, refusal, err = e.m.PrepareCreate(ctx, e.actor(staffID), "new", " \n")
	wantRefusal(t, "PrepareCreate blank", refusal, err, msgContentEmpty())
	_, refusal, err = e.m.PrepareCreate(ctx, e.actor(staffID), "new", strings.Repeat("x", MaxContent+1))
	wantRefusal(t, "PrepareCreate long", refusal, err, msgContentLong(MaxContent))
}

func TestCreateRacesAName(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	first, refusal, err := e.m.PrepareCreate(ctx, e.actor(staffID), "cf", "one")
	if err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	second, refusal, err := e.m.PrepareCreate(ctx, e.actor(staffID), "CF", "two")
	if err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	if _, msg, gotErr := first.Run(ctx); gotErr != nil || refused(msg) {
		t.Fatal(gotErr, msg.English())
	}
	v := e.version()
	_, refusal, err = second.Run(ctx)
	wantRefusal(t, "second Run", refusal, err, msgNameTaken(core.Quoted("CF")))
	e.m.Reload(ctx)
	if e.version() != v || e.m.index.get().tags != 1 {
		t.Errorf("the refused create wrote: version %d → %d, %d tags", v, e.version(), e.m.index.get().tags)
	}
}

func TestTagsFull(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	e.bulk(MaxTags - 1)
	p, refusal, err := e.m.PrepareCreate(ctx, e.actor(staffID), "last", "x")
	if err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	late, refusal, err := e.m.PrepareCreate(ctx, e.actor(staffID), "later", "x")
	if err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	if _, msg, gotErr := p.Run(ctx); gotErr != nil || refused(msg) {
		t.Fatal(gotErr, msg.English())
	}
	_, refusal, err = e.m.PrepareCreate(ctx, e.actor(staffID), "over", "x")
	wantRefusal(t, "PrepareCreate at the cap", refusal, err, msgTagsFull(MaxTags))
	// Prepared before the cap was reached: Run's own count, under the lock, refuses it.
	_, refusal, err = late.Run(ctx)
	wantRefusal(t, "Run past the cap", refusal, err, msgTagsFull(MaxTags))
	e.m.Reload(ctx)
	if e.m.index.get().tags != MaxTags {
		t.Errorf("%d tags indexed", e.m.index.get().tags)
	}
}

func TestManagerRule(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	may := func(user snowflake.ID) bool {
		a := e.actor(user)
		return e.m.mayManage(&a)
	}
	check := func(when string, want map[snowflake.ID]bool) {
		t.Helper()
		for user, w := range want {
			if got := may(user); got != w {
				t.Errorf("%s: mayManage(%d) = %v, want %v", when, user, got, w)
			}
		}
	}
	check("no manager roles", map[snowflake.ID]bool{ownerID: true, staffID: true, modID: true, managerID: false, memberID: false})
	e.set.change(func(s *Settings) { s.ManagerRoles = []snowflake.ID{mgrRole} })
	check("manager roles", map[snowflake.ID]bool{ownerID: true, staffID: true, modID: false, managerID: true, memberID: false})
	// Every change refuses a member who may not manage, before any read.
	id := e.create("cf", "x", "c")
	a := e.actor(memberID)
	_, refusal, err := e.m.PrepareCreate(ctx, a, "new", "x")
	wantRefusal(t, "PrepareCreate", refusal, err, msgNotManager())
	_, refusal, err = e.m.PrepareEdit(ctx, a, id, "y", time.Time{})
	wantRefusal(t, "PrepareEdit", refusal, err, msgNotManager())
	_, refusal, err = e.m.PrepareDelete(ctx, a, id)
	wantRefusal(t, "PrepareDelete", refusal, err, msgNotManager())
	_, refusal, err = e.m.PrepareAlias(ctx, a, id, "z")
	wantRefusal(t, "PrepareAlias", refusal, err, msgNotManager())
	_, refusal, err = e.m.PrepareUnalias(ctx, a, id, "c")
	wantRefusal(t, "PrepareUnalias", refusal, err, msgNotManager())
}

func TestEditAndDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	id := e.create("cf", "old", "cloudflare")
	if _, err := e.pool.Exec(ctx, `UPDATE tags SET review = true WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	p, refusal, err := e.m.PrepareEdit(ctx, e.actor(modID), id, "new {user}  \n", time.Time{})
	if err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	if out, msg, gotErr := p.Run(ctx); gotErr != nil || refused(msg) || out.Name != "cf" || out.ID != id {
		t.Fatalf("edit Run = %+v %v %q", out, gotErr, msg.English())
	}
	e.m.Reload(ctx)
	got, _ := e.tag(id)
	if got.Content != "new {user}" || got.Review || got.UpdatedBy == nil || *got.UpdatedBy != modID || got.OwnerID != staffID {
		t.Errorf("edited %+v", got)
	}
	if hit, _ := e.m.index.get().lookup("cloudflare"); hit.content != "new {user}" {
		t.Errorf("index body %q", hit.content)
	}
	_, refusal, err = e.m.PrepareEdit(ctx, e.actor(staffID), id, "", time.Time{})
	wantRefusal(t, "PrepareEdit blank", refusal, err, msgContentEmpty())

	del, refusal, err := e.m.PrepareDelete(ctx, e.actor(staffID), id)
	if err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	edit, refusal, err := e.m.PrepareEdit(ctx, e.actor(staffID), id, "late", time.Time{})
	if err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	if out, msg, gotErr := del.Run(ctx); gotErr != nil || refused(msg) || out.Name != "cf" {
		t.Fatalf("delete Run = %+v %v %q", out, gotErr, msg.English())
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
	// Prepared before the delete: gone at Run, and gone at Prepare now.
	_, refusal, err = edit.Run(ctx)
	wantRefusal(t, "edit after delete", refusal, err, msgGone())
	_, refusal, err = e.m.PrepareDelete(ctx, e.actor(staffID), id)
	wantRefusal(t, "PrepareDelete gone", refusal, err, msgGone())
	_, refusal, err = e.m.PrepareEdit(ctx, e.actor(staffID), id, "x", time.Time{})
	wantRefusal(t, "PrepareEdit gone", refusal, err, msgGone())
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
	p, refusal, err := e.m.PrepareAlias(ctx, staff, cf, " CloudFlare ")
	if err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	out, refusal, err := p.Run(ctx)
	if err != nil || refused(refusal) || out.Alias != "CloudFlare" || out.Name != "cf" {
		t.Fatalf("alias Run = %+v %v %q", out, err, refusal.English())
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
		_, msg, gotErr := e.m.PrepareAlias(ctx, staff, cf, alias)
		wantRefusal(t, "PrepareAlias "+alias, msg, gotErr, want)
	}
	_, refusal, err = e.m.PrepareAlias(ctx, staff, 999999, "x")
	wantRefusal(t, "PrepareAlias gone", refusal, err, msgGone())

	// Unalias: only an alias of that tag, matched in any case; never the primary name.
	for alias, want := range map[string]core.Msg{
		"cf": msgNotAlias(core.Quoted("cf")),
		"r":  msgNotAlias(core.Quoted("r")),
		"zz": msgNotAlias(core.Quoted("zz")),
	} {
		_, msg, gotErr := e.m.PrepareUnalias(ctx, staff, cf, alias)
		wantRefusal(t, "PrepareUnalias "+alias, msg, gotErr, want)
	}
	p, refusal, err = e.m.PrepareUnalias(ctx, staff, cf, "CLOUDFLARE")
	if err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	if out, msg, gotErr := p.Run(ctx); gotErr != nil || refused(msg) || out.Alias != "CloudFlare" {
		t.Fatalf("unalias Run = %+v %v %q", out, gotErr, msg.English())
	}
	e.m.Reload(ctx)
	if _, ok := e.m.index.get().lookup("cloudflare"); ok {
		t.Error("removed alias still indexed")
	}
	if got, _ := e.tag(rules); !slices.Equal(got.Aliases, []string{"r"}) {
		t.Errorf("rules aliases %q", got.Aliases)
	}
	// The alias cap, at Prepare and, for one prepared before it was reached, at Run.
	for i := range MaxAliases - 1 {
		e.aliasOK(cf, "a"+string(rune('a'+i)))
	}
	late, refusal, err := e.m.PrepareAlias(ctx, staff, cf, "late")
	if err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	e.aliasOK(cf, "last")
	_, refusal, err = e.m.PrepareAlias(ctx, staff, cf, "over")
	wantRefusal(t, "PrepareAlias at the cap", refusal, err, msgAliasesFull(MaxAliases))
	_, refusal, err = late.Run(ctx)
	wantRefusal(t, "alias Run past the cap", refusal, err, msgAliasesFull(MaxAliases))
	// An alias taken between Prepare and Run.
	p, _, _ = e.m.PrepareAlias(ctx, staff, rules, "race")
	e.create("RACE", "x")
	_, refusal, err = p.Run(ctx)
	wantRefusal(t, "alias Run after the name was taken", refusal, err, msgNameTaken(core.Quoted("race")))
}

func (e *env) aliasOK(id int64, alias string) {
	e.t.Helper()
	p, refusal, err := e.m.PrepareAlias(e.t.Context(), e.actor(staffID), id, alias)
	if err == nil && !refused(refusal) {
		_, refusal, err = p.Run(e.t.Context())
	}
	if err != nil || refused(refusal) {
		e.t.Fatalf("alias %s: %v %q", alias, err, refusal.English())
	}
}

func TestOpString(t *testing.T) {
	t.Parallel()
	if opCreate.String() != "create" || opUnalias.String() != "unalias" || op(99).String() != "unknown" {
		t.Error("op names")
	}
}

func TestTagsFullUnderConcurrentCreates(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	e.bulk(MaxTags - 2)
	const n = 6
	preps := make([]Prepared, n)
	for i := range preps {
		p, refusal, err := e.m.PrepareCreate(ctx, e.actor(staffID), "race"+string(rune('a'+i)), "x")
		if err != nil || refused(refusal) {
			t.Fatal(err, refusal.English())
		}
		preps[i] = p
	}
	var (
		wg   sync.WaitGroup
		made atomic.Int32
		full atomic.Int32
	)
	for i := range preps {
		wg.Go(func() {
			_, refusal, err := preps[i].Run(ctx)
			switch {
			case err != nil:
				t.Errorf("Run %d: %v", i, err)
			case refusal.ID == msgTagsFull(MaxTags).ID:
				full.Add(1)
			case refused(refusal):
				t.Errorf("Run %d refused %q", i, refusal.English())
			default:
				made.Add(1)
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
	// Opened with the current version: saved.
	p, refusal, err := e.m.PrepareEdit(ctx, e.actor(staffID), id, "second", opened.UpdatedAt)
	if err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	// Another save lands between this one's Prepare and Run.
	other, refusal, err := e.m.PrepareEdit(ctx, e.actor(modID), id, "other", opened.UpdatedAt)
	if err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	if _, msg, gotErr := other.Run(ctx); gotErr != nil || refused(msg) {
		t.Fatal(gotErr, msg.English())
	}
	_, refusal, err = p.Run(ctx)
	wantRefusal(t, "Run after another save", refusal, err, msgEditStale())
	_, refusal, err = e.m.PrepareEdit(ctx, e.actor(staffID), id, "third", opened.UpdatedAt)
	wantRefusal(t, "PrepareEdit stale", refusal, err, msgEditStale())
	if got, _ := e.tag(id); got.Content != "other" {
		t.Errorf("stored %q", got.Content)
	}
}
