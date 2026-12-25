package tags

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// What a change of a tag keeps and refuses, seen from the commands, the dashboard and the import.

// TestEditsAtOnce: of several saves made on one version of a tag, one is stored and the others are
// told that it changed. The test holds the tag lock until all of them wait for it, so they meet
// however short a save is.
func TestEditsAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create("cf", "first")
	opened, _ := e.tag(id)
	var (
		wg    sync.WaitGroup
		saved atomic.Pointer[string]
		stale atomic.Int32
	)
	tx, err := e.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if err = lockState(t.Context(), tx, discordtest.GuildID); err != nil {
		t.Fatal(err)
	}
	const n = 6
	for i := range n {
		text := "text " + string(rune('a'+i))
		wg.Go(func() {
			rec := e.serve(http.MethodPatch, PathTag, idVar(id), "", EditTag{BaseUpdatedAt: opened.UpdatedAt, Content: text}, staffID)
			switch rec.Code {
			case http.StatusOK:
				if saved.Swap(&text) != nil {
					t.Error("two saves on one version")
				}
			case http.StatusConflict:
				stale.Add(1)
				if !strings.Contains(rec.Body.String(), `"`+webapi.CodeConflict+`"`) {
					t.Errorf("refused with %s", rec.Body)
				}
			default:
				t.Errorf("status %d: %s", rec.Code, rec.Body)
			}
		})
	}
	waitBlocked(t, e.pool, tx.Conn().PgConn().PID(), n)
	if err = tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	got, _ := e.tag(id)
	if s := saved.Load(); s == nil || got.Content != *s || stale.Load() != n-1 {
		t.Errorf("stored %q, saved %v, %d stale", got.Content, s, stale.Load())
	}
	if hit, _ := e.m.index.get().lookup("cf"); hit.content != got.Content {
		t.Errorf("the commands have %q, stored is %q", hit.content, got.Content)
	}
}

// waitBlocked waits until n connections wait for a lock of backend pid's, or behind one that does.
func waitBlocked(t *testing.T, pool *pgxpool.Pool, pid uint32, n int) {
	t.Helper()
	const q = `
		WITH RECURSIVE held AS (
			SELECT $1::int AS pid
			UNION
			SELECT a.pid FROM held JOIN pg_stat_activity a ON a.wait_event_type = 'Lock' AND held.pid = ANY (pg_blocking_pids(a.pid)))
		SELECT count(*) - 1 FROM held`
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
		var got int
		if err := pool.QueryRow(t.Context(), q, int64(pid)).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got == n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d connections wait, want %d", got, n)
		}
	}
}

// TestOneNameAtOnce: of several tags and aliases that take one name at the same time, in any case,
// one gets it.
func TestOneNameAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	other := e.create("other", "x")
	var (
		wg  sync.WaitGroup
		got atomic.Int32
	)
	for i, name := range []string{"race", "RACE", "Race", "race", "RACE", "Race"} {
		wg.Go(func() {
			pattern, vars, body := PathTags, map[string]string(nil), any(CreateTag{Name: name, Content: "x"})
			if i%2 == 1 {
				pattern, vars, body = PathAliases, idVar(other), AddAlias{Alias: name}
			}
			rec := e.serve(http.MethodPost, pattern, vars, "", body, staffID)
			if rec.Code == http.StatusOK {
				got.Add(1)
			} else if m := decode[webapi.Envelope](t, rec, rec.Code).Error.Message; m != english(msgNameTaken(core.Quoted(name))) {
				t.Errorf("%s: status %d: %s", name, rec.Code, m)
			}
		})
	}
	wg.Wait()
	var names int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM tag_names WHERE lower(name) = 'race'`).Scan(&names); err != nil {
		t.Fatal(err)
	}
	if names != 1 || got.Load() != 1 {
		t.Errorf("%d names stored, %d answered as made", names, got.Load())
	}
}

// TestChangesKeepTheRest: uses and aliases move no version, so an editor opened before them still
// saves; an edit and a replacing import keep a tag's names, owner, uses and creation. The import does
// move it.
func TestChangesKeepTheRest(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	id := e.create("Guide", "old", "howto")
	was, _ := e.tag(id)
	open := func() string {
		t.Helper()
		mc, ok := only(t, e.sub("edit", modID, opt(optName, "HOWTO", false))).Data.(discord.ModalCreate)
		if !ok {
			t.Fatal("no modal")
		}
		return mc.CustomID
	}
	first := open()
	only(t, e.tagCmd("guide", memberID, permsSend, chanA))
	decode[Tag](t, e.serve(http.MethodPost, PathAliases, idVar(id), "", AddAlias{Alias: "help"}, staffID), http.StatusOK)
	if got := private(t, e.modal(first, modID, [2]string{inputBody, "new"})); got != english(msgUpdated(core.Quoted("Guide"))) {
		t.Fatalf("edit after a use and an alias: %q", got)
	}
	check := func(what, content string, by *snowflake.ID) {
		t.Helper()
		got, _ := e.tag(id)
		if got.Name != "Guide" || strings.Join(got.Aliases, " ") != "help howto" || got.Uses != 1 || got.OwnerID != staffID ||
			!got.CreatedAt.Equal(was.CreatedAt) || got.Content != content {
			t.Errorf("after %s: %+v", what, got)
		}
		if (got.UpdatedBy == nil) != (by == nil) || by != nil && *got.UpdatedBy != *by {
			t.Errorf("after %s: last editor %v", what, got.UpdatedBy)
		}
	}
	editor := modID
	check("the edit", "new", &editor)

	second := open()
	f := &File{Tags: []FileTag{{Name: "guide", Content: "imported", OwnerID: ownerID, Uses: 99}}}
	if rep, err := Import(t.Context(), e.pool, discordtest.GuildID, f, ImportOptions{Replace: true}); err != nil || rep.Count(ActReplaced) != 1 {
		t.Fatalf("import %+v, %v", rep, err)
	}
	check("the import", "imported", nil)
	if got := private(t, e.modal(second, modID, [2]string{inputBody, "late"})); got != english(msgEditStale()) {
		t.Errorf("edit opened before the import: %q", got)
	}
}

// TestFirstRefusal: a tag wrong in several places is refused for its name first, then its embed,
// its text and its roles, wherever it comes from.
func TestFirstRefusal(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	everyone := []snowflake.ID{discordtest.GuildID}
	long, bad := strings.Repeat("x", MaxContent+1), &Embed{Title: "t", Color: -1}
	for _, tt := range []struct {
		name string
		in   CreateTag
		want string
	}{
		{"name", CreateTag{Name: "a b", Content: long, Embed: bad, AllowedRoles: everyone}, english(msgNameChars())},
		{"embed", CreateTag{Name: "new", Content: long, Embed: bad, AllowedRoles: everyone}, "Embed color invalid."},
		{"text", CreateTag{Name: "new", Content: long, AllowedRoles: everyone}, english(msgContentLong(MaxContent))},
		{"roles", CreateTag{Name: "new", Content: "x", AllowedRoles: everyone}, english(msgRolesEveryone())},
	} {
		rec := e.serve(http.MethodPost, PathTags, nil, "", tt.in, staffID)
		if got := decode[webapi.Envelope](t, rec, rec.Code).Error.Message; got != tt.want {
			t.Errorf("dashboard, %s: %q, want %q", tt.name, got, tt.want)
		}
		f := &File{Tags: []FileTag{{Name: tt.in.Name, Content: tt.in.Content, Embed: tt.in.Embed, AllowedRoles: tt.in.AllowedRoles, OwnerID: staffID}}}
		rep, err := Import(t.Context(), e.pool, discordtest.GuildID, f, ImportOptions{})
		if err != nil || len(rep.Lines) != 1 || rep.Lines[0].Action != ActSkipped || rep.Lines[0].Detail != tt.want {
			t.Errorf("import, %s: %+v, %v", tt.name, rep.Lines, err)
		}
	}
	if got := private(t, e.modal("/tags/create", staffID, [2]string{inputName, "a b"}, [2]string{inputBody, long})); got != english(msgNameChars()) {
		t.Errorf("modal: %q", got)
	}
	if n := e.version(); n != 0 {
		t.Errorf("version %d after refusals only", n)
	}
}
