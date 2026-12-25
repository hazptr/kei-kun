package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/github/internal/queries"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
)

// componentsOnly is the module's components alone, so the host runs them without its jobs.
type componentsOnly struct{ m *Module }

func (componentsOnly) Name() string                  { return "github" }
func (c componentsOnly) Components(r handler.Router) { c.m.Components(r) }
func (c componentsOnly) ComponentCaps() map[string]core.CapID {
	return c.m.ComponentCaps()
}

// sentHint is the last hint sent in ch: its message and its Dismiss button's custom ID.
func (h *hintsHarness) sentHint(ch snowflake.ID) (snowflake.ID, string) {
	h.t.Helper()
	created := h.rest.Created()
	n := 0
	for _, c := range created {
		if c.Method == discordtest.MethodCreateMessage {
			n++
		}
		if c.ChannelID == ch && hintLines(c.Message) != nil {
			return snowflake.ID(n), hintButton(h.t, c.Message).CustomID
		}
	}
	h.t.Fatalf("no hint in %d", ch)
	return 0, ""
}

// press is a press of a hint's button with customID on message in ch (a thread under hintChan
// when thread) by user with roles, through an inline host, the message carrying that button;
// it returns the interaction's responses.
func (h *hintsHarness) press(user snowflake.ID, roles []snowflake.ID, ch snowflake.ID, thread bool, message snowflake.ID,
	customID string,
) *discordtest.Responses {
	h.t.Helper()
	return pressButton(h.t, h.m, h.client, pressing{
		user: user, roles: roles, ch: ch, thread: thread, message: message, customID: customID, button: customID,
	})
}

// pressing is a press of a button: by user with roles, on message in ch (a thread under
// hintChan when thread), with customID, the message carrying a button with button ("" none).
type pressing struct {
	user             snowflake.ID
	roles            []snowflake.ID
	ch               snowflake.ID
	thread           bool
	message          snowflake.ID
	customID, button string
}

// pressButton runs p through an inline host with m's components and returns the responses.
func pressButton(tb testing.TB, m *Module, c *bot.Client, p pressing) *discordtest.Responses {
	tb.Helper()
	hst := host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(tb).Printer()}, GuildID: discordtest.GuildID, Intents: gateway.IntentGuilds, Inline: true,
		Access: hostAccess(tb), Members: c.Caches,
	},
		slog.New(slog.DiscardHandler))
	if err := hst.Register(componentsOnly{m}); err != nil {
		tb.Fatal(err)
	}
	if err := hst.Start(tb.Context()); err != nil {
		tb.Fatal(err)
	}
	defer func() {
		if err := hst.Shutdown(context.WithoutCancel(tb.Context())); err != nil {
			tb.Error(err)
		}
	}()
	channel := channelJSON(p.ch, discord.ChannelTypeGuildText, 0)
	if p.thread {
		channel = channelJSON(p.ch, discord.ChannelTypeGuildPublicThread, hintChan)
	}
	ids := make([]string, len(p.roles))
	for i, r := range p.roles {
		ids[i] = `"` + r.String() + `"`
	}
	components := "[]"
	if p.button != "" {
		components = fmt.Sprintf(`[{"type":1,"components":[{"type":2,"style":2,"label":"Dismiss","custom_id":%s}]}]`,
			jsonString(p.button))
	}
	ev, got := discordtest.Interaction(c, fmt.Sprintf(`{"type":3,"id":"1","application_id":"2","token":"t",
		"guild_id":"%d","channel_id":"%d","channel":%s,
		"member":{"user":{"id":"%d","username":"someone"},"roles":[%s],"permissions":"0"},
		"message":{"id":"%d","channel_id":"%d","type":19,"content":"","timestamp":"2026-12-12T00:00:00Z",
			"author":{"id":"1","username":"kei-kun","bot":true},"components":%s},
		"data":{"component_type":2,"custom_id":%s}}`,
		discordtest.GuildID, p.ch, channel, p.user, strings.Join(ids, ","), p.message, p.ch, components,
		jsonString(p.customID)))
	hst.OnEvent(ev)
	return got
}

// hostError checks that got holds exactly one answer, the host's ephemeral error, and no
// deferral.
func hostError(tb testing.TB, got *discordtest.Responses) {
	tb.Helper()
	all := got.All()
	if len(all) != 1 || all[0].Type != discord.InteractionResponseTypeCreateMessage {
		tb.Fatalf("responses = %+v, want one message", all)
	}
	if mc, ok := all[0].Data.(discord.MessageCreate); !ok || mc.Content != "Error. Logged." || !ephemeral(mc) {
		tb.Errorf("answer %+v, want the host's ephemeral error", all[0].Data)
	}
}

// deletes are the DeleteMessage calls, as "channel/message".
func (h *hintsHarness) deletes() []string {
	var out []string
	for _, c := range h.rest.Calls() {
		if c.Method == discordtest.MethodDeleteMessage {
			out = append(out, fmt.Sprintf("%d/%d", c.ChannelID, c.MessageID))
		}
	}
	return out
}

// dismissals are the stored dismissals, as "thread by user".
func (h *hintsHarness) dismissals() []string {
	h.t.Helper()
	rows, err := h.pool.Query(h.ctx, `SELECT thread_id, dismissed_by FROM github_hint_dismissals WHERE guild_id = $1
		ORDER BY thread_id`, testGuild)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var thread, by int64
		if err := rows.Scan(&thread, &by); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d by %d", thread, by))
	}
	return out
}

// onlyDeferred checks that got holds one deferred update and nothing else.
func onlyDeferred(tb testing.TB, got *discordtest.Responses) {
	tb.Helper()
	all := got.All()
	if len(all) != 1 || all[0].Type != discord.InteractionResponseTypeDeferredUpdateMessage {
		tb.Fatalf("responses = %+v, want one deferred update", all)
	}
}

// followups are the contents of the follow-up messages sent, each with whether it is ephemeral
// and allows no mention.
func (h *hintsHarness) followups() []string {
	var out []string
	for _, c := range h.rest.Calls() {
		if c.Method == discordtest.MethodCreateFollowupMessage {
			am := c.Message.AllowedMentions
			none := am != nil && len(am.Parse) == 0 && len(am.Users) == 0 && len(am.Roles) == 0 && !am.RepliedUser
			out = append(out, fmt.Sprintf("%s ephemeral=%t no-mentions=%t", c.Message.Content, ephemeral(*c.Message), none))
		}
	}
	return out
}

// TestDismissInThread: the author named in the custom ID dismisses a hint in a thread: the hint
// is deleted, the thread stored as dismissed, and no more hints come there for any extension,
// across a restart; another thread is unaffected.
func TestDismissInThread(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.post(hintMsg(1, hintThread, member, "Example Scans is broken"))
	msg, id := h.sentHint(hintThread)
	if want := fmt.Sprintf("/github/dismiss/%d/%d", member, hintThread); id != want {
		t.Fatalf("custom ID %q, want %q", id, want)
	}
	got := h.press(member, nil, hintThread, true, msg, id)
	onlyDeferred(t, got)
	if d := h.deletes(); !slices.Equal(d, []string{fmt.Sprintf("%d/%d", hintThread, msg)}) {
		t.Errorf("deletes = %v", d)
	}
	if d := h.dismissals(); !slices.Equal(d, []string{fmt.Sprintf("%d by %d", hintThread, member)}) {
		t.Errorf("dismissals = %v", d)
	}
	if f := h.followups(); len(f) != 0 {
		t.Errorf("follow-ups = %v", f)
	}
	h.post(hintMsg(2, hintThread, otherMember, "Other Reader is broken")) // another extension, another member
	h.restart()
	h.post(hintMsg(3, hintThread, 1215000000000000801, "Third Source is broken"))
	if got := h.hints(hintThread); len(got) != 1 {
		t.Errorf("hints in the dismissed thread = %v, want the first alone", got)
	}
	h.addThread(9051, hintChan, discord.ChannelTypeGuildPublicThread, "t")
	h.post(hintMsg(4, 9051, 1215000000000000802, "Third Source is broken"))
	if got := h.hints(9051); len(got) != 1 {
		t.Errorf("hints in another thread = %v", got)
	}
	if v := healthFigure(h.m, "Dismissed"); v != "0" { // restarted: counted since the start
		t.Errorf("Hints dismissed after a restart = %q", v)
	}
}

// TestDismissOutsideThread: outside a thread a press only deletes the hint: no row, and the
// channel gets hints again once its limit allows.
func TestDismissOutsideThread(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.post(hintMsg(1, hintChan, member, "Example Scans is broken"))
	msg, id := h.sentHint(hintChan)
	if want := fmt.Sprintf("/github/dismiss/%d/0", member); id != want {
		t.Fatalf("custom ID %q, want %q", id, want)
	}
	onlyDeferred(t, h.press(member, nil, hintChan, false, msg, id))
	if d := h.deletes(); !slices.Equal(d, []string{fmt.Sprintf("%d/%d", hintChan, msg)}) {
		t.Errorf("deletes = %v", d)
	}
	if d := h.dismissals(); len(d) != 0 {
		t.Errorf("dismissals = %v, want none", d)
	}
	if v := healthFigure(h.m, "Dismissed"); v != "1" {
		t.Errorf("Hints dismissed = %q", v)
	}
	h.clk.add(DefaultSettings().HintWaitChannelPkg)
	h.post(hintMsg(2, hintChan, otherMember, "Other Reader is broken"))
	if got := h.hints(hintChan); len(got) != 2 {
		t.Errorf("hints = %v, want another after the dismissal", got)
	}
}

// TestDismissWho: staff may dismiss another member's hint (the row names them); another member
// is refused ephemerally, pinging nobody, with nothing deleted or stored.
func TestDismissWho(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.post(hintMsg(1, hintThread, member, "Example Scans is broken"))
	msg, id := h.sentHint(hintThread)

	for _, other := range []struct {
		user  snowflake.ID
		roles []snowflake.ID
	}{{otherMember, nil}, {otherMember, []snowflake.ID{plainRole, exemptRole}}} {
		got := h.press(other.user, other.roles, hintThread, true, msg, id).All()
		if len(got) != 1 || got[0].Type != discord.InteractionResponseTypeCreateMessage {
			t.Fatalf("responses = %+v, want one message", got)
		}
		mc, ok := got[0].Data.(discord.MessageCreate)
		if !ok || mc.Content != "Not allowed." || !ephemeral(mc) || mc.AllowedMentions == nil ||
			len(mc.AllowedMentions.Parse) != 0 {
			t.Errorf("answer %+v", got[0].Data)
		}
	}
	if d := h.deletes(); len(d) != 0 {
		t.Fatalf("deletes = %v after refusals", d)
	}
	if d := h.dismissals(); len(d) != 0 {
		t.Fatalf("dismissals = %v after refusals", d)
	}

	staff := snowflake.ID(1215000000000000811)
	onlyDeferred(t, h.press(staff, []snowflake.ID{staffRole}, hintThread, true, msg, id))
	if d := h.deletes(); len(d) != 1 {
		t.Errorf("deletes = %v", d)
	}
	if d := h.dismissals(); !slices.Equal(d, []string{fmt.Sprintf("%d by %d", hintThread, staff)}) {
		t.Errorf("dismissals = %v", d)
	}
	// The guild's owner is staff too; the first dismissal stays.
	onlyDeferred(t, h.press(owner, nil, hintThread, true, msg, id))
	if d := h.dismissals(); !slices.Equal(d, []string{fmt.Sprintf("%d by %d", hintThread, staff)}) {
		t.Errorf("dismissals after a second press = %v", d)
	}
}

// TestDismissUncachedPresser: a presser the staff rule can't be applied to (a role the cache
// lacks) is the host's error, never let through.
func TestDismissUncachedPresser(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.post(hintMsg(1, hintChan, member, "Example Scans is broken"))
	msg, id := h.sentHint(hintChan)
	hostError(t, h.press(otherMember, []snowflake.ID{uncachedRole}, hintChan, false, msg, id))
	if d := h.deletes(); len(d) != 0 {
		t.Errorf("deletes = %v", d)
	}
}

// TestDismissDeleted: a hint already deleted (Discord's 10008) answers Done. ephemerally after
// the deferral; in a thread the dismissal is stored all the same. Another failure of the delete
// is the host's error reply.
func TestDismissDeleted(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.post(hintMsg(1, hintThread, member, "Example Scans is broken"))
	msg, id := h.sentHint(hintThread)
	h.rest.Fail(discordtest.MethodDeleteMessage, restErr(http.StatusNotFound, rest.JSONErrorCodeUnknownMessage, ""))
	onlyDeferred(t, h.press(member, nil, hintThread, true, msg, id))
	if f := h.followups(); !slices.Equal(f, []string{"Done. ephemeral=true no-mentions=true"}) {
		t.Errorf("follow-ups = %v", f)
	}
	if d := h.dismissals(); len(d) != 1 {
		t.Errorf("dismissals = %v", d)
	}
	if v := healthFigure(h.m, "Dismissed"); v != "0" {
		t.Errorf("Hints dismissed = %q, want 0: nothing deleted", v)
	}

	h2 := newHintsHarness(t)
	h2.post(hintMsg(1, hintChan, member, "Example Scans is broken"))
	msg, id = h2.sentHint(hintChan)
	h2.rest.Fail(discordtest.MethodDeleteMessage, restErr(http.StatusInternalServerError, 0, ""))
	onlyDeferred(t, h2.press(member, nil, hintChan, false, msg, id))
	if f := h2.followups(); len(f) != 1 || !strings.HasPrefix(f[0], "Error. Logged. ephemeral=true") {
		t.Errorf("follow-ups = %v, want the host's ephemeral error", f)
	}
}

// TestDismissThreadMismatch: a custom ID naming another thread than the message's is an error,
// answered once by the host's ephemeral error, with no deferral, storing and deleting nothing.
func TestDismissThreadMismatch(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.post(hintMsg(1, hintThread, member, "Example Scans is broken"))
	msg, _ := h.sentHint(hintThread)
	hostError(t, h.press(member, nil, hintThread, true, msg, fmt.Sprintf("/github/dismiss/%d/%d", member, hintPost)))
	if d := h.deletes(); len(d) != 0 {
		t.Errorf("deletes = %v", d)
	}
	if d := h.dismissals(); len(d) != 0 {
		t.Errorf("dismissals = %v", d)
	}
}

// TestDismissForeignCustomID: a press whose custom ID the message doesn't carry (another button,
// or none) is an error, with no deferral, storing and deleting nothing.
func TestDismissForeignCustomID(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.post(hintMsg(1, hintThread, member, "Example Scans is broken"))
	msg, id := h.sentHint(hintThread)
	for _, button := range []string{"", fmt.Sprintf("/github/dismiss/%d/%d", otherMember, hintThread)} {
		hostError(t, pressButton(t, h.m, h.client, pressing{
			user: member, ch: hintThread, thread: true, message: msg, customID: id, button: button,
		}))
	}
	if d := h.deletes(); len(d) != 0 {
		t.Errorf("deletes = %v", d)
	}
	if d := h.dismissals(); len(d) != 0 {
		t.Errorf("dismissals = %v", d)
	}
}

// TestDismissWriteFails: in a thread, a dismissal write the database refuses is answered once by
// the host's ephemeral error, before any deferral, and the hint isn't deleted.
func TestDismissWriteFails(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	h.post(hintMsg(1, hintThread, member, "Example Scans is broken"))
	msg, id := h.sentHint(hintThread)
	h.m.stepDB = failDB{}
	hostError(t, h.press(member, nil, hintThread, true, msg, id))
	if d := h.deletes(); len(d) != 0 {
		t.Errorf("deletes = %v", d)
	}
	if f := h.followups(); len(f) != 0 {
		t.Errorf("follow-ups = %v", f)
	}
}

// TestDismissSlowDatabase: a press's statements share one db.HandlerTimeout. With a pool that never
// answers, or two statements that together take longer, the press is answered then, once, by the host's
// ephemeral error, before any deferral; the hint isn't deleted.
func TestDismissSlowDatabase(t *testing.T) {
	t.Parallel()
	for name, pool := range map[string]queries.DBTX{
		"never answers": hungDB{}, "slow statements": slowDB{each: db.HandlerTimeout * 3 / 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := DefaultSettings()
				s.Repositories = []Repository{{Repo: appRepo, Match: MatchOn}}
				s.Hints, s.HintChannels = HintsOn, []snowflake.ID{hintChan}
				r := &discordtest.Rest{}
				c := discordtest.Client(r)
				m := New(Deps{
					Settings: core.Fixed(s), GuildID: testGuild, Token: "tok", Issues: extissues.New(),
					Discord: Discord{Access: testAccess(t), REST: r, Caches: c.Caches}, Would: &shadowlogtest.Log{}, Now: time.Now,
					Log: slog.New(slog.DiscardHandler),
				})
				m.stepDB = pool
				id := dismissID(member, hintThread)
				start := time.Now()
				got := pressButton(t, m, c, pressing{user: member, ch: hintThread, thread: true, message: 5, customID: id, button: id})
				if waited := time.Since(start); waited != db.HandlerTimeout {
					t.Errorf("answered after %v, want %v", waited, db.HandlerTimeout)
				}
				hostError(t, got)
				if calls := r.Calls(); len(calls) != 0 {
					t.Errorf("REST calls = %+v", calls)
				}
			})
		})
	}
}

// slowDB is a pool whose every write takes each.
type slowDB struct {
	hungDB
	each time.Duration
}

func (d slowDB) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	select {
	case <-time.After(d.each):
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	case <-ctx.Done():
		return pgconn.CommandTag{}, ctx.Err()
	}
}

// failDB is a pool that refuses every statement.
type failDB struct{}

var errFailDB = errors.New("database refused")

func (failDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errFailDB
}

func (failDB) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, errFailDB }

func (failDB) QueryRow(context.Context, string, ...any) pgx.Row { return hungRow{errFailDB} }

// TestDismissMaxSnowflakes: a custom ID of 55 characters, at the largest snowflakes, routes to
// the button and is read back: the presser named in it is the author.
func TestDismissMaxSnowflakes(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	const most = maxSnowflake
	h.addThread(most, hintChan, discord.ChannelTypeGuildPublicThread, "t")
	id := dismissID(most, most)
	if len(id) != 55 {
		t.Fatalf("custom ID %q: %d characters", id, len(id))
	}
	onlyDeferred(t, h.press(most, nil, most, true, 77, id))
	if d := h.deletes(); !slices.Equal(d, []string{fmt.Sprintf("%d/77", most)}) {
		t.Errorf("deletes = %v", d)
	}
	if d := h.dismissals(); !slices.Equal(d, []string{fmt.Sprintf("%d by %d", most, most)}) {
		t.Errorf("dismissals = %v", d)
	}
}

// healthFigure is the value of m's health figure labelled label, "" without one.
func healthFigure(m *Module, label string) string {
	h := m.Health(context.Background())
	return healthtest.Figure(&h, label)
}
