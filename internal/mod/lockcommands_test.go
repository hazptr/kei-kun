package mod

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// command runs /name in at by staff with these options ("" and 0 left out), and returns the answer:
// the refusal's, or the deferred one's.
func (e lockEnv) command(t *testing.T, at snowflake.ID, name, forText string, target snowflake.ID) string {
	t.Helper()
	var opts []string
	if forText != "" {
		opts = append(opts, fmt.Sprintf(`{"type":3,"name":"duration","value":%q}`, forText))
	}
	if name == "lock" {
		opts = append(opts, `{"type":3,"name":"reason","value":"a *raid*"}`)
	}
	if target != 0 {
		opts = append(opts, fmt.Sprintf(`{"type":7,"name":"channel","value":"%d"}`, target))
	}
	ev, got := commandIn(e.client, at, name, strings.Join(opts, ","), testNow(), staffID, staffRole)
	e.host.OnEvent(ev)
	if mc, ok := one(t, got).Data.(discord.MessageCreate); ok && mc.Content != "" {
		return mc.Content
	}
	return e.lastAnswer(t)
}

// TestLockCommands: /lock and /unlock from the answer to the row, the mod log's post, the channel's
// notice and Discord's audit log.
func TestLockCommands(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, true)
	end := testNow().Add(2 * time.Hour)
	for i, tt := range []struct {
		name, forText string
		ch            snowflake.ID
		answer, post  string
		notice        string
		state         string
	}{
		{"unlock", "", general, "No lock.", "", "", ""},
		{"lock", "2h", general, "Locked.", "Until: " + endsText(end) + " | Result: Locked", "Locked until " + discordfmt.Full(end) + ".", lockActive},
		{"lock", "", general, "Locked.", "Result: Locked", "Locked.", lockActive},
		{"unlock", "", general, "Unlocked.", "Result: Unlocked", "Unlocked.", ""},
		{"lock", "", forum, "Locked.", "Result: Locked", "", lockActive},
		{"unlock", "", forum, "Unlocked.", "Result: Unlocked", "", ""},
		{"lock", "", thread, "Locked.", "Result: Locked", "Locked.", lockActive},
		{"unlock", "", thread, "Unlocked.", "Result: Unlocked", "Unlocked.", ""},
	} {
		posts, notices := len(e.modPosts(t)), len(e.notices(tt.ch))
		if got := e.command(t, general, tt.name, tt.forText, tt.ch); got != tt.answer {
			t.Errorf("%d /%s: %q, want %q", i, tt.name, got, tt.answer)
		}
		<-e.mod.queue.Settled()
		if got := e.state(t, tt.ch); got != tt.state {
			t.Errorf("%d /%s: lock %q, want %q", i, tt.name, got, tt.state)
		}
		if got := strings.Join(e.modPosts(t)[posts:], "\n"); !strings.HasSuffix(got, tt.post) || (got == "") != (tt.post == "") ||
			tt.name == "lock" && !strings.Contains(got, `Reason: a \*raid\*`) {
			t.Errorf("%d /%s: post %q", i, tt.name, got)
		}
		if got := strings.Join(e.notices(tt.ch)[notices:], "\n"); got != tt.notice {
			t.Errorf("%d /%s: told %q, want %q", i, tt.name, got, tt.notice)
		}
	}
	for _, c := range e.rest.Calls() {
		if isWrite(c.Method) && (c.Method == discordtest.MethodUpdateChannel || strings.HasSuffix(c.Method, "Overwrite")) &&
			(!slices.Contains([]string{"By someone: a *raid*", "By someone"}, c.Reason) || !c.HasDeadline) {
			t.Errorf("call %+v", c)
		}
	}
	e.wantOriginal(t, general)
	if h := e.mod.Health(t.Context()); h.Worst() != core.StateOK {
		t.Errorf("health %+v", h)
	}
}

// TestLockRefusals: what each command and each route refuses, with nothing done.
func TestLockRefusals(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, true)
	const notFound = "404 not_found: Not found."
	for _, tt := range []struct {
		name, forText string
		ch            snowflake.ID
		answer, route string // "" for the command's text
	}{
		{"lock", "59s", general, "Duration: 1m to 4w.", ""},
		{"lock", "29d", general, "Duration: 1m to 4w.", ""},
		{"lock", "soon", general, "Duration: 1m to 4w.", ""},
		{"lock", "", category, "No lock here.", ""},
		{"lock", "", threadOld, "Archived.", notFound},
		{"lock", "", noManage, "Missing here: Manage Channels.", ""},
		{"lock", "", noView, "Missing here: View Channels.", notFound},
		{"lock", "", privateShut, "", notFound},
		{"unlock", "", category, "No lock here.", ""},
		{"unlock", "", noManage, "Missing here: Manage Channels.", ""},
		{"unlock", "", threadOld, "No lock.", notFound},
	} {
		if tt.answer == "" {
			tt.answer = "the route's alone"
		} else if got := e.command(t, general, tt.name, tt.forText, tt.ch); got != tt.answer {
			t.Errorf("/%s %q in %d: %q, want %q", tt.name, tt.forText, tt.ch, got, tt.answer)
		}
		want := tt.route
		if want == "" {
			want = "409 refused: " + tt.answer
		}
		path, body := PathUnlock, `{}`
		if tt.name == "lock" {
			path, body = PathLock, fmt.Sprintf(`{"for":%q}`, tt.forText)
		}
		if got := e.send(t, change{path: path, value: tt.ch.String(), body: body}).problem(t); got != want {
			t.Errorf("%s %d: %s, want %s", path, tt.ch, got, want)
		}
	}
	if got := e.send(t, change{path: PathLock, value: general.String(), body: fmt.Sprintf(`{"reason":%q}`, strings.Repeat("x", cases.MaxReason+1))}).problem(t); got != "409 refused: Reason: over 512 characters." {
		t.Errorf("a long reason: %s", got)
	}
	for _, id := range []string{"x", "0", "12"} {
		for _, path := range []string{PathLock, PathUnlock} {
			if got := e.send(t, change{path: path, value: id, body: `{}`}).problem(t); got != notFound {
				t.Errorf("%s %q: %s", path, id, got)
			}
		}
	}
	if rows := e.actionRows(t); len(rows) != 0 {
		t.Errorf("rows %+v", rows)
	}
	for _, c := range e.rest.Calls() {
		if isWrite(c.Method) && c.Method != discordtest.MethodUpdateInteractionResponse {
			t.Errorf("call %+v", c)
		}
	}
}

// TestLockBotPermissions: the bot needs Manage Roles in the channel, and to hold what it sets there
// itself, on the server or in the channel; in a thread Manage Threads alone.
func TestLockBotPermissions(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		perm discord.Permissions
		ch   snowflake.ID
		over string // the channel's overwrite for the bot's role: its allowed permissions
		want string
	}{
		{"all", Permissions, general, "", "Locked."},
		{"no Manage Roles", Permissions &^ discord.PermissionManageRoles, general, "", "Bot lacks Manage Roles here."},
		{"no Create Public Threads", Permissions &^ public, general, "", "Bot lacks Create Public Threads here."},
		{"it only in the channel", Permissions &^ public, general, strconv.FormatInt(int64(public), 10), "Locked."},
		{"none of them, in a thread", Permissions &^ (lockPermissions | discord.PermissionManageRoles), thread, "", "Locked."},
		{"no Manage Threads", Permissions &^ discord.PermissionManageThreads, thread, "", "Bot lacks Manage Threads here."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newLockEnv(t, true)
			e.client.Caches.AddRole(discord.Role{ID: botRole, GuildID: discordtest.GuildID, Position: 10, Permissions: tt.perm})
			e.client.Caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID, Permissions: view | send})
			if tt.over != "" {
				e.cacheChannel(strings.Replace(channelJSON(general), `"permission_overwrites":[]`,
					fmt.Sprintf(`"permission_overwrites":[{"id":"%d","type":0,"allow":%q,"deny":"0"}]`, botRole, tt.over), 1))
			}
			if got := e.command(t, general, "lock", "", tt.ch); got != tt.want {
				t.Errorf("answer %q, want %q", got, tt.want)
			}
		})
	}
}

// TestLockAnswers: the answer when the work fails, isn't over in time, or left what someone changed.
func TestLockAnswers(t *testing.T) {
	t.Parallel()
	t.Run("no answer", func(t *testing.T) {
		t.Parallel()
		e := newLockEnv(t, true)
		e.failFrom(1, errors.New("connection reset"))
		if got := e.command(t, general, "lock", "", 0); got != "Lock failing: no answer from Discord. Trying again." {
			t.Errorf("answer %q", got)
		}
		if r := e.row(t); r.state != StateRunning {
			t.Errorf("row %+v", r)
		}
	})
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		e := newLockEnv(t, true)
		e.failFrom(0, refusal(rest.JSONErrorCodeLackPermissionsToPerformAction))
		if got := e.command(t, general, "lock", "", 0); got != "Lock failed: missing permissions." {
			t.Errorf("answer %q", got)
		}
		<-e.mod.queue.Settled()
		if posts := e.modPosts(t); len(posts) != 1 || !strings.HasSuffix(posts[0], "Result: Failed: missing permissions") {
			t.Errorf("posts %q", posts)
		}
	})
	t.Run("changed since", func(t *testing.T) {
		t.Parallel()
		e := newLockEnv(t, true)
		e.command(t, general, "lock", "", 0)
		e.rest.SetOverwrite(general, discord.RolePermissionOverwrite{RoleID: midRole, Allow: links, Deny: send | public})
		if got := e.command(t, general, "unlock", "", 0); got != "Unlocked. 1 changed since: kept." {
			t.Errorf("answer %q", got)
		}
		if r := e.actionRows(t)[0]; r.state != StateDone || r.details.Kept != 1 {
			t.Errorf("row %+v", r)
		}
	})
	t.Run("replaced", func(t *testing.T) {
		t.Parallel()
		e := newLockEnv(t, true)
		started, held := make(chan struct{}), make(chan struct{})
		first := true
		e.hook.set(func(method string, do func() error) error {
			if isWrite(method) && first {
				first = false
				close(started)
				<-held
			}
			return do()
		})
		locked := make(chan Outcome)
		go func() {
			prep, _, _ := e.mod.prepareLock(staff(), e.place(t, general), "", "")
			out, _, _ := prep.Run(context.WithoutCancel(t.Context()))
			locked <- out
		}()
		<-started
		unlocked := make(chan Outcome)
		go func() {
			prep, _, _ := e.mod.prepareUnlock(staff(), e.place(t, general))
			out, _, _ := prep.Run(context.WithoutCancel(t.Context()))
			unlocked <- out
		}()
		if out := <-locked; out.Answer().English() != "Replaced by a later action." {
			t.Errorf("lock %q", out.Answer().English())
		}
		close(held)
		if out := <-unlocked; out.Answer().English() != "Unlocked." {
			t.Errorf("unlock %q", out.Answer().English())
		}
		<-e.mod.queue.Settled() // the channel is told after the answer
		e.wantOriginal(t, general)
		if got := e.notices(general); !slices.Equal(got, []string{"Unlocked."}) {
			t.Errorf("told %q", got)
		}
	})
}

// TestLockLoop: the module's own loop and queue: a lock from before a restart ends when its time
// comes, with an unlock of the bot's, and one the bot was stopped in the middle of is only counted as
// made a minute later.
func TestLockLoop(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	e.lock(t, general, "1h")
	e.settle(t)
	e.hook.set(func(method string, do func() error) error {
		if isWrite(method) {
			_ = do()
			panic(crash{}) //nolint:forbidigo // the stop
		}
		return do()
	})
	e.lock(t, news, "")
	func() {
		defer func() { _ = recover() }()
		e.work(t)
	}()
	e.clock.Advance(time.Hour)
	e.testEnv = e.testEnv.restarted()
	ctx, cancel := context.WithCancel(t.Context())
	done, told := make(chan error, 2), make(chan struct{}, 8)
	e.hook.set(func(method string, do func() error) error {
		err := do()
		if method == discordtest.MethodCreateMessage {
			told <- struct{}{}
		}
		return err
	})
	go func() { done <- e.mod.lockLoop(ctx) }()
	go func() { done <- e.mod.queue.Job().Run(ctx) }()
	<-told
	<-e.mod.queue.Settled() // news too, due before it
	e.wantOriginal(t, general)
	r := e.actionRows(t)[0]
	if r.action != ActionUnlock || r.source != cases.SourceExpiry || r.moderator != discordtest.SelfID || r.details.Name != "general" {
		t.Errorf("row %+v", r)
	}
	if s := e.state(t, news); s != lockApplying || e.may(t, news) != 0 {
		t.Errorf("lock %q within the minute", s)
	}
	e.clock.Advance(unsureFor)
	e.mod.locking.signal()
	<-told
	if s := e.state(t, news); s != lockActive {
		t.Errorf("lock %q after it", s)
	}
	cancel()
	for range 2 {
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}
	if err := e.mod.Drain(context.WithoutCancel(t.Context())); err != nil {
		t.Error(err)
	}
}

// TestLockFeeder: at most lockItems locks are in the queue, none twice, those of a lockdown last, and
// the rest follow as they end.
func TestLockFeeder(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	const single = 5
	order := make([]snowflake.ID, 0, lockItems+single)
	for i := range lockItems + single {
		id := snowflake.ID(900 + i)
		if err := e.rest.SetChannel(fmt.Sprintf(`{"id":"%d","type":0,"guild_id":"%d","name":"c","permission_overwrites":[]}`, id, discordtest.GuildID)); err != nil {
			t.Fatal(err)
		}
		row := newAction(staff(), id, ActionLock, actionDetails{}, e.clock.Now())
		var err error
		if row.id, err = insertAction(t.Context(), e.pool, discordtest.GuildID, row); err != nil {
			t.Fatal(err)
		}
		if err = insertLock(t.Context(), e.pool, discordtest.GuildID, row, e.clock.Now()); err != nil {
			t.Fatal(err)
		}
		if i < lockItems {
			if _, err = e.pool.Exec(t.Context(), `UPDATE mod_channel_locks SET lockdown_id = action_id WHERE channel_id = $1`, id); err != nil {
				t.Fatal(err)
			}
		}
		order = append(order, id)
	}
	e = e.restarted(t) // its queue has no worker yet
	for range 3 {
		if err := e.mod.feedLocks(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	want := slices.Concat(order[lockItems:], order[:lockItems-single])
	got := e.mod.locking.taken()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("queued %v, want %v", got, want)
	}
	if n := e.mod.queue.Stats().Bytes; n != lockItems*lockBytes {
		t.Errorf("%d bytes, want %d items'", n, lockItems)
	}
}

// TestLockRoutes: the page's lock and unlock, what the channel list then says, a thread archived since
// and a channel deleted since.
func TestLockRoutes(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, true)
	find := func(id snowflake.ID) Channel {
		t.Helper()
		all := decode[Channels](t, e.send(t, change{path: PathChannels})).Channels
		i := slices.IndexFunc(all, func(c Channel) bool { return c.ID == id })
		if i < 0 {
			t.Fatalf("no channel %d", id)
		}
		return all[i]
	}
	if c := find(general); c.Lock != nil || slices.Contains(c.Actions, ActionUnlock) || !slices.Contains(c.Actions, ActionLock) {
		t.Errorf("before: %+v", c)
	}
	d := e.send(t, change{path: PathLock, value: general.String(), body: `{"for":"1h","reason":"raid"}`})
	a := decode[ChannelAction](t, d)
	if a.State != StateDone || a.Action != ActionLock || a.Reason != "raid" || a.EndsAt == nil || !a.EndsAt.Equal(testNow().Add(time.Hour)) ||
		a.Source != "dashboard" || d.summary != fmt.Sprintf("lock: channel %d, done", general) {
		t.Errorf("action %+v, summary %q", a, d.summary)
	}
	if c := find(general); c.Lock == nil || c.Lock.State != LockActive || c.Lock.EndsAt == nil || !slices.Contains(c.Actions, ActionUnlock) {
		t.Errorf("locked: %+v", c)
	}
	if a = decode[ChannelAction](t, e.send(t, change{path: PathLock, value: general.String(), body: `{}`})); a.EndChanged || a.State != StateDone || a.EndsAt != nil {
		t.Errorf("end: %+v", a)
	}
	if c := find(general); c.Lock == nil || c.Lock.EndsAt != nil {
		t.Errorf("without an end: %+v", c)
	}
	got := decode[ChannelActions](t, e.send(t, change{path: PathChannelActions, query: "action=lock"})).Items
	if len(got) != 2 || got[0].EndsAt != nil || got[1].EndsAt == nil {
		t.Errorf("history %+v", got)
	}
	for _, id := range []snowflake.ID{thread, news} {
		if a = decode[ChannelAction](t, e.send(t, change{path: PathLock, value: id.String(), body: `{}`})); a.State != StateDone {
			t.Fatalf("lock %+v", a)
		}
		e.client.Caches.RemoveChannel(id)
	}
	e.rest.SetThread(thread, true, true)
	e.rest.RemoveChannel(news)
	a = decode[ChannelAction](t, e.send(t, change{path: PathUnlock, value: thread.String(), body: `{}`}))
	if locked, archived := e.rest.Thread(thread); a.State != StateDone || locked || archived {
		t.Errorf("archived thread: %+v, locked %t, archived %t", a, locked, archived)
	}
	if got := e.send(t, change{path: PathUnlock, value: news.String(), body: `{}`}).problem(t); got != "404 not_found: Not found." {
		t.Errorf("deleted channel, by staff: %s", got)
	}
	a = decode[ChannelAction](t, e.send(t, change{path: PathUnlock, value: news.String(), body: `{}`, viewer: ownerViewer()}))
	if a.State != StateFailed || a.Cause != string(causeUnknownChannel) || a.ChannelName != "news" || e.state(t, news) != "" {
		t.Errorf("deleted channel: %+v, lock %q", a, e.state(t, news))
	}
}

// TestActiveChannels: the locks that haven't ended, the newest first, of the channels the viewer sees,
// with who asked and what keeps failing.
func TestActiveChannels(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	list := func(v *webapi.Viewer) (out []string) {
		t.Helper()
		page := decode[ActiveChannels](t, e.send(t, change{path: PathActiveChannels, viewer: v}))
		for _, c := range page.Items {
			if _, ok := page.People[c.ModeratorID]; !ok || !c.LockedAt.Equal(testNow()) {
				t.Errorf("item %+v", c)
			}
			out = append(out, fmt.Sprintf("%s %d %s %t %s %q %t", c.ChannelName, c.Type, c.Lock.State, c.Lock.EndsAt != nil, c.Reason, c.Cause, c.CanUnlock))
		}
		return out
	}
	if got := list(nil); got != nil {
		t.Errorf("none: %q", got)
	}
	e.lock(t, general, "1h")
	e.lock(t, thread, "")
	e.work(t)
	owner := staff()
	owner.Member = core.Member{UserID: ownerID, GuildOwnerID: ownerID}
	prep, r, err := e.mod.prepareLock(owner, e.place(t, noView), "", "")
	e.answered(t, prep, r, err)
	e.failFrom(0, errors.New("connection reset"))
	e.work(t)
	e.lock(t, news, "")
	e.unlock(t, news)
	want := []string{
		`news 5 lifting false  "" true`, `thread 11 active false raid "" true`, `general 0 active true raid "" true`,
	}
	if got := list(nil); !slices.Equal(got, want) {
		t.Errorf("staff\n%q, want\n%q", got, want)
	}
	want = slices.Insert(want, 1, `no-view 0 applying false  "no_answer" true`)
	if got := list(ownerViewer()); !slices.Equal(got, want) {
		t.Errorf("owner\n%q, want\n%q", got, want)
	}
	v := staffViewer()
	v.Caps = []core.CapID{CapCasesView}
	for _, s := range list(&v) {
		if !strings.HasSuffix(s, "false") {
			t.Errorf("without the capability: %s", s)
		}
	}
}

// TestLockdownLock: a channel of a lockdown: a lock is refused while it runs, and an unlock takes it
// out.
func TestLockdownLock(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	e.lock(t, general, "")
	e.settle(t)
	if _, err := e.pool.Exec(t.Context(), `UPDATE mod_channel_locks SET lockdown_id = action_id`); err != nil {
		t.Fatal(err)
	}
	if got := e.lock(t, general, "1h"); got != "Lockdown running." {
		t.Errorf("lock %q", got)
	}
	if got := e.unlock(t, general); got != "Queued." {
		t.Errorf("unlock %q", got)
	}
	if got := e.lock(t, general, ""); got != "Queued." {
		t.Errorf("lock again %q", got)
	}
	if n := e.count(t, `SELECT count(*) FROM mod_channel_locks WHERE lockdown_id IS NULL AND state = 'applying'`); n != 1 {
		t.Errorf("%d locks alone", n)
	}
	e.settle(t)
	e.wantLocked(t, general)
}

// TestLockUncached: a thread the cache doesn't hold is read from Discord; what isn't there, or isn't
// the server's, is no channel, and what can't be read is said as such.
func TestLockUncached(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, true)
	if got := e.command(t, general, "unlock", "", threadOld); got != "No lock." {
		t.Errorf("no lock: %q", got)
	}
	e.rest.RemoveChannel(threadOld)
	if got := e.command(t, general, "unlock", "", threadOld); got != "Unknown channel." {
		t.Errorf("deleted: %q", got)
	}
	e.rest.Fail(discordtest.MethodGetChannel, discordtest.RESTError(http.StatusBadGateway, 0))
	if got := e.command(t, general, "unlock", "", threadOld); !strings.HasPrefix(got, "Discord unavailable") {
		t.Errorf("unreadable: %q", got)
	}
}

// TestLockAgain: /lock in a locked channel closes it once more: after a category's sync, but for what
// someone allowed, which is said and not announced. A refusal leaves the lock.
func TestLockAgain(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		meant  func(e lockEnv)
		answer string
		told   []string // after the first lock
		state  string
		may    discord.Permissions // members, then
		staff  discord.Permissions // staff, beside what they had
	}{
		{"nothing changed", func(lockEnv) {}, "Locked.", []string{"Locked."}, StateDone, 0, 0},
		{"overwrites gone", func(e lockEnv) {
			for _, o := range e.rest.Overwrites(general) {
				e.rest.DropOverwrite(general, o.ID())
			}
		}, "Locked.", []string{"Locked."}, StateDone, 0, secret},
		{"everyone allowed", func(e lockEnv) {
			e.rest.SetOverwrite(general, discord.RolePermissionOverwrite{RoleID: discordtest.GuildID, Allow: send, Deny: inThread | public | secret})
		}, "Partly locked. 1 changed since: kept.", nil, StatePartial, send, 0},
		{"another role allowed", func(e lockEnv) {
			e.rest.SetOverwrite(general, discord.RolePermissionOverwrite{RoleID: highRole, Allow: send})
		}, "Partly locked.", nil, StatePartial, 0, 0},
		{"someone denied by hand", func(e lockEnv) {
			e.rest.SetOverwrite(general, discord.RolePermissionOverwrite{RoleID: midRole, Allow: links, Deny: send | public})
		}, "Locked.", []string{"Locked."}, StateDone, 0, 0},
		{"refused", func(e lockEnv) {
			e.rest.DropOverwrite(general, staffRole)
			e.failFrom(0, refusal(rest.JSONErrorCodeLackPermissionsToPerformAction))
		}, "Lock failed: missing permissions.", nil, StateFailed, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newLockEnv(t, true)
			e.command(t, general, "lock", "", 0)
			<-e.mod.queue.Settled()
			told := len(e.notices(general))
			tt.meant(e)
			if got := e.command(t, general, "lock", "", 0); got != tt.answer {
				t.Errorf("answer %q, want %q", got, tt.answer)
			}
			<-e.mod.queue.Settled()
			if got := e.notices(general)[told:]; !slices.Equal(got, tt.told) {
				t.Errorf("told %q, want %q", got, tt.told)
			}
			if s, r := e.state(t, general), e.actionRows(t)[0]; s != lockActive || r.state != tt.state {
				t.Errorf("lock %q, row %+v", s, r)
			}
			if got := e.may(t, general); got != tt.may {
				t.Errorf("members may %v, want %v", got, tt.may)
			}
			if got := e.may(t, general, staffRole); tt.state != StateFailed && got != send|public|inThread|tt.staff {
				t.Errorf("staff may %v", got)
			}
		})
	}
}

// TestLockAgainDeniedByHand: what was denied before the lock, allowed during it and denied again by a
// moderator after another /lock stays denied by the unlock.
func TestLockAgainDeniedByHand(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, true)
	everyone := func(allow, deny discord.Permissions) {
		e.rest.SetOverwrite(general, discord.RolePermissionOverwrite{RoleID: discordtest.GuildID, Allow: allow, Deny: deny})
	}
	do := func(name, want string) {
		t.Helper()
		if got := e.command(t, general, name, "", 0); got != want {
			t.Errorf("/%s: %q, want %q", name, got, want)
		}
		<-e.mod.queue.Settled()
	}
	everyone(0, send)
	do("lock", "Locked.")
	everyone(send, lockPermissions&^send)
	do("lock", "Partly locked.")
	if got := e.may(t, general); got != send {
		t.Errorf("members may %v", got)
	}
	everyone(0, lockPermissions)
	do("unlock", "Unlocked.")
	if got := e.may(t, general); got.Has(send) || got == 0 {
		t.Errorf("members may %v after the unlock", got)
	}
}

// TestLockAgainOnlyAllowed: with nothing of the lock left and the channel open by what someone allowed
// since, locking again says so and keeps the lock.
func TestLockAgainOnlyAllowed(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, true)
	for _, id := range []snowflake.ID{staffRole, bareMod, botRole} { // so that the lock changes midRole only
		e.client.Caches.AddRole(discord.Role{ID: id, GuildID: discordtest.GuildID, Position: 10, Permissions: discord.PermissionAdministrator})
	}
	for _, o := range e.rest.Overwrites(general) {
		e.rest.DropOverwrite(general, o.ID())
	}
	e.rest.SetOverwrite(general, discord.RolePermissionOverwrite{RoleID: discordtest.GuildID, Deny: lockPermissions})
	e.rest.SetOverwrite(general, discord.RolePermissionOverwrite{RoleID: midRole, Allow: send})
	if got := e.lock(t, general, ""); got != "Locked." {
		t.Errorf("answer %q", got)
	}
	<-e.mod.queue.Settled()
	e.rest.DropOverwrite(general, midRole)
	e.rest.SetOverwrite(general, discord.RolePermissionOverwrite{RoleID: discordtest.GuildID, Allow: send, Deny: lockPermissions &^ send})
	if got := e.lock(t, general, ""); got != "Partly locked." {
		t.Errorf("answer %q", got)
	}
	<-e.mod.queue.Settled()
	if got := e.state(t, general); got != lockActive {
		t.Errorf("lock %q", got)
	}
	if got := e.unlock(t, general); got != "Unlocked." {
		t.Errorf("answer %q", got)
	}
}

// TestLockAgainRefusedEnd: refused, the answer names the lock's end if that is another now.
func TestLockAgainRefusedEnd(t *testing.T) {
	t.Parallel()
	until := "Lock failed: missing permissions. Locked until " + discordfmt.Full(testNow().Add(time.Hour)) + "."
	for _, tt := range []struct{ name, first, second, answer string }{
		{"an end", "", "1h", until},
		{"none", "1h", "", "Lock failed: missing permissions. No end now."},
		{"the same", "1h", "1h", "Lock failed: missing permissions."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newLockEnv(t, true)
			e.command(t, general, "lock", tt.first, 0)
			<-e.mod.queue.Settled()
			e.rest.DropOverwrite(general, staffRole)
			e.failFrom(0, refusal(rest.JSONErrorCodeLackPermissionsToPerformAction))
			if got := e.command(t, general, "lock", tt.second, 0); got != tt.answer {
				t.Errorf("answer %q, want %q", got, tt.answer)
			}
		})
	}
}
