package antispam

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
)

const (
	appID   = snowflake.ID(1215000000000000090)
	clicker = snowflake.ID(1215000000000000021) // another member, using a button on userID's app message
)

type owners = map[discord.ApplicationIntegrationType]snowflake.ID

// userInstalled are the owners of an app userID installed on their account.
func userInstalled() owners {
	return owners{discord.ApplicationIntegrationTypeUserInstall: userID}
}

// appMessage is a message an app posted in answer to by's command or click, authorised by owners.
func appMessage(n int, channelID snowflake.ID, content string, by snowflake.ID, own owners) discord.Message {
	app, name := appID, "someone"
	if by == userID {
		name = username
	}
	return discord.Message{
		ID:        messageID(n),
		ChannelID: channelID,
		Content:   content,
		Type:      discord.MessageTypeSlashCommand,
		Author:    discord.User{ID: app, Username: "some_app", Bot: true},
		WebhookID: &app,
		InteractionMetadata: &discord.InteractionMetadata{
			ID: snowflake.ID(1215000000000000091), Type: discord.InteractionTypeApplicationCommand,
			User: discord.User{ID: by, Username: name}, AuthorizingIntegrationOwners: own,
		},
	}
}

// queued is the module with its action queue not started: each message goes through the chain
// step (OnMessage) and its actions wait until run drains the queue and flushes the posts, so a
// test can change the cache or Discord between the decision and the action.
type queued struct {
	*harness
	m     *Module
	posts *logpost.Poster
}

func newQueued(tb testing.TB, cfg Config) *queued {
	tb.Helper()
	h, m, posts := buildHarness(tb, cfg)
	return &queued{harness: h, m: m, posts: posts}
}

// step runs msg through the chain step and returns its verdict.
func (q *queued) step(tb testing.TB, msg discord.Message) core.Verdict {
	tb.Helper()
	v, err := q.m.OnMessage(tb.Context(), &core.Message{Event: discordtest.GuildMessage(q.client, msg)})
	if err != nil {
		tb.Fatal(err)
	}
	return v
}

// run drains the queue, running every queued action, and sends what they posted.
func (q *queued) run(tb testing.TB) {
	tb.Helper()
	ctx, cancel := context.WithTimeout(tb.Context(), 30*time.Second)
	defer cancel()
	if err := q.m.Drain(ctx); err != nil {
		tb.Fatal(err)
	}
	q.posts.Flush(ctx)
}

// unknownSender is the warning of an action whose app owner couldn't be resolved.
const unknownSender = "app message sender unknown, not checked"

// runHeld reports whether user holds a duplicate-run claim.
func runHeld(m *Module, user snowflake.ID) bool {
	m.recent.mu.Lock()
	defer m.recent.mu.Unlock()
	u := m.recent.users[user]
	return u != nil && len(u.runs) > 0
}

// honeypotFree reports whether user's honeypot claim is free, taking it if so.
func honeypotFree(m *Module, user snowflake.ID) bool {
	_, free := m.recent.claimHoneypot(user, m.now())
	return free
}

// TestUserInstalledApps: what a user-installed app posts counts as the installing user's
// message, whoever clicked; the app's message is deleted since the ban doesn't remove it. The
// chain step reads their roles from the cache and makes no Discord call; the action reads the
// cache again and, when it still lacks them, fetches them (ADR 0014 G2). An owner Discord says
// isn't in the server (10007) is acted on; any other failure does nothing and releases the
// claim. A guild-installed app's messages stay exempt like any bot's.
func TestUserInstalledApps(t *testing.T) {
	t.Parallel()
	member := func(roles ...snowflake.ID) *discord.Member {
		return &discord.Member{User: discord.User{ID: userID, Username: username}, RoleIDs: roles}
	}
	banned := []string{"AddBan", "DeleteMessage", "CreateMessage"}
	named := fmt.Sprintf("<@%d> spam\\_bot (`%d`) in <#%d>", userID, userID, honeypotCh)
	tests := []struct {
		name     string
		by       snowflake.ID
		owners   owners
		action   Action          // the honeypot action; ban if empty
		cached   *discord.Member // in the cache when the message arrives
		later    *discord.Member // added to the cache after the step, before the action runs
		fetched  *discord.Member // what GetMember returns; nil: fetchErr, else 10007
		fetchErr error
		// wantCalls are the REST calls; the step returns Drop exactly when there are any.
		wantCalls []string
		wantWarns int
		wantDesc  string // the alert's description starts so; named if empty
	}{
		{name: "cached member", by: userID, owners: userInstalled(), cached: member(plainRole), wantCalls: banned},
		{name: "clicked by another member", by: clicker, owners: userInstalled(), cached: member(plainRole), wantCalls: banned},
		{name: "cached staff", by: userID, owners: userInstalled(), cached: member(staffRole)},
		{
			name: "uncached, not staff", by: clicker, owners: userInstalled(), fetched: member(plainRole),
			wantCalls: append([]string{"GetMember"}, banned...),
		},
		{name: "uncached staff", by: userID, owners: userInstalled(), fetched: member(adminRole), wantCalls: []string{"GetMember"}},
		{name: "uncached exempt", by: clicker, owners: userInstalled(), fetched: member(exemptRole), wantCalls: []string{"GetMember"}},
		{
			name: "uncached, fetch fails", by: userID, owners: userInstalled(), fetchErr: discordtest.RESTError(http.StatusServiceUnavailable, 0),
			wantCalls: []string{"GetMember"}, wantWarns: 1,
		},
		{
			name: "uncached, not a member", by: clicker, owners: userInstalled(),
			wantCalls: append([]string{"GetMember"}, banned...),
			wantDesc:  fmt.Sprintf("<@%d> (`%d`) in <#%d>", userID, userID, honeypotCh),
		},
		{
			name: "uncached, unknown user", by: userID, owners: userInstalled(), fetchErr: discordtest.RESTError(http.StatusNotFound, rest.JSONErrorCodeUnknownUser),
			wantCalls: []string{"GetMember"}, wantWarns: 1,
		},
		{
			// A typed nil isn't Unknown Member (G15): the action does nothing; the owner isn't Gone.
			name: "uncached, fetch fails with a typed nil", by: userID, owners: userInstalled(),
			fetchErr: wrappedTypedNil("get member"), wantCalls: []string{"GetMember"}, wantWarns: 1,
		},
		{
			name: "uncached, other 404", by: userID, owners: userInstalled(), fetchErr: discordtest.ErrUnknownGuild,
			wantCalls: []string{"GetMember"}, wantWarns: 1,
		},
		{
			name: "not a member, softban", by: userID, owners: userInstalled(), action: ActionSoftban,
			wantCalls: []string{"GetMember", "GetBan", "AddBan", "DeleteBan", "DeleteMessage", "CreateMessage"},
		},
		{
			name: "cached by the time it runs", by: clicker, owners: userInstalled(), later: member(plainRole),
			wantCalls: banned,
		},
		{name: "guild-installed", by: userID, owners: owners{discord.ApplicationIntegrationTypeGuildInstall: guildID}},
		{
			name: "installed both ways", by: userID, cached: member(plainRole),
			owners: owners{discord.ApplicationIntegrationTypeGuildInstall: guildID, discord.ApplicationIntegrationTypeUserInstall: userID},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := baseConfig()
			if tt.action != ActionNone {
				cfg.HoneypotAction = tt.action
			}
			q := newQueued(t, cfg)
			cache := func(mem *discord.Member) {
				m := *mem
				m.GuildID = guildID
				q.client.Caches.AddMember(m)
			}
			if tt.cached != nil {
				cache(tt.cached)
			}
			switch {
			case tt.fetched != nil:
				q.rest.SetMember(*tt.fetched)
			case tt.fetchErr != nil:
				q.rest.Fail(discordtest.MethodGetMember, tt.fetchErr)
			}
			msg := appMessage(1, honeypotCh, spamText, tt.by, tt.owners)

			v := q.step(t, msg)
			if calls := q.rest.Calls(); len(calls) != 0 {
				t.Fatalf("chain step called %v", q.rest.Methods())
			}
			if want := map[bool]core.Verdict{true: core.Drop, false: core.Pass}[len(tt.wantCalls) > 0]; v != want {
				t.Errorf("verdict = %v, want %v", v, want)
			}
			if tt.later != nil {
				cache(tt.later)
			}
			q.run(t)

			if got := q.rest.Methods(); !slices.Equal(got, tt.wantCalls) {
				t.Fatalf("REST calls = %v, want %v", got, tt.wantCalls)
			}
			for _, c := range q.rest.Calls() {
				switch c.Method {
				case discordtest.MethodAddBan, discordtest.MethodGetMember:
					if c.UserID != userID {
						t.Errorf("%s of %d, want the installing user %d", c.Method, c.UserID, userID)
					}
				case discordtest.MethodDeleteMessage:
					if c.ChannelID != honeypotCh || c.MessageID != msg.ID || c.Reason != honeypotReason {
						t.Errorf("delete = %+v, want the app's message", c)
					}
				}
			}
			if free, want := honeypotFree(q.m, userID), !slices.Contains(tt.wantCalls, "AddBan"); free != want {
				t.Errorf("honeypot claim free = %v, want %v", free, want)
			}
			if n := len(q.logs.At(slog.LevelWarn, "")); n != tt.wantWarns {
				t.Errorf("warnings = %d, want %d", n, tt.wantWarns)
			}
			if tt.wantWarns > 0 {
				w := q.logs.At(slog.LevelWarn, unknownSender)
				if len(w) != 1 || w[0].Attrs["action"] != "honeypot" || w[0].Attrs["message"] != fmt.Sprint(uint64(msg.ID)) ||
					w[0].Attrs["user"] != fmt.Sprint(uint64(userID)) || w[0].Attrs["err"] == "" {
					t.Errorf("warnings %q = %v, want one for the honeypot action on the message", unknownSender, w)
				}
			}
			if n := len(q.logs.Errors()); n != 0 {
				t.Errorf("error logs = %d, want none", n)
			}
			if len(tt.wantCalls) == 0 || tt.wantCalls[len(tt.wantCalls)-1] != "CreateMessage" {
				return
			}
			embed := alertOf(q.rest.Created()[0])
			wantDesc := cmp.Or(tt.wantDesc, named)
			if !strings.HasPrefix(embed.Description, wantDesc) {
				t.Errorf("description = %q, want it to start %q", embed.Description, wantDesc)
			}
			if len(embed.Fields) == 0 || embed.Fields[0].Name != "Via app" || embed.Fields[0].Value != fmt.Sprintf("<@%d>", appID) {
				t.Errorf("fields = %+v, want Via app first", embed.Fields)
			}
		})
	}
}

// TestUncachedServerOwner: an app's owner the cache lacks who owns the server is staff without
// their member: the step passes the message, taking no claim and queuing nothing to fetch.
func TestUncachedServerOwner(t *testing.T) {
	t.Parallel()
	q := newQueued(t, baseConfig())
	msg := appMessage(1, honeypotCh, spamText, ownerID, owners{discord.ApplicationIntegrationTypeUserInstall: ownerID})
	if v := q.step(t, msg); v != core.Pass {
		t.Errorf("verdict = %v, want Pass", v)
	}
	if !honeypotFree(q.m, ownerID) {
		t.Error("the server owner's honeypot claim was taken")
	}
	q.run(t)
	if calls := q.rest.Methods(); len(calls) != 0 {
		t.Errorf("calls = %v, want none: no action, no fetch", calls)
	}
}

// TestUserInstalledAppDeleteFails: a failed delete of the app's message is in the alert and
// logged; the ban stands.
func TestUserInstalledAppDeleteFails(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	h.client.Caches.AddMember(discord.Member{GuildID: guildID, User: discord.User{ID: userID, Username: username}})
	errRest := errors.New("403 Forbidden: Missing Permissions")
	h.rest.Fail(discordtest.MethodDeleteMessage, errRest)
	msg := appMessage(1, honeypotCh, spamText, userID, userInstalled())

	h.send(msg)

	if n := len(h.logs.Errors()); n != 1 {
		t.Errorf("error logs = %d, want 1", n)
	}
	embed := alertOf(h.rest.Created()[0])
	if embed.Title != "Honeypot: banned" {
		t.Errorf("title = %q", embed.Title)
	}
	want := fmt.Sprintf("delete %d: %v", msg.ID, errRest)
	if f := embed.Fields[len(embed.Fields)-1]; f.Name != "Error" || f.Value != want {
		t.Errorf("last field = %+v, want Error %q", f, want)
	}
	if hits := h.hits(t); len(hits) != 1 || hits[0].Error != nil || deref(hits[0].DeleteError) != want ||
		hits[0].AppID == nil || *hits[0].AppID != int64(appID) {
		t.Errorf("hits = %+v, want one of the app, its delete failed, without a ban error", hits)
	}
}

// TestUserInstalledAppGoneAlready: an app's honeypot message staff deleted before the bot did is no failure.
func TestUserInstalledAppGoneAlready(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	h.client.Caches.AddMember(discord.Member{GuildID: guildID, User: discord.User{ID: userID, Username: username}})
	h.rest.Fail(discordtest.MethodDeleteMessage, discordtest.ErrUnknownMessage)
	h.send(appMessage(1, honeypotCh, spamText, userID, userInstalled()))

	if n := failedActions(t, h.svc.m); n != 0 {
		t.Errorf("%d failed actions, want none", n)
	}
	for _, f := range alertOf(h.rest.Created()[0]).Fields {
		if f.Name == "Error" {
			t.Errorf("alert error %q, want none", f.Value)
		}
	}
	if hits := h.hits(t); len(hits) != 1 || hits[0].DeleteError != nil {
		t.Errorf("hits = %+v, want one without a delete error", hits)
	}
}

// TestUserInstalledAppDuplicates: copies posted through the user's app, whoever clicked, count
// towards the installing user's run, and the app's copies are deleted. An owner the cache lacks
// is fetched once by the run's action; one not in the server (10007) can't be timed out, so the
// copies are deleted under their own title, without a case, the claim kept; a failed fetch
// does nothing and releases the claim.
func TestUserInstalledAppDuplicates(t *testing.T) {
	t.Parallel()
	plain := discord.Member{GuildID: guildID, User: discord.User{ID: userID, Username: username}, RoleIDs: []snowflake.ID{plainRole}}
	all := []snowflake.ID{messageID(1), messageID(2), messageID(3)}
	tests := []struct {
		name        string
		cached      bool
		fetched     bool // GetMember finds the member; else fetchErr, else 10007
		fetchErr    error
		wantCalls   []string
		wantDeleted []snowflake.ID
		wantTitle   string // "" for no alert
		wantCase    bool
		wantHeld    bool
		wantWarns   int
	}{
		{
			name: "cached", cached: true, wantCalls: []string{"UpdateMember"}, wantDeleted: all,
			wantTitle: "Duplicate spam: timed out", wantCase: true, wantHeld: true,
		},
		{
			name: "uncached", fetched: true, wantCalls: []string{"GetMember", "UpdateMember"}, wantDeleted: all,
			wantTitle: "Duplicate spam: timed out", wantCase: true, wantHeld: true,
		},
		{
			name: "not a member", wantCalls: []string{"GetMember"}, wantDeleted: all,
			wantTitle: "Duplicate spam: copies deleted (not in the server)", wantHeld: true,
		},
		{
			name: "fetch fails", fetchErr: discordtest.RESTError(http.StatusBadGateway, 0), wantCalls: []string{"GetMember"}, wantWarns: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, baseConfig())
			switch {
			case tt.cached:
				h.client.Caches.AddMember(plain)
			case tt.fetched:
				h.rest.SetMember(plain)
			case tt.fetchErr != nil:
				h.rest.Fail(discordtest.MethodGetMember, tt.fetchErr)
			}
			h.send(message(1, chanA, dupText))
			h.send(appMessage(2, chanB, dupText, userID, userInstalled()))
			h.send(appMessage(3, chanC, dupText, userID, userInstalled()))

			var calls []string
			for _, c := range h.rest.Calls() {
				switch c.Method {
				case discordtest.MethodGetMember, discordtest.MethodUpdateMember:
					calls = append(calls, c.Method)
					if c.UserID != userID {
						t.Errorf("%s of %d, want the installing user", c.Method, c.UserID)
					}
				}
			}
			if !slices.Equal(calls, tt.wantCalls) {
				t.Errorf("calls = %v, want %v", calls, tt.wantCalls)
			}
			if got := deletedIDs(h); !slices.Equal(got, tt.wantDeleted) {
				t.Errorf("deleted %v, want %v", got, tt.wantDeleted)
			}
			if cs := h.cases(t); (len(cs) == 1) != tt.wantCase || len(cs) > 1 {
				t.Errorf("cases = %+v, want a case: %v", cs, tt.wantCase)
			}
			if held := runHeld(h.svc.m, userID); held != tt.wantHeld {
				t.Errorf("run claim held = %v, want %v", held, tt.wantHeld)
			}
			if n := len(h.logs.At(slog.LevelWarn, "")); n != tt.wantWarns {
				t.Errorf("warnings = %d, want %d", n, tt.wantWarns)
			}
			if tt.wantWarns > 0 {
				if w := h.logs.At(slog.LevelWarn, unknownSender); len(w) != 1 || w[0].Attrs["action"] != "duplicates" {
					t.Errorf("warnings %q = %v, want one for the duplicates action", unknownSender, w)
				}
			}
			created := h.rest.Created()
			if tt.wantTitle == "" {
				if len(created) != 0 {
					t.Errorf("posted %d messages, want no alert", len(created))
				}
				return
			}
			if len(created) != 1 {
				t.Fatalf("posted %d messages, want the alert", len(created))
			}
			embed := alertOf(created[0])
			if embed.Title != tt.wantTitle {
				t.Errorf("title = %q, want %q", embed.Title, tt.wantTitle)
			}
			if c := created[0].Message; c.Content != fmt.Sprintf("<@&%d>", alertRole) {
				t.Errorf("content = %q, want the alert role pinged", c.Content)
			}
			for _, f := range embed.Fields {
				if f.Name == "Timeout" && !tt.wantCase {
					t.Errorf("fields = %+v, want no Timeout without a timeout", embed.Fields)
				}
			}
		})
	}
}

// TestUncachedStaffDuplicates: an uncached staff owner's app copies trigger a run, and a late
// copy arrives before it runs: the run finds them staff and gives its claim back, the late
// copy's batch deletes nothing, and no alert is posted.
func TestUncachedStaffDuplicates(t *testing.T) {
	t.Parallel()
	q := newQueued(t, baseConfig())
	q.rest.SetMember(discord.Member{User: discord.User{ID: userID, Username: username}, RoleIDs: []snowflake.ID{adminRole}})
	for i, ch := range []snowflake.ID{chanA, chanB, chanC, chanA} { // the fourth is a late copy
		if v := q.step(t, appMessage(i+1, ch, dupText, userID, userInstalled())); i >= 2 && v != core.Drop {
			t.Errorf("message %d: verdict %v, want Drop", i+1, v)
		}
	}
	q.run(t)
	if got, want := q.rest.Methods(), []string{"GetMember", "GetMember"}; !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v: the run's fetch and the batch's, nothing done", got, want)
	}
	if runHeld(q.m, userID) {
		t.Error("run claim held, want it released")
	}
	if n := len(q.logs.At(slog.LevelWarn, "")); n != 0 {
		t.Errorf("warnings = %d, want none", n)
	}
}

// TestUnresolvedDeleteBatch: a batch resolves an uncached owner once, before its deletes; a
// delete whose sender the message carried is checked as before, and runs even when the fetch
// fails, which skips the unresolved deletes with one warning.
func TestUnresolvedDeleteBatch(t *testing.T) {
	t.Parallel()
	app := func(n int) discord.Message { return appMessage(n, honeypotCh, spamText, userID, userInstalled()) }
	own := func(n int) discord.Message { return message(n, honeypotCh, spamText) }
	tests := []struct {
		name      string
		msgs      []discord.Message // the first is the hit, the rest repeats
		fail      bool              // GetMember fails with a 5xx; else 10007
		shadow    bool              // shadow mode switched on before the actions run
		wantCalls []string
		wantBulk  []snowflake.ID // the batch's bulk delete
		wantOne   []snowflake.ID // single deletes
		wantWarn  bool
	}{
		{
			name: "app messages while the ban waits", msgs: []discord.Message{app(1), app(2), app(3)},
			wantCalls: []string{"GetMember", "AddBan", "DeleteMessage", "GetMember", "BulkDeleteMessages", "CreateMessage"},
			wantBulk:  []snowflake.ID{messageID(2), messageID(3)}, wantOne: []snowflake.ID{messageID(1)},
		},
		{
			// The honeypot action fetches to decide its shadow alert; the batch does nothing.
			name: "shadow mode", msgs: []discord.Message{app(1), app(2), app(3)}, shadow: true,
			wantCalls: []string{"GetMember", "CreateMessage"},
		},
		{
			name: "captured and unresolved", msgs: []discord.Message{own(1), own(2), app(3), app(4)},
			wantCalls: []string{"AddBan", "GetMember", "BulkDeleteMessages", "CreateMessage"},
			wantBulk:  []snowflake.ID{messageID(2), messageID(3), messageID(4)},
		},
		{
			name: "captured and unresolved, fetch fails", msgs: []discord.Message{own(1), own(2), app(3), app(4)}, fail: true,
			wantCalls: []string{"AddBan", "GetMember", "DeleteMessage", "CreateMessage"},
			wantOne:   []snowflake.ID{messageID(2)}, wantWarn: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := baseConfig()
			cfg.Shadow = tt.shadow
			q := newQueued(t, cfg)
			if tt.fail {
				q.rest.Fail(discordtest.MethodGetMember, discordtest.RESTError(http.StatusInternalServerError, 0))
			}
			for _, msg := range tt.msgs {
				q.step(t, msg)
			}
			q.run(t)
			if got := q.rest.Methods(); !slices.Equal(got, tt.wantCalls) {
				t.Errorf("calls = %v, want %v", got, tt.wantCalls)
			}
			var bulk []snowflake.ID
			for _, b := range q.rest.BulkDeletes() {
				bulk = append(bulk, b.MessageIDs...)
			}
			if !slices.Equal(bulk, tt.wantBulk) {
				t.Errorf("bulk deleted %v, want %v", bulk, tt.wantBulk)
			}
			if got := deletedIDs(q.harness); !slices.Equal(got, tt.wantOne) {
				t.Errorf("deleted singly %v, want %v", got, tt.wantOne)
			}
			w := q.logs.At(slog.LevelWarn, unknownSender)
			if !tt.wantWarn {
				if len(w) != 0 {
					t.Errorf("warnings %v, want none", w)
				}
				return
			}
			if len(w) != 1 || w[0].Attrs["action"] != "deletes" || w[0].Attrs["message"] != fmt.Sprint(uint64(messageID(3))) ||
				w[0].Attrs["skipped"] != "2" || w[0].Attrs["user"] != fmt.Sprint(uint64(userID)) {
				t.Errorf("warnings %v, want one naming the first skipped message and the count", w)
			}
		})
	}
}
