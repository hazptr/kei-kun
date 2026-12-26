package reports

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
)

// scam is the reported message.
func scam() map[string]any { return written(reported, author, "free nitro", nil) }

func TestCommandsShape(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cmds, mcs := e.m.Commands(), e.m.MessageCommands()
	if len(cmds) != 1 || cmds[0].Create.Name != "report" || cmds[0].Caps["/report"] != core.Public {
		t.Errorf("commands %+v", cmds)
	}
	if len(mcs) != 1 || mcs[0].Create.Name != "Report to staff" || mcs[0].Cap != core.Public {
		t.Errorf("message commands %+v", mcs)
	}
	if got := e.m.ComponentCaps()[donePattern]; got != CapHandle {
		t.Errorf("Done takes %q", got)
	}
}

func TestSettings(t *testing.T) {
	t.Parallel()
	if err := settings.CheckSpec(SettingsSpec(), i18ntest.English(t)); err != nil {
		t.Error(err)
	}
	if err := DefaultSettings().Validate(); err != nil {
		t.Error(err)
	}
}

// TestReportMessage: the modal opens, and the post has the message as it was when the menu item was
// pressed, whatever became of it.
func TestReportMessage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	token := e.open(anna, scam())
	if n := len(e.rest.Calls()); n != 0 {
		t.Errorf("%d calls before the modal", n)
	}
	e.clk.Advance(9 * time.Minute)
	if got := e.deferred(e.submit(anna, token, " scam\nlink ")); got != "Sent to staff." {
		t.Fatalf("answer %q", got)
	}
	post := e.post()
	want := fmt.Sprintf("<@%d> %s (`%d`) in <#%d>, sent %s\n> free nitro", author, name(author), author, general, discordfmt.Relative(reported.Time()))
	if got := post.Embeds[0].Description; got != want {
		t.Errorf("description %q, want %q", got, want)
	}
	if want := fmt.Sprintf("<@%d> %s, %s: scam link", anna, name(anna), discordfmt.Relative(e.clk.Now())); post.Embeds[1].Description != want {
		t.Errorf("reports %q, want %q", post.Embeds[1].Description, want)
	}
	if got := refusal(t, e.submit(anna, token, "")); got != "Expired. Report it again." {
		t.Errorf("second submit %q", got)
	}
}

func TestExpired(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	token := e.open(anna, scam())
	e.clk.Advance(copyAge)
	if got := refusal(t, e.submit(anna, token, "")); got != "Expired. Report it again." || len(e.rest.Calls()) != 0 {
		t.Errorf("answer %q, calls %v", got, e.rest.Methods())
	}
}

func TestReportMember(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// Someone who left: Discord doesn't know them as a member.
	for range 2 {
		if got := e.slash(anna, gone, "sends scams"); got != "Sent to staff." {
			t.Fatalf("answer %q", got)
		}
	}
	posts := e.posts()
	if len(posts) != 2 { // each its own
		t.Fatalf("%d posts, want 2", len(posts))
	}
	if want := fmt.Sprintf("<@%d> %s (`%d`)", gone, name(gone), gone); posts[0].Embeds[0].Description != want {
		t.Errorf("description %q", posts[0].Embeds[0].Description)
	}
}

// TestSameMessage: further reports go into the post, one a member, without a ping.
func TestSameMessage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.set.Set(Settings{Channel: staffRoom, Role: pingRole})
	if got := e.report(anna, scam(), ""); got != "Sent to staff." {
		t.Fatalf("answer %q", got)
	}
	if got := e.report(anna, scam(), "again"); got != "You already reported this." {
		t.Errorf("same member %q", got)
	}
	if got := e.report(ben, scam(), "spam"); got != "Sent to staff." {
		t.Errorf("another member %q", got)
	}
	post := e.post()
	if got := post.Embeds[1]; got.Title != "Reports: 2" || !strings.HasSuffix(got.Description, ": spam") {
		t.Errorf("reports %+v", got)
	}
	created := e.rest.Created()
	mc := created[0].Message
	if am := mc.AllowedMentions; mc.Content != fmt.Sprintf("<@&%d>", pingRole) || len(am.Parse) != 0 || len(am.Users) != 0 ||
		len(am.Roles) != 1 || am.Roles[0] != pingRole {
		t.Errorf("ping %q, %+v", mc.Content, am)
	}
	edits := e.rest.Updated()
	if len(edits) != 1 || edits[0].Update.Content != nil || len(edits[0].Update.AllowedMentions.Roles) != 0 {
		t.Errorf("edits %+v", edits)
	}
	// Another message within 5 minutes pings nobody, one after them does.
	for _, tt := range []struct {
		id   snowflake.ID
		wait time.Duration
		want string
	}{{reported + 1, 4 * time.Minute, ""}, {reported + 2, time.Minute, mc.Content}} {
		e.clk.Advance(tt.wait)
		e.report(ben, written(tt.id, author, "x", nil), "")
		created = e.rest.Created()
		if got := created[len(created)-1].Message; got.Content != tt.want || len(got.AllowedMentions.Roles) != min(1, len(tt.want)) {
			t.Errorf("after %s: %q, %+v", tt.wait, got.Content, got.AllowedMentions)
		}
	}
}

func TestDone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.report(anna, scam(), "")
	id := e.post().ID
	if got := refusal(t, e.done(ben, id)); got == "" || !isOpen(new(e.post())) {
		t.Errorf("done without the capability: %q", got)
	}
	if got := e.done(staff, id); len(got) != 1 || got[0].Type != discord.InteractionResponseTypeDeferredUpdateMessage {
		t.Fatalf("responses %+v", got)
	}
	e.done(staff2, id)
	post := e.post()
	if got := post.Embeds[1].Description; !strings.HasSuffix(got, fmt.Sprintf("\n\nDone: <@%d> %s, %s", staff, name(staff), discordfmt.Relative(e.clk.Now()))) ||
		strings.Count(got, "Done:") != 1 {
		t.Errorf("reports %q", got)
	}
	if isOpen(&post) || post.Embeds[0].Color != discordfmt.ColorGrey || post.Embeds[1].Color != discordfmt.ColorGrey || len(labels(&post)) != 2 {
		t.Errorf("post %+v", post)
	}
	var followups []string
	for _, c := range e.rest.Calls() {
		if c.Method == discordtest.MethodCreateFollowupMessage {
			followups = append(followups, c.Message.Content)
		}
	}
	if len(followups) != 1 || followups[0] != "Already done." {
		t.Errorf("follow-ups %q", followups)
	}
	if got := e.report(ben, scam(), ""); got != "Already handled." {
		t.Errorf("reported after Done: %q", got)
	}
	if after := e.post(); after.Embeds[1].Description != post.Embeds[1].Description {
		t.Error("the done post changed")
	}
}

// TestTogether: two reports at once make one post with both, two Dones one name, and a report beside
// a Done isn't lost: it is in the post or refused as handled.
func TestTogether(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	both := func(a, b func()) {
		var wg sync.WaitGroup
		wg.Go(a)
		wg.Go(b)
		wg.Wait()
	}
	first, second, third := e.open(anna, scam()), e.open(ben, scam()), e.open(invited, scam())
	both(func() { e.submit(anna, first, "") }, func() { e.submit(ben, second, "") })
	post := e.post()
	if got := reportersOf(&post); len(got) != 2 || post.Embeds[1].Title != "Reports: 2" {
		t.Fatalf("reporters %v, %q", got, post.Embeds[1].Title)
	}
	both(func() { e.submit(invited, third, "") }, func() { e.done(staff, post.ID) })
	both(func() { e.done(staff, post.ID) }, func() { e.done(staff2, post.ID) })
	post = e.post()
	edits := e.rest.Edits()
	added, answer := len(reportersOf(&post)) == 3, *edits[len(edits)-1].Content
	if isOpen(&post) || strings.Count(post.Embeds[1].Description, "Done:") != 1 {
		t.Errorf("post %+v", post.Embeds[1])
	}
	if added != (answer == "Sent to staff.") || !added && answer != "Already handled." {
		t.Errorf("added %v, answered %q", added, answer)
	}
}

func TestDonesTogether(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.report(anna, scam(), "")
	id := e.post().ID
	var wg sync.WaitGroup
	wg.Go(func() { e.done(staff, id) })
	wg.Go(func() { e.done(staff2, id) })
	wg.Wait()
	if post := e.post(); strings.Count(post.Embeds[1].Description, "Done:") != 1 || len(e.rest.Updated()) != 1 {
		t.Errorf("post %q after %d edits", post.Embeds[1].Description, len(e.rest.Updated()))
	}
}

func TestRefusedAtThePress(t *testing.T) {
	t.Parallel()
	const reader = "They can read the reports. Ask another staff member."
	for what, tt := range map[string]struct {
		msg  map[string]any
		set  Settings
		want string
	}{
		"own":               {written(reported, anna, "x", nil), Settings{Channel: staffRoom}, "You can't report yourself."},
		"this bot":          {written(reported, discordtest.SelfID, "x", nil), Settings{Channel: staffRoom}, "You can't report this bot."},
		"reads by role":     {written(reported, staff, "x", nil), Settings{Channel: staffRoom}, reader},
		"reads by itself":   {written(reported, invited, "x", nil), Settings{Channel: staffRoom}, reader},
		"administrator":     {written(reported, admin, "x", nil), Settings{Channel: staffRoom}, reader},
		"owner":             {written(reported, owner, "x", nil), Settings{Channel: staffRoom}, reader},
		"no channel":        {scam(), Settings{}, "Not sent. Try later."},
		"deleted channel":   {scam(), Settings{Channel: 5}, "Not sent. Try later."},
		"public channel":    {scam(), Settings{Channel: openRoom}, "Not sent. Try later."},
		"can't write there": {scam(), Settings{Channel: mutedRoom}, "Not sent. Try later."},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.set.Set(tt.set)
			if got := refusal(t, e.press(anna, tt.msg)); got != tt.want {
				t.Errorf("answer %q, want %q", got, tt.want)
			}
			if got := e.rest.Methods(); len(got) != 0 {
				t.Errorf("calls %v", got)
			}
		})
	}
}

// TestCheckedAgain: what changed while the modal was open counts.
func TestCheckedAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	token := e.open(anna, scam())
	e.set.Set(Settings{Channel: openRoom})
	if got := e.deferred(e.submit(anna, token, "")); got != "Not sent. Try later." {
		t.Errorf("answer %q", got)
	}
	e.set.Set(Settings{Channel: staffRoom})
	token = e.open(anna, scam())
	e.client.Caches.AddMember(discord.Member{User: discord.User{ID: author}, GuildID: guild, RoleIDs: []snowflake.ID{staffRole}})
	if got := e.deferred(e.submit(anna, token, "")); !strings.HasPrefix(got, "They can read") {
		t.Errorf("answer %q", got)
	}
	if got := e.rest.Created(); len(got) != 0 {
		t.Errorf("posted %+v", got)
	}
}

// TestUncachedAuthor: looked up; who reads the reports or can't be looked up isn't reported.
func TestUncachedAuthor(t *testing.T) {
	t.Parallel()
	for what, tt := range map[string]struct {
		set  func(r *discordtest.Rest)
		want string // "": the modal opens
	}{
		"left":   {func(*discordtest.Rest) {}, ""},
		"member": {func(r *discordtest.Rest) { r.SetMember(discord.Member{User: discord.User{ID: gone}}) }, ""},
		"staff": {func(r *discordtest.Rest) {
			r.SetMember(discord.Member{User: discord.User{ID: gone}, RoleIDs: []snowflake.ID{staffRole}})
		}, "They can read the reports. Ask another staff member."},
		"unknown role": {func(r *discordtest.Rest) {
			r.SetMember(discord.Member{User: discord.User{ID: gone}, RoleIDs: []snowflake.ID{9}})
		}, "Not sent. Try later."},
		"no answer": {func(r *discordtest.Rest) { r.Fail(discordtest.MethodGetMember, errors.New("down")) }, "Not sent. Try later."},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			tt.set(e.rest)
			msg := written(reported, gone, "x", nil)
			if tt.want == "" {
				e.open(anna, msg)
				return
			}
			if got := refusal(t, e.press(anna, msg)); got != tt.want {
				t.Errorf("answer %q, want %q", got, tt.want)
			}
		})
	}
}

// TestBots: another bot's and a webhook's messages can be reported, unasked whether they read along.
func TestBots(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	bot := written(reported, staff, "x", map[string]any{"author": map[string]any{"id": staff.String(), "username": "other", "bot": true}})
	hook := written(reported+1, gone, "x", map[string]any{"webhook_id": gone.String()})
	for _, msg := range []map[string]any{bot, hook} {
		if got := e.report(anna, msg, ""); got != "Sent to staff." {
			t.Errorf("answer %q", got)
		}
	}
	if got := e.posts(); len(got) != 2 {
		t.Errorf("%d posts", len(got))
	}
}

func TestTooMany(t *testing.T) {
	t.Parallel()
	const tooMany = "Too many reports. Try later."
	e := newEnv(t)
	for i := range maxByMember {
		if got := e.slash(anna, author, "x"); got != "Sent to staff." {
			t.Fatalf("report %d: %q", i+1, got)
		}
	}
	if got := e.slash(anna, author, "x"); got != tooMany {
		t.Errorf("sixth report %q", got)
	}
	if got := refusal(t, e.press(anna, scam())); got != tooMany {
		t.Errorf("sixth press %q", got)
	}
	for i := range maxPosts - maxByMember {
		if got := e.slash(snowflake.ID(100+i/maxByMember), author, "x"); got != "Sent to staff." {
			t.Fatalf("post %d: %q", i+6, got)
		}
	}
	if got := e.slash(ben, author, "x"); got != tooMany || len(e.posts()) != maxPosts {
		t.Errorf("a post too many: %q, %d posts", got, len(e.posts()))
	}
	e.clk.Advance(11 * time.Minute)
	if got := e.slash(anna, author, "x"); got != "Sent to staff." {
		t.Errorf("after 11 minutes %q", got)
	}
}

// TestNotSent: a failure is told, shown in the health and forgotten with the next report; a post
// that didn't arrive counts for nothing.
func TestNotSent(t *testing.T) {
	t.Parallel()
	for _, method := range []string{discordtest.MethodGetMessages, discordtest.MethodCreateMessage} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			fail := true
			e.rest.FailWhere(method, discordtest.ErrInvalidForm, func(discordtest.Call) bool { return fail })
			if got := e.report(anna, scam(), ""); got != "Not sent. Try later." {
				t.Errorf("answer %q", got)
			}
			h := e.m.Health(t.Context())
			if len(h.Problems) != 1 || h.Problems[0].Text.English() != "Last report not sent" || len(e.m.limits.posts) != 0 {
				t.Errorf("health %+v, %d posts counted", h, len(e.m.limits.posts))
			}
			fail = false
			if got := e.report(anna, scam(), ""); got != "Sent to staff." {
				t.Errorf("tried again: %q", got)
			}
			if h := e.m.Health(t.Context()); len(h.Problems) != 0 {
				t.Errorf("health %+v", h)
			}
		})
	}
}

// TestEdited: a message reported after its text changed gets a post of its own, the old one open or
// done; later reports join the one that shows what they saw.
func TestEdited(t *testing.T) {
	t.Parallel()
	for _, done := range []bool{false, true} {
		t.Run(fmt.Sprintf("done %v", done), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			harmless := written(reported, author, "hello", nil)
			e.report(anna, harmless, "")
			if done {
				e.done(staff, e.post().ID)
			}
			for _, by := range []snowflake.ID{anna, ben} {
				if got := e.report(by, scam(), ""); got != "Sent to staff." {
					t.Errorf("answer %q", got)
				}
			}
			ps := e.posts()
			if len(ps) != 2 || !strings.HasSuffix(ps[1].Embeds[0].Description, "> free nitro") || ps[1].Embeds[1].Title != "Reports: 2" ||
				ps[0].Embeds[1].Title != "Reports: 1" {
				t.Fatalf("posts %+v", ps)
			}
			want := "You already reported this."
			if done {
				want = "Already handled."
			}
			if got := e.report(anna, harmless, ""); got != want {
				t.Errorf("the first text again: %q, want %q", got, want)
			}
		})
	}
}

// TestCheckedLast: what changes while a report waits for its turn or reads the channel counts.
func TestCheckedLast(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change func(e *env)
		want   string
	}{
		"public": {func(e *env) {
			e.client.Caches.AddRole(discord.Role{ID: guild, GuildID: guild, Permissions: discord.PermissionAdministrator})
		}, "Not sent. Try later."},
		"another channel": {func(e *env) { e.set.Set(Settings{Channel: openRoom}) }, "Not sent. Try later."},
		"unset":           {func(e *env) { e.set.Set(Settings{}) }, "Not sent. Try later."},
		"now staff": {func(e *env) {
			e.client.Caches.AddMember(discord.Member{User: discord.User{ID: author}, GuildID: guild, RoleIDs: []snowflake.ID{staffRole}})
		}, "They can read the reports. Ask another staff member."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			about := subject{user: author, message: &message{id: reported, channel: general, text: "x"}}
			// The change comes with the read, the last call before the post.
			e.m.rest = changing{e.m.rest, func() { tt.change(e) }}
			if got := e.m.send(t.Context(), &about, discord.User{ID: anna}, ""); got.English() != tt.want {
				t.Errorf("answer %q, want %q", got.English(), tt.want)
			}
			if got := e.rest.Created(); len(got) != 0 {
				t.Errorf("posted %+v", got)
			}
		})
	}
}

// changing runs change after the channel is read.
type changing struct {
	discordREST
	change func()
}

func (c changing) GetMessages(channelID, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error) {
	msgs, err := c.discordREST.GetMessages(channelID, around, before, after, limit, opts...)
	c.change()
	return msgs, err
}

// TestLookupsLimited: a member's reports are counted before Discord is asked about anyone, and a form
// opened counts, sent or not.
func TestLookupsLimited(t *testing.T) {
	t.Parallel()
	const tooMany = "Too many reports. Try later."
	e := newEnv(t)
	msg := written(reported, gone, "x", nil)
	var token string
	for range maxByMember {
		token = e.open(anna, msg)
	}
	for range 3 {
		if got := refusal(t, e.press(anna, msg)); got != tooMany {
			t.Errorf("press %q", got)
		}
		if got := e.slash(anna, gone, "x"); got != tooMany {
			t.Errorf("/report %q", got)
		}
	}
	lookups := 0
	for _, m := range e.rest.Methods() {
		if m == discordtest.MethodGetMember {
			lookups++
		}
	}
	if lookups != maxByMember {
		t.Errorf("%d lookups, want %d", lookups, maxByMember)
	}
	if got := e.deferred(e.submit(anna, token, "")); got != "Sent to staff." { // counted when it was opened
		t.Errorf("the last form %q", got)
	}
}

func TestWaitingLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for range maxWaiting {
		e.m.limits.enter()
	}
	if got := e.slash(anna, author, "x"); got != "Too many reports. Try later." || len(e.rest.Created()) != 0 {
		t.Errorf("answer %q", got)
	}
	e.m.limits.leave()
	if got := e.slash(anna, author, "x"); got != "Sent to staff." {
		t.Errorf("with a free place %q", got)
	}
}

// TestEditFails: neither a second report nor Done says it worked when the edit didn't.
func TestEditFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.report(anna, scam(), "")
	id := e.post().ID
	fail := discordtest.ErrInvalidForm
	on := true
	e.rest.FailWhere(discordtest.MethodUpdateMessage, fail, func(discordtest.Call) bool { return on })
	if got := e.report(ben, scam(), ""); got != "Not sent. Try later." {
		t.Errorf("second report %q", got)
	}
	if done, err := e.m.markDone(t.Context(), staffRoom, id, discord.User{ID: staff}); done || !errors.Is(err, fail) {
		t.Errorf("Done %v, %v", done, err)
	}
	if h := e.m.Health(t.Context()); len(h.Problems) != 1 {
		t.Errorf("health %+v", h)
	}
	// An answer that sends nothing doesn't clear it; a report that arrives does.
	if got := e.report(anna, scam(), ""); got != "You already reported this." || len(e.m.Health(t.Context()).Problems) != 1 {
		t.Errorf("answer %q, health %+v", got, e.m.Health(t.Context()))
	}
	on = false
	if got := e.report(ben, scam(), ""); got != "Sent to staff." || len(e.m.Health(t.Context()).Problems) != 0 {
		t.Errorf("answer %q, health %+v", got, e.m.Health(t.Context()))
	}
}

// TestPostDeleted: a post staff delete just before a report joins it is made anew.
func TestPostDeleted(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.report(anna, scam(), "")
	e.rest.Fail(discordtest.MethodUpdateMessage, discordtest.ErrUnknownMessage)
	if got := e.report(ben, scam(), ""); got != "Sent to staff." || len(e.rest.Created()) != 2 {
		t.Errorf("answer %q, %d posts", got, len(e.rest.Created()))
	}
}

// TestUnclearPost: a post without a clear answer may have arrived, so it counts.
func TestUnclearPost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rest.Fail(discordtest.MethodCreateMessage, errors.New("connection reset"))
	if got := e.slash(anna, author, "x"); got != "Not sent. Try later." || len(e.m.limits.posts) != 1 {
		t.Errorf("answer %q, %d posts counted", got, len(e.m.limits.posts))
	}
}

// TestSearched: a message's post is found among the last 100, not further back.
func TestSearched(t *testing.T) {
	t.Parallel()
	for newer, posts := range map[int]int{99: 1, 100: 2} {
		t.Run(strconv.Itoa(newer), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.report(anna, scam(), "")
			for i := range newer {
				e.rest.SetMessage(discord.Message{ID: snowflake.ID(1000 + i), ChannelID: staffRoom, Author: discord.User{ID: staff}})
			}
			e.report(ben, scam(), "")
			if got := len(e.rest.Created()); got != posts {
				t.Errorf("%d posts, want %d", got, posts)
			}
		})
	}
}

// TestNoPings: nothing but a new post with a role mentions anyone, said so in every message.
func TestNoPings(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	none := func(what string, am *discord.AllowedMentions) {
		t.Helper()
		if am == nil || len(am.Parse)+len(am.Roles)+len(am.Users) != 0 || am.RepliedUser {
			t.Errorf("%s: %+v", what, am)
		}
	}
	e.report(anna, scam(), "")
	e.report(ben, scam(), "")
	id := e.post().ID
	e.done(staff, id)
	e.done(staff2, id)
	for _, c := range e.rest.Calls() {
		if c.Message != nil {
			none(c.Method, c.Message.AllowedMentions)
		}
	}
	updated := e.rest.Updated()
	if len(updated) != 2 {
		t.Fatalf("%d edits, want 2", len(updated))
	}
	for _, u := range updated {
		none("edit", u.Update.AllowedMentions)
	}
	for _, u := range e.rest.Edits() {
		none("answer", u.AllowedMentions)
	}
	got := e.press(anna, written(reported, anna, "x", nil))
	if mc, ok := got[0].Data.(discord.MessageCreate); !ok {
		t.Errorf("refusal %+v", got[0])
	} else {
		none("refusal", mc.AllowedMentions)
	}
}

// TestDoneBare: a post whose embeds staff removed is finished all the same, and once.
func TestDoneBare(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.report(anna, scam(), "")
	bare := e.post()
	bare.Embeds = nil
	e.rest.SetMessage(bare)
	for i, want := range []bool{true, false} {
		if done, err := e.m.markDone(t.Context(), staffRoom, bare.ID, discord.User{ID: staff, Username: "s"}); done != want || err != nil {
			t.Errorf("Done %d: %v, %v", i+1, done, err)
		}
	}
	post := e.post()
	if want := fmt.Sprintf("Done: <@%d> s, %s", staff, discordfmt.Relative(e.clk.Now())); post.Content != want || isOpen(&post) || len(labels(&post)) != 2 {
		t.Errorf("post %q, buttons %v", post.Content, labels(&post))
	}
}

// TestTimeLimits: a stuck Discord holds a report or a Done 20 seconds, a member's lookup 2.
func TestTimeLimits(t *testing.T) {
	t.Parallel()
	about := func(user snowflake.ID) *subject {
		return &subject{user: user, message: &message{id: reported, channel: general}}
	}
	for name, tt := range map[string]struct {
		block string
		do    func(ctx context.Context, m *Module) bool // whether it failed as it should
		want  time.Duration
	}{
		"report": {discordtest.MethodCreateMessage, func(ctx context.Context, m *Module) bool {
			got := m.send(ctx, about(author), discord.User{ID: anna}, "")
			return got.English() == "Not sent. Try later."
		}, 20 * time.Second},
		"Done": {discordtest.MethodGetMessage, func(ctx context.Context, m *Module) bool {
			_, err := m.markDone(ctx, staffRoom, 1, discord.User{ID: staff})
			return errors.Is(err, context.DeadlineExceeded)
		}, 20 * time.Second},
		"lookup": {discordtest.MethodGetMember, func(ctx context.Context, m *Module) bool {
			_, got := m.admit(ctx, about(gone), anna)
			return got.English() == "Not sent. Try later."
		}, 2 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := english(t)
			synctest.Test(t, func(t *testing.T) {
				e := newEnvIn(t, p)
				e.rest.Block(tt.block)
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute) // ends the test without the module's limit
				defer cancel()
				start := time.Now()
				if !tt.do(ctx, e.m) {
					t.Error("didn't fail as it should")
				}
				if got := time.Since(start); got != tt.want {
					t.Errorf("took %s, want %s", got, tt.want)
				}
			})
		})
	}
}

// TestForgetJob: the host's job empties what is over without another report.
func TestForgetJob(t *testing.T) {
	t.Parallel()
	p := english(t)
	synctest.Test(t, func(t *testing.T) {
		e := newEnvIn(t, p)
		e.open(anna, scam())
		e.clk.Advance(copyAge)
		time.Sleep(forgetEvery)
		synctest.Wait()
		if n, c := len(e.m.limits.sent), len(e.m.copies.list); n != 0 || c != 0 {
			t.Errorf("%d members and %d copies kept", n, c)
		}
	})
}

// TestNoTurn: a report that can't get the lock in time isn't sent.
func TestNoTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if err := e.m.lock.Acquire(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := e.m.send(ctx, &subject{user: author}, discord.User{ID: anna}, ""); got.English() != "Not sent. Try later." || len(e.rest.Calls()) != 0 {
		t.Errorf("answer %q, calls %v", got.English(), e.rest.Methods())
	}
}

func TestLogHoldsNoContent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	msg := written(reported, author, "secret-text", nil)
	e.report(anna, msg, "secret-reason")
	e.report(ben, msg, "secret-reason")
	e.done(staff, e.post().ID)
	e.slash(anna, author, "secret-reason")
	e.rest.Fail(discordtest.MethodCreateMessage, errors.New("down"))
	e.slash(ben, author, "secret-reason")
	got := e.log.String()
	if !strings.Contains(got, "report posted") || !strings.Contains(got, "report not sent") {
		t.Fatalf("log %s", got)
	}
	for _, s := range []string{"secret", anna.String(), ben.String(), name(anna), name(author)} {
		if strings.Contains(got, s) {
			t.Errorf("%q in the log:\n%s", s, got)
		}
	}
}

func TestLinkable(t *testing.T) {
	t.Parallel()
	for origin, want := range map[string]string{"": "", "http://localhost:8080": "", page: page} {
		if got := linkable(origin); got != want {
			t.Errorf("%q: %q", origin, got)
		}
	}
}

func TestHealth(t *testing.T) { //nolint:paralleltest // writes or reads the one golden file
	report := func(set Settings, change func(e *env)) core.Health {
		e := newEnv(t)
		e.set.Set(set)
		if change != nil {
			change(e)
		}
		return e.m.Health(t.Context())
	}
	ok := Settings{Channel: staffRoom, Role: pingRole}
	healthtest.Golden(t, []healthtest.Case{
		{Name: "ok", Health: report(ok, func(e *env) {
			e.client.Caches.AddRole(discord.Role{ID: pingRole, GuildID: guild, Mentionable: true})
		})},
		{Name: "no channel", Health: report(Settings{}, nil)},
		{Name: "deleted channel", Health: report(Settings{Channel: 5}, nil)},
		{Name: "public channel", Health: report(Settings{Channel: openRoom}, nil)},
		{Name: "missing permission", Health: report(Settings{Channel: mutedRoom}, nil)},
		{Name: "role not pingable", Health: report(ok, nil)},
		{Name: "deleted role", Health: report(Settings{Channel: staffRoom, Role: 5}, nil)},
		{Name: "last report not sent", Health: report(Settings{Channel: staffRoom}, func(e *env) { e.m.failed.Store(true) })},
		{Name: "server not cached", Health: report(ok, func(e *env) { e.client.Caches.RemoveGuild(guild) })},
	})
}

func TestPrivatePseudo(t *testing.T) {
	t.Parallel()
	e := newEnvIn(t, i18ntest.Pseudo(t))
	i18ntest.NoEnglish(t, refusal(t, e.press(anna, written(reported, anna, "x", nil))), e.report(anna, scam(), ""))
	got := e.press(ben, scam())
	modal, ok := got[0].Data.(discord.ModalCreate)
	if !ok {
		t.Fatalf("responses %+v", got)
	}
	label, ok := modal.Components[0].(discord.LabelComponent)
	if !ok {
		t.Fatalf("modal %+v", modal)
	}
	i18ntest.NoEnglish(t, modal.Title, label.Label)
}

func TestPermissions(t *testing.T) {
	t.Parallel()
	const want = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionEmbedLinks | discord.PermissionReadMessageHistory
	if Permissions != want {
		t.Errorf("permissions %s", Permissions)
	}
}
