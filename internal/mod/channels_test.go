package mod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// The tests' channels. In noManage and noView the staff role is denied what the name says.
const (
	general       = snowflake.ID(1215000000000000101)
	noManage      = snowflake.ID(1215000000000000102) // Manage Messages, Manage Channels and Manage Threads
	noView        = snowflake.ID(1215000000000000103)
	forum         = snowflake.ID(1215000000000000104)
	news          = snowflake.ID(1215000000000000105)
	voice         = snowflake.ID(1215000000000000106)
	voiceShut     = snowflake.ID(1215000000000000107) // no Connect
	category      = snowflake.ID(1215000000000000108)
	botShut       = snowflake.ID(1215000000000000109) // the bot lacks Manage Messages and Manage Channels
	thread        = snowflake.ID(1215000000000000111) // of general
	threadShut    = snowflake.ID(1215000000000000112) // of noManage
	threadHidden  = snowflake.ID(1215000000000000113) // of noView
	private       = snowflake.ID(1215000000000000114) // of general
	privateShut   = snowflake.ID(1215000000000000115) // private, of noThreads
	noThreads     = snowflake.ID(1215000000000000116) // no Manage Threads
	threadOrphan  = snowflake.ID(1215000000000000117) // its parent isn't cached
	threadOld     = snowflake.ID(1215000000000000118) // of general, archived
	threadSilent  = snowflake.ID(1215000000000000119) // of noThreads
	elsewhere     = snowflake.ID(1215000000000000120) // another server's
	stage         = snowflake.ID(1215000000000000121)
	media         = snowflake.ID(1215000000000000122)
	botBlind      = snowflake.ID(1215000000000000123) // the bot lacks Read Message History
	threadLog     = snowflake.ID(1215000000000000124) // of modLog
	missingParent = snowflake.ID(1215000000000000199)
)

// channelJSON are the test channels as Discord sends them.
func channelJSON(id snowflake.ID) string {
	deny := func(role snowflake.ID, p discord.Permissions) string {
		return fmt.Sprintf(`[{"id":"%d","type":0,"allow":"0","deny":"%d"}]`, role, p)
	}
	ch := func(kind int, name, overwrites string) string {
		return fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","name":%q,"position":%d,"rate_limit_per_user":7,"permission_overwrites":%s}`,
			id, kind, discordtest.GuildID, name, id%100, overwrites)
	}
	th := func(kind int, name string, parent snowflake.ID, archived bool) string {
		return fmt.Sprintf(`{"id":"%d","type":%d,"guild_id":"%d","name":%q,"parent_id":"%d","rate_limit_per_user":9,
			"thread_metadata":{"archived":%t}}`,
			id, kind, discordtest.GuildID, name, parent, archived)
	}
	manage := discord.PermissionManageMessages | discord.PermissionManageChannels
	switch id {
	case general:
		return ch(0, "general", "[]")
	case noManage:
		return ch(0, "no-manage", deny(staffRole, manage|discord.PermissionManageThreads))
	case noView:
		return ch(0, "no-view", deny(staffRole, discord.PermissionViewChannel))
	case forum:
		return ch(15, "forum", "[]")
	case media:
		return ch(16, "media", "[]")
	case news:
		return ch(5, "news", "[]")
	case voice:
		return ch(2, "voice", "[]")
	case stage:
		return ch(13, "stage", "[]")
	case voiceShut:
		return ch(2, "voice-shut", deny(discordtest.GuildID, discord.PermissionConnect))
	case category:
		return ch(4, "category", "[]")
	case botShut:
		return ch(0, "bot-shut", deny(botRole, manage))
	case botBlind:
		return ch(0, "bot-blind", deny(botRole, discord.PermissionReadMessageHistory))
	case threadLog:
		return th(11, "thread-log", modLog, false)
	case noThreads:
		return ch(0, "no-threads", deny(staffRole, discord.PermissionManageThreads))
	case modLog:
		return ch(0, "mod-log", "[]")
	case thread:
		return th(11, "thread", general, false)
	case threadShut:
		return th(11, "thread-shut", noManage, false)
	case threadHidden:
		return th(11, "thread-hidden", noView, false)
	case threadSilent:
		return th(11, "thread-silent", noThreads, false)
	case private:
		return th(12, "private", general, false)
	case privateShut:
		return th(12, "private-shut", noThreads, false)
	case threadOrphan:
		return th(11, "orphan", missingParent, false)
	case threadOld:
		return th(11, "old", general, true)
	default:
		return fmt.Sprintf(`{"id":"%d","type":0,"guild_id":"5","name":"elsewhere","permission_overwrites":[]}`, id)
	}
}

// newChannelEnv is newEnvWith and the test channels, cached but threadOld: the cache holds no
// archived thread. So are staff and the owner. @everyone has Connect.
func newChannelEnv(t *testing.T, o envOpts) testEnv {
	t.Helper()
	e := newEnvWith(t, o)
	e.client.Caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID, Permissions: discord.PermissionConnect |
		discord.PermissionViewChannel})
	for _, id := range []snowflake.ID{
		general, noManage, noView, forum, media, news, voice, stage, voiceShut, category, botShut, noThreads, modLog, thread, threadShut,
		threadHidden, threadSilent, private, privateShut, threadOrphan, elsewhere, botBlind, threadLog,
	} {
		e.cacheChannel(channelJSON(id))
	}
	for user, roles := range map[snowflake.ID][]snowflake.ID{staffID: {staffRole}, ownerID: nil} {
		e.client.Caches.AddMember(discord.Member{User: discord.User{ID: user}, GuildID: discordtest.GuildID, RoleIDs: roles})
	}
	return e
}

// cacheChannel caches a channel, as Discord sends it.
func (e testEnv) cacheChannel(data string) {
	var c discord.UnmarshalChannel
	if err := json.Unmarshal([]byte(data), &c); err != nil {
		panic(err) //nolint:forbidigo // a broken test fixture
	}
	ch, ok := c.Channel.(discord.GuildChannel)
	if !ok {
		panic("no server channel: " + data) //nolint:forbidigo // a broken test fixture
	}
	e.client.Caches.AddChannel(ch)
}

// place is the cached channel id as a place.
func (e testEnv) place(t *testing.T, id snowflake.ID) place {
	t.Helper()
	ch, ok := e.mod.channel(id)
	if !ok {
		t.Fatalf("channel %d not cached", id)
	}
	p, err := e.mod.placeOf(ch, false)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// interactionAt is a command's or a press's envelope: sent at at, in ch.
func interactionAt(kind int, ch snowflake.ID, at time.Time, data string, user snowflake.ID, roles ...snowflake.ID) string {
	return fmt.Sprintf(`{"type":%d,"id":"%d","application_id":"2","token":"t","guild_id":"%d","channel_id":"%d","channel":%s,"member":%s,
		"message":{"id":"9","channel_id":"%d"},"data":%s}`,
		kind, snowflake.New(at), discordtest.GuildID, ch, channelJSON(ch), memberJSON(user, roles...), ch, data)
}

type commandBy = func(c *bot.Client, user snowflake.ID, roles ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses)

// inChannel is a command used in general with opts, a comma-separated list of JSON options.
func inChannel(name, opts string) commandBy {
	return func(c *bot.Client, user snowflake.ID, roles ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
		return commandIn(c, general, name, opts, testNow(), user, roles...)
	}
}

func commandIn(c *bot.Client, ch snowflake.ID, name, opts string, at time.Time, user snowflake.ID, roles ...snowflake.ID,
) (*events.InteractionCreate, *discordtest.Responses) {
	resolved := map[string]json.RawMessage{}
	for _, id := range []snowflake.ID{
		general, noManage, noView, forum, media, news, voice, stage, voiceShut, category, botShut, noThreads, thread, private, threadOld,
	} {
		resolved[id.String()] = json.RawMessage(channelJSON(id))
	}
	chans, err := json.Marshal(resolved)
	if err != nil {
		panic(err) //nolint:forbidigo // a broken test fixture
	}
	return discordtest.Slash(c, interactionAt(2, ch, at, fmt.Sprintf(`{"type":1,"id":"4","name":%q,"options":[%s],"resolved":{"channels":%s}}`,
		name, opts, chans), user, roles...))
}

func purgeHereIn(c *bot.Client, ch, message snowflake.ID, at time.Time, user snowflake.ID, roles ...snowflake.ID,
) (*events.InteractionCreate, *discordtest.Responses) {
	return discordtest.Interaction(c, interactionAt(2, ch, at, fmt.Sprintf(`{"type":3,"id":"4","name":"Purge to here","target_id":"%d",
		"resolved":{"messages":{"%d":{"id":"%d","channel_id":"%d","author":{"id":"7","username":"x"}}}}}`, message, message, message, ch),
		user, roles...))
}

func purgeHereBy(c *bot.Client, user snowflake.ID, roles ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
	return purgeHereIn(c, general, 1, testNow(), user, roles...)
}

func pressIn(c *bot.Client, ch snowflake.ID, customID string, at time.Time, user snowflake.ID, roles ...snowflake.ID,
) (*events.InteractionCreate, *discordtest.Responses) {
	return discordtest.Interaction(c, interactionAt(3, ch, at, fmt.Sprintf(`{"component_type":2,"custom_id":%q}`, customID), user, roles...))
}

// purgeArgs are /purge's options, unset ones left out.
type purgeArgs struct {
	count                         int
	member                        snowflake.ID
	only, contains, before, after string
}

func (a purgeArgs) json() string {
	var out []string
	if a.count != 0 {
		out = append(out, fmt.Sprintf(`{"type":4,"name":"count","value":%d}`, a.count))
	}
	if a.member != 0 {
		out = append(out, fmt.Sprintf(`{"type":6,"name":"member","value":"%d"}`, a.member))
	}
	for _, o := range [][2]string{{"only", a.only}, {"contains", a.contains}, {"before", a.before}, {"after", a.after}} {
		if o[1] != "" {
			out = append(out, fmt.Sprintf(`{"type":3,"name":%q,"value":%q}`, o[0], o[1]))
		}
	}
	return strings.Join(out, ",")
}

// purgeIn runs /purge in ch by staff, and returns what it answered in the end.
func (e testEnv) purgeIn(t *testing.T, ch snowflake.ID, a purgeArgs) string {
	t.Helper()
	ev, _ := commandIn(e.client, ch, "purge", a.json(), testNow(), staffID, staffRole)
	e.host.OnEvent(ev)
	return e.lastAnswer(t)
}

// lastAnswer is the text of the last edit of an interaction's answer.
func (e testEnv) lastAnswer(t *testing.T) string {
	t.Helper()
	edits := e.rest.Edits()
	if len(edits) == 0 || edits[len(edits)-1].Content == nil {
		t.Fatalf("answers = %+v, want one with text", edits)
	}
	return *edits[len(edits)-1].Content
}

// lastToken is the preview token of the last answer's button, and its custom ID; "" without one.
func (e testEnv) lastButton(t *testing.T) string {
	t.Helper()
	edits := e.rest.Edits()
	if len(edits) == 0 || edits[len(edits)-1].Components == nil {
		return ""
	}
	for _, c := range *edits[len(edits)-1].Components {
		if row, ok := c.(discord.ActionRowComponent); ok {
			for _, b := range row.Components {
				if button, ok := b.(discord.ButtonComponent); ok {
					return button.CustomID
				}
			}
		}
	}
	return ""
}

// deleted are the messages Discord was asked to delete, by chunk; a lone delete is a chunk of one.
func (e testEnv) deleted() [][]snowflake.ID {
	var out [][]snowflake.ID
	bulks := e.rest.BulkDeletes()
	for _, c := range e.rest.Calls() {
		switch c.Method {
		case discordtest.MethodDeleteMessage:
			out = append(out, []snowflake.ID{c.MessageID})
		case discordtest.MethodBulkDeleteMessages:
			out = append(out, bulks[0].MessageIDs)
			bulks = bulks[1:]
		}
	}
	return out
}

// ago is the ID of a message sent d before testNow.
func ago(d time.Duration) snowflake.ID { return snowflake.New(testNow().Add(-d)) }

// fill puts n ordinary messages in ch, a second apart, the newest a second old, and returns their
// IDs, newest first.
func (e testEnv) fill(ch snowflake.ID, n int) []snowflake.ID {
	ids := make([]snowflake.ID, n)
	for i := range ids {
		ids[i] = ago(time.Duration(i+1) * time.Second)
		e.rest.SetMessage(discord.Message{ID: ids[i], ChannelID: ch, Author: discord.User{ID: memberID}, Content: "hi"})
	}
	return ids
}

// actionRows are the recorded channel actions, newest first.
func (e testEnv) actionRows(t *testing.T) []channelAction {
	t.Helper()
	out, err := listActions(t.Context(), e.pool, discordtest.GuildID, actionFilter{limit: 100}, visibility{all: true})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// row is the only one.
func (e testEnv) row(t *testing.T) channelAction {
	t.Helper()
	all := e.actionRows(t)
	if len(all) != 1 {
		t.Fatalf("%d channel actions, want one: %+v", len(all), all)
	}
	return all[0]
}

// modPosts are the mod log's posts, each embed's title and fields on a line.
func (e testEnv) modPosts(t *testing.T) []string {
	t.Helper()
	e.posts.Flush(t.Context())
	var out []string
	created := e.rest.Created()
	for i := range created {
		c := &created[i]
		if c.ChannelID != modLog {
			continue
		}
		for j := range c.Message.Embeds {
			em := &c.Message.Embeds[j]
			line := em.Title
			for _, f := range em.Fields {
				line += " | " + f.Name + ": " + f.Value
			}
			if em.Footer != nil {
				line += " | " + em.Footer.Text
			}
			out = append(out, line)
		}
	}
	return out
}

// TestPurgeFilters: what each filter and their combinations take, newest first; never a pinned
// message, a system message Discord keeps, one that came after the command, or one outside the
// bounds.
func TestPurgeFilters(t *testing.T) {
	t.Parallel()
	webhook := snowflake.ID(77)
	at := func(n int) snowflake.ID { return ago(time.Duration(n) * time.Minute) }
	text := func(user snowflake.ID, content string) discord.Message {
		return discord.Message{Author: discord.User{ID: user}, Content: content}
	}
	forward := func(m discord.PartialMessage) discord.Message {
		return discord.Message{Author: discord.User{ID: memberID}, MessageSnapshots: []discord.MessageSnapshot{{Message: m}}}
	}
	pinned, kept, joined := text(memberID, "secret"), text(memberID, "secret"), text(memberID, "")
	pinned.Pinned, kept.Type, joined.Type = true, discord.MessageTypeRecipientAdd, discord.MessageTypeUserJoin
	file := text(memberID, "")
	file.Attachments = []discord.Attachment{{ID: 1}}
	hook := discord.Message{WebhookID: &webhook, Author: discord.User{ID: webhook}, Content: "deploy"}
	seed := map[int]discord.Message{
		-1: text(memberID, "after the command"),
		1:  text(memberID, "hello"),
		2:  {Author: discord.User{ID: 8, Bot: true}, Content: "beep"},
		3:  hook,
		4:  text(staffID, "see HTTPS://example.org"),
		5:  file,
		6:  pinned,
		7:  kept,
		8:  forward(discord.PartialMessage{Content: "join discord.gg/abc for the Secret"}),
		9:  forward(discord.PartialMessage{Attachments: []discord.Attachment{{ID: 2}}}),
		10: text(staffID, "a SECRET thing"),
		11: joined,
		12: text(memberID, "http not a link: discord.com, secret%_"),
	}
	link := fmt.Sprintf("https://discord.com/channels/%d/%d/%d", discordtest.GuildID, general, at(4))
	for _, tt := range []struct {
		name string
		args purgeArgs
		want []int
	}{
		{"count", purgeArgs{count: 3}, []int{1, 2, 3}},
		{"count past the end", purgeArgs{count: 500}, []int{1, 2, 3, 4, 5, 8, 9, 10, 11, 12}},
		{"one", purgeArgs{count: 1}, []int{1}},
		{"member", purgeArgs{count: 500, member: staffID}, []int{4, 10}},
		{"member not in the server", purgeArgs{count: 500, member: webhook}, []int{3}},
		{"count of a member's", purgeArgs{count: 2, member: memberID}, []int{1, 5}},
		{"bots", purgeArgs{count: 500, only: "bots"}, []int{2, 3}},
		{"links", purgeArgs{count: 500, only: "links"}, []int{4, 8}},
		{"attachments", purgeArgs{count: 500, only: "attachments"}, []int{5, 9}},
		{"contains", purgeArgs{count: 500, contains: "sEcret"}, []int{8, 10, 12}},
		{"contains taken literally", purgeArgs{count: 500, contains: "t%_"}, []int{12}},
		{"member and contains", purgeArgs{count: 500, member: staffID, contains: "secret"}, []int{10}},
		{"links and contains", purgeArgs{count: 500, only: "links", contains: "secret"}, []int{8}},
		{"before", purgeArgs{count: 2, before: at(3).String()}, []int{4, 5}},
		{"after", purgeArgs{after: at(4).String()}, []int{1, 2, 3}},
		{"after, a link", purgeArgs{after: " " + link + " "}, []int{1, 2, 3}},
		{"after, by a filter", purgeArgs{after: at(10).String(), member: memberID}, []int{1, 5, 8, 9}},
		{"count and after", purgeArgs{count: 1, after: at(4).String()}, []int{1}},
		{"before and after", purgeArgs{before: at(2).String(), after: at(8).String()}, []int{3, 4, 5}},
		{"before a message after the command", purgeArgs{count: 1, before: at(-1).String()}, []int{1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newChannelEnv(t, envOpts{})
			for n, m := range seed {
				m.ID, m.ChannelID = at(n), general
				e.rest.SetMessage(m)
			}
			answer := e.purgeIn(t, general, tt.args)
			want := make([]snowflake.ID, 0, len(tt.want))
			for _, n := range tt.want {
				want = append(want, at(n))
			}
			if got := slices.Concat(e.deleted()...); !reflect.DeepEqual(got, want) {
				t.Errorf("deleted %v, want %v", got, want)
			}
			if w := fmt.Sprintf("Purge: %d deleted.", len(want)); answer != w {
				t.Errorf("answer %q, want %q", answer, w)
			}
			if r := e.row(t); r.state != StateDone || r.details.Purge.Deleted != len(want) || r.details.Purge.Newest != want[0] ||
				r.details.Purge.Oldest != want[len(want)-1] {
				t.Errorf("row %+v %+v", r, r.details.Purge)
			}
		})
	}
}

// TestPurgeRefusals: what a purge refuses, without deleting or recording anything.
func TestPurgeRefusals(t *testing.T) {
	t.Parallel()
	other := fmt.Sprintf("https://discord.com/channels/%d/%d/5", discordtest.GuildID, noManage)
	for _, tt := range []struct {
		name string
		args purgeArgs
		want string
	}{
		{"no bound", purgeArgs{member: memberID}, "Count or After needed."},
		{"only before", purgeArgs{before: ago(time.Second).String()}, "Count or After needed."},
		{"count too low", purgeArgs{count: -1}, "Count: 1 to 500."},
		{"count too high", purgeArgs{count: 501}, "Count: 1 to 500."},
		{"an unknown kind", purgeArgs{count: 1, only: "polls"}, "Only: invalid."},
		{"blank text", purgeArgs{count: 1, contains: "  "}, "Contains: 1 to 100 characters."},
		{"long text", purgeArgs{count: 1, contains: strings.Repeat("é", 101)}, "Contains: 1 to 100 characters."},
		{"after isn't a message", purgeArgs{after: "yesterday"}, "After: not a message link or ID."},
		{"before is 0", purgeArgs{count: 1, before: "0"}, "Before: not a message link or ID."},
		{"another channel's link", purgeArgs{after: other}, "After: another channel."},
		{"another server's link", purgeArgs{count: 1, before: "https://discord.com/channels/5/6/7"}, "Before: another channel."},
		{"a member's ID", purgeArgs{after: memberID.String()}, "After: message not found."},
		{"nothing there", purgeArgs{count: 5, member: 12345}, "No messages."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newChannelEnv(t, envOpts{})
			e.fill(general, 3)
			if got := e.purgeIn(t, general, tt.args); got != tt.want {
				t.Errorf("answer %q, want %q", got, tt.want)
			}
			if d, r := e.deleted(), e.actionRows(t); len(d) != 0 || len(r) != 0 {
				t.Errorf("deleted %v, rows %+v", d, r)
			}
		})
	}
}

// TestPurgeEnds: what ends a search before its count: the age Discord deletes in bulk, less the
// margin, and the most messages read.
func TestPurgeEnds(t *testing.T) {
	t.Parallel()
	edge := 14*24*time.Hour - 15*time.Minute
	t.Run("age", func(t *testing.T) {
		t.Parallel()
		e := newChannelEnv(t, envOpts{})
		for _, d := range []time.Duration{edge - time.Second, edge, edge + time.Millisecond, edge + time.Hour} {
			e.rest.SetMessage(discord.Message{ID: ago(d), ChannelID: general})
		}
		if got := e.purgeIn(t, general, purgeArgs{count: 4}); got != "Purge: 2 deleted. Older than 14 days: kept." {
			t.Errorf("answer %q", got)
		}
		if got := e.deleted(); !reflect.DeepEqual(got, [][]snowflake.ID{{ago(edge - time.Second), ago(edge)}}) {
			t.Errorf("deleted %v", got)
		}
	})
	t.Run("only old ones", func(t *testing.T) {
		t.Parallel()
		e := newChannelEnv(t, envOpts{})
		e.rest.SetMessage(discord.Message{ID: ago(edge + time.Hour), ChannelID: general})
		if got := e.purgeIn(t, general, purgeArgs{count: 4}); got != "No messages. Older than 14 days: kept." {
			t.Errorf("answer %q", got)
		}
	})
	t.Run("scan", func(t *testing.T) {
		t.Parallel()
		e := newChannelEnv(t, envOpts{})
		ids := e.fill(general, 1001)
		for _, id := range []snowflake.ID{ids[999], ids[1000]} { // the last one read, and the first one not
			e.rest.SetMessage(discord.Message{ID: id, ChannelID: general, Author: discord.User{ID: staffID}})
		}
		if got := e.purgeIn(t, general, purgeArgs{count: 5, member: staffID}); got != "Purge: 1 deleted. Scanned: 1,000." {
			t.Errorf("answer %q", got)
		}
		if got := e.deleted(); !reflect.DeepEqual(got, [][]snowflake.ID{{ids[999]}}) {
			t.Errorf("deleted %v, want %v", got, ids[999])
		}
	})
	t.Run("a forum post keeps its opening message", func(t *testing.T) {
		t.Parallel()
		e := newChannelEnv(t, envOpts{})
		post := ago(time.Hour) // of its age, or the 14 days would keep the message
		e.cacheChannel(strings.Replace(channelJSON(thread), thread.String(), post.String(), 1))
		reply := ago(time.Minute)
		for _, id := range []snowflake.ID{post, reply} {
			e.rest.SetMessage(discord.Message{ID: id, ChannelID: post})
		}
		p := e.place(t, post)
		mem, err := core.MemberFromCache(e.client.Caches, discordtest.GuildID, ownerID, nil)
		if err != nil {
			t.Fatal(err)
		}
		n := 5
		plan, r, err := e.mod.preparePurge(t.Context(), Actor{Member: mem}, p, purgeOptions{Count: &n})
		if err != nil || refused(r) || !slices.Equal(plan.ids, []snowflake.ID{reply}) {
			t.Errorf("picked %v, want only the reply %d (%v %v)", plan.ids, reply, r, err)
		}
	})
}

// TestChunks: chunks of at most 100, together everything once and in order, and none of one message
// unless it is the only one.
func TestChunks(t *testing.T) {
	t.Parallel()
	for n, want := range map[int][]int{
		1: {1}, 2: {2}, 100: {100}, 101: {51, 50}, 150: {75, 75}, 199: {100, 99}, 200: {100, 100}, 201: {100, 51, 50}, 500: {100, 100, 100, 100, 100},
	} {
		ids := make([]snowflake.ID, n)
		for i := range ids {
			ids[i] = snowflake.ID(i + 1)
		}
		got := chunks(ids)
		sizes := make([]int, 0, len(got))
		for _, c := range got {
			sizes = append(sizes, len(c))
		}
		if !reflect.DeepEqual(sizes, want) || !reflect.DeepEqual(slices.Concat(got...), ids) {
			t.Errorf("%d: chunks of %v, want %v", n, sizes, want)
		}
	}
}

// TestPurgeStops: a purge that fails keeps what it did, says so and says no more than Discord
// confirmed; its row and its post tell the same.
func TestPurgeStops(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name          string
		nth           int // the bulk delete that fails
		err           error
		answer        string
		state, cause  string
		unclear       bool
		deleted, sent int
		result        string
	}{
		{
			"permission lost halfway", 3, refusal(rest.JSONErrorCodeLackPermissionsToPerformAction),
			"Purge: 200 of 340 deleted: missing permissions.", StatePartial, "permissions", false, 200, 3, "200 of 340 deleted: missing permissions",
		},
		{
			"refused at once", 1, refusal(rest.JSONErrorCodeMissingAccess),
			"Purge failed: missing permissions.", StateFailed, "permissions", false, 0, 1, "Failed: missing permissions",
		},
		{
			"channel deleted", 2, discordtest.ErrUnknownChannel,
			"Purge: 100 of 340 deleted: channel deleted.", StatePartial, "unknown_channel", false, 100, 2, "100 of 340 deleted: channel deleted",
		},
		{
			"rate limited", 2, discordError(http.StatusTooManyRequests, 0),
			"Purge: 100 of 340 deleted: rate limited.", StatePartial, "rate_limited", false, 100, 2, "100 of 340 deleted: rate limited",
		},
		{
			"another refusal", 2, refusal(rest.JSONErrorCodeMessageTooOldToBulkDelete),
			"Purge: 100 of 340 deleted.", StatePartial, "other", false, 100, 2, "100 of 340 deleted",
		},
		{
			"no answer halfway", 3, errors.New("connection reset"),
			"Purge: 200 of 340 confirmed. No answer from Discord.", StatePartial, "", true, 200, 3, "200 of 340 confirmed, no answer from Discord",
		},
		{
			"no answer at once", 1, discordError(http.StatusBadGateway, 0),
			"Purge: 0 of 340 confirmed. No answer from Discord.", StatePartial, "", true, 0, 1, "0 of 340 confirmed, no answer from Discord",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newChannelEnv(t, envOpts{})
			ids := e.fill(general, 350)
			calls := 0
			e.rest.FailWhere(discordtest.MethodBulkDeleteMessages, tt.err, func(discordtest.Call) bool { calls++; return calls == tt.nth })
			e.purgeIn(t, general, purgeArgs{count: 340})
			got := e.press(t, general, e.lastButton(t))
			if got != tt.answer {
				t.Errorf("answer %q, want %q", got, tt.answer)
			}
			sent := e.deleted()
			if len(sent) != tt.sent || !reflect.DeepEqual(slices.Concat(sent...), ids[:len(slices.Concat(sent...))]) {
				t.Errorf("%d chunks sent, want %d", len(sent), tt.sent)
			}
			r := e.row(t)
			if r.state != tt.state || r.details.Cause != tt.cause || r.details.Unclear != tt.unclear || r.details.Purge.Deleted != tt.deleted ||
				r.details.Purge.Asked != 340 || r.finishedAt == nil {
				t.Errorf("row %+v %+v", r, r.details.Purge)
			}
			if posts := e.modPosts(t); len(posts) != 1 || !strings.Contains(posts[0], "| Result: "+tt.result) {
				t.Errorf("posts %q, want one with %q", posts, tt.result)
			}
		})
	}
	t.Run("a lone message gone already", func(t *testing.T) {
		t.Parallel()
		e := newChannelEnv(t, envOpts{})
		e.fill(general, 1)
		e.rest.Fail(discordtest.MethodDeleteMessage, discordtest.ErrUnknownMessage)
		if got := e.purgeIn(t, general, purgeArgs{count: 1}); got != "Purge: 1 deleted." {
			t.Errorf("answer %q", got)
		}
	})
}

// press presses the button customID in ch by staff at testNow, and returns the answer it ends in.
func (e testEnv) press(t *testing.T, ch snowflake.ID, customID string) string {
	t.Helper()
	return e.pressBy(t, ch, customID, staffID, staffRole)
}

func (e testEnv) pressBy(t *testing.T, ch snowflake.ID, customID string, user snowflake.ID, roles ...snowflake.ID) string {
	t.Helper()
	if customID == "" {
		t.Fatal("no button")
	}
	ev, got := pressIn(e.client, ch, customID, testNow(), user, roles...)
	e.host.OnEvent(ev)
	r := one(t, got)
	if r.Type == discord.InteractionResponseTypeCreateMessage {
		return ephemeralMessage(t, r).Content
	}
	mu, ok := r.Data.(discord.MessageUpdate)
	if !ok || mu.Components == nil || len(*mu.Components) != 0 || mu.Content != nil {
		t.Fatalf("press answered %+v, want the button gone and the text left", r)
	}
	return e.lastAnswer(t)
}

// TestPurgePreview: over 50 messages are shown first and deleted by the button: the ones shown and no
// other, once, for the member who asked and in that channel, within 10 minutes, and only while they
// still may.
func TestPurgePreview(t *testing.T) {
	t.Parallel()
	t.Run("50 without", func(t *testing.T) {
		t.Parallel()
		e := newChannelEnv(t, envOpts{})
		e.fill(general, 60)
		if got := e.purgeIn(t, general, purgeArgs{count: 50}); got != "Purge: 50 deleted." || e.lastButton(t) != "" {
			t.Errorf("answer %q, button %q", got, e.lastButton(t))
		}
	})
	t.Run("the messages shown", func(t *testing.T) {
		t.Parallel()
		e := newChannelEnv(t, envOpts{})
		ids := e.fill(general, 60)
		want := fmt.Sprintf("Delete 51 messages, <t:%d:f> to <t:%d:f>?", ids[50].Time().Unix(), ids[0].Time().Unix())
		if got := e.purgeIn(t, general, purgeArgs{count: 51}); got != want {
			t.Errorf("answer %q, want %q", got, want)
		}
		button := e.lastButton(t)
		if len(e.deleted()) != 0 || len(e.actionRows(t)) != 0 {
			t.Fatal("deleted before the press")
		}
		e.rest.SetMessage(discord.Message{ID: ago(-time.Minute), ChannelID: general}) // sent meanwhile
		for _, other := range []struct {
			name string
			ch   snowflake.ID
			user snowflake.ID
		}{{"another member", general, memberID}, {"another channel", thread, staffID}} {
			if got := e.pressBy(t, other.ch, button, other.user, staffRole); got != "Expired." {
				t.Errorf("%s: %q, want Expired.", other.name, got)
			}
		}
		if len(e.deleted()) != 0 {
			t.Fatal("deleted by another's press")
		}
		if got := e.press(t, general, button); got != "Purge: 51 deleted." {
			t.Errorf("press %q", got)
		}
		if got := slices.Concat(e.deleted()...); !reflect.DeepEqual(got, ids[:51]) {
			t.Errorf("deleted %v, want the 51 shown", got)
		}
		if got := e.press(t, general, button); got != "Expired." || e.lastAnswer(t) != "Purge: 51 deleted." {
			t.Errorf("second press %q, answer %q", got, e.lastAnswer(t))
		}
	})
	t.Run("expiry", func(t *testing.T) {
		t.Parallel()
		var past atomic.Int64
		e := newChannelEnv(t, envOpts{now: func() time.Time { return testNow().Add(time.Duration(past.Load())) }})
		e.fill(general, 60)
		e.purgeIn(t, general, purgeArgs{count: 51})
		past.Store(int64(10 * time.Minute))
		if got := e.press(t, general, e.lastButton(t)); got != "Expired." || len(e.deleted()) != 0 {
			t.Errorf("press %q", got)
		}
	})
	t.Run("permission lost meanwhile", func(t *testing.T) {
		t.Parallel()
		e := newChannelEnv(t, envOpts{})
		e.fill(general, 60)
		e.purgeIn(t, general, purgeArgs{count: 51})
		var ch discord.UnmarshalChannel
		if err := json.Unmarshal([]byte(strings.Replace(channelJSON(noManage), noManage.String(), general.String(), 1)), &ch); err != nil {
			t.Fatal(err)
		}
		changed, ok := ch.Channel.(discord.GuildChannel)
		if !ok {
			t.Fatalf("a %T", ch.Channel)
		}
		e.client.Caches.AddChannel(changed)
		if got := e.press(t, general, e.lastButton(t)); got != "Missing here: Manage Messages." || len(e.deleted()) != 0 || len(e.actionRows(t)) != 0 {
			t.Errorf("press %q, deleted %v", got, e.deleted())
		}
	})
}

// TestPreviewStore: the oldest of 51 previews makes room; expired ones go first.
func TestPreviewStore(t *testing.T) {
	t.Parallel()
	var s previewStore[purgePlan]
	now := testNow()
	plan := purgePlan{channel: general, ids: []snowflake.ID{1}}
	stale := s.put(staffID, general, plan, now.Add(-previewAge))
	first := s.put(staffID, general, plan, now)
	tokens := map[string]bool{stale: true, first: true}
	var second string
	for i := range maxPreviews - 1 {
		token := s.put(staffID, general, plan, now)
		if i == 0 {
			second = token
		}
		tokens[token] = true
	}
	if len(tokens) != maxPreviews+1 || len(s.list) != maxPreviews {
		t.Fatalf("%d tokens, %d kept", len(tokens), len(s.list))
	}
	s.put(staffID, general, plan, now)
	if _, ok := s.take(first, staffID, general, now); ok {
		t.Error("the oldest is still there")
	}
	if _, ok := s.take(second, staffID, general, now); !ok {
		t.Error("the second is gone")
	}
}

// TestPurgeToHere: the message and everything after it, always shown first; more than 500 refused.
func TestPurgeToHere(t *testing.T) {
	t.Parallel()
	here := func(t *testing.T, e testEnv, message snowflake.ID) string {
		t.Helper()
		ev, _ := purgeHereIn(e.client, general, message, testNow(), staffID, staffRole)
		e.host.OnEvent(ev)
		return e.lastAnswer(t)
	}
	t.Run("one", func(t *testing.T) {
		t.Parallel()
		e := newChannelEnv(t, envOpts{})
		ids := e.fill(general, 5)
		if got := here(t, e, ids[0]); !strings.HasPrefix(got, "Delete 1 message, ") {
			t.Errorf("answer %q", got)
		}
		if got := e.press(t, general, e.lastButton(t)); got != "Purge: 1 deleted." || !reflect.DeepEqual(e.deleted(), [][]snowflake.ID{ids[:1]}) {
			t.Errorf("press %q deleted %v", got, e.deleted())
		}
	})
	t.Run("500 and more", func(t *testing.T) {
		t.Parallel()
		e := newChannelEnv(t, envOpts{})
		ids := e.fill(general, 501)
		if got := here(t, e, ids[500]); got != "Over 500 messages." || e.lastButton(t) != "" {
			t.Errorf("501: answer %q", got)
		}
		if got := here(t, e, ids[499]); !strings.HasPrefix(got, "Delete 500 messages, ") {
			t.Errorf("500: answer %q", got)
		}
		e.press(t, general, e.lastButton(t))
		if got := slices.Concat(e.deleted()...); !reflect.DeepEqual(got, ids[:500]) {
			t.Errorf("deleted %d, want the 500", len(got))
		}
	})
}

// TestPlaces: who may act where. Everything is by the channel's own permissions, a thread's by its
// parent's; a private thread also takes Manage Threads, unless the command is used in it.
func TestPlaces(t *testing.T) {
	t.Parallel()
	const none = ""
	owner, admin, staff := []snowflake.ID(nil), []snowflake.ID{adminRole}, []snowflake.ID{staffRole}
	for _, tt := range []struct {
		name            string
		ch              snowflake.ID
		user            snowflake.ID
		roles           []snowflake.ID
		inside          bool
		purge, slowmode string
	}{
		{"text", general, staffID, staff, false, none, none},
		{"denied", noManage, staffID, staff, false, "Missing here: Manage Messages.", "Missing here: Manage Channels."},
		{"denied, the owner", noManage, ownerID, owner, false, none, none},
		{"denied, an Administrator", noManage, staffID, admin, false, none, none},
		{"hidden", noView, staffID, staff, false, "Missing here: View Channels.", "Missing here: View Channels."},
		{"no role that grants it", general, staffID, []snowflake.ID{bareMod}, false, "Missing here: Manage Messages.", "Missing here: Manage Channels."},
		{"the bot denied", botShut, staffID, staff, false, "Bot lacks Manage Messages here.", "Bot lacks Manage Channels here."},
		{"the bot denied, the owner", botShut, ownerID, owner, false, "Bot lacks Manage Messages here.", "Bot lacks Manage Channels here."},
		{"thread", thread, staffID, staff, false, none, none},
		{"thread, denied in its parent", threadShut, staffID, staff, true, "Missing here: Manage Messages.", "Missing here: Manage Threads."},
		{"thread, its parent hidden", threadHidden, staffID, staff, true, "Missing here: View Channels.", "Missing here: View Channels."},
		{"thread, no Manage Threads", threadSilent, staffID, staff, false, none, "Missing here: Manage Threads."},
		{"private thread", private, staffID, staff, false, none, none},
		{"private thread from outside, no Manage Threads", privateShut, staffID, staff, false, "Missing here: Manage Threads.", "Missing here: Manage Threads."},
		{"private thread from inside, no Manage Threads", privateShut, staffID, staff, true, none, "Missing here: Manage Threads."},
		{"private thread from outside, the owner", privateShut, ownerID, owner, false, none, none},
		{"voice", voice, staffID, staff, false, none, none},
		{"stage", stage, staffID, staff, false, none, none},
		{"voice, no Connect", voiceShut, staffID, staff, false, "Missing here: Connect.", "Missing here: Connect."},
		{"voice, no Connect for the bot", voiceShut, ownerID, owner, false, "Bot lacks Connect here.", "Bot lacks Connect here."},
		{"forum", forum, staffID, staff, false, "No messages here.", none},
		{"media", media, staffID, staff, false, "No messages here.", none},
		{"news", news, staffID, staff, false, none, "No slowmode here."},
		{"category", category, staffID, staff, false, "No messages here.", "No slowmode here."},
		{"log channel", modLog, ownerID, owner, false, "Log channel.", none},
		{"thread of a log channel", threadLog, ownerID, owner, true, "Log channel.", none},
		{"the bot without the history", botBlind, staffID, staff, false, "Bot lacks Read Message History here.", none},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newChannelEnv(t, envOpts{})
			ch, ok := e.mod.channel(tt.ch)
			if !ok {
				t.Fatal("not cached")
			}
			p, err := e.mod.placeOf(ch, tt.inside)
			if err != nil {
				t.Fatal(err)
			}
			mem, err := core.MemberFromCache(e.client.Caches, discordtest.GuildID, tt.user, &discord.Member{RoleIDs: tt.roles})
			if err != nil {
				t.Fatal(err)
			}
			a, en := Actor{Member: mem}, e.mod.locales.ForServer()
			for _, c := range []struct {
				name string
				want string
				fn   func(Actor, place) (core.Msg, error)
			}{{"purge", tt.purge, e.mod.purgeRefusal}, {"slowmode", tt.slowmode, e.mod.slowmodeRefusal}} {
				r, err := c.fn(a, p)
				if err != nil {
					t.Fatal(err)
				}
				got := none
				if refused(r) {
					got = en.Text(r)
				}
				if got != c.want {
					t.Errorf("%s: %q, want %q", c.name, got, c.want)
				}
			}
		})
	}
}

// TestPurgeInThread: /purge in a thread is refused by its parent's permissions, whatever the
// interaction says, and one whose parent isn't cached deletes nothing.
func TestPurgeInThread(t *testing.T) {
	t.Parallel()
	e := newChannelEnv(t, envOpts{})
	for _, ch := range []snowflake.ID{threadShut, threadHidden, threadOrphan} {
		e.fill(ch, 3)
	}
	if got := e.purgeIn(t, threadShut, purgeArgs{count: 1}); got != "Missing here: Manage Messages." {
		t.Errorf("answer %q", got)
	}
	if got := e.purgeIn(t, threadHidden, purgeArgs{count: 1}); got != "Missing here: View Channels." {
		t.Errorf("answer %q", got)
	}
	ev, got := commandIn(e.client, threadOrphan, "purge", purgeArgs{count: 1}.json(), testNow(), staffID, staffRole)
	e.host.OnEvent(ev)
	if mc := ephemeralMessage(t, one(t, got)); mc.Content != "Error. Logged." {
		t.Errorf("without its parent: %q", mc.Content)
	}
	if d := e.deleted(); len(d) != 0 {
		t.Errorf("deleted %v", d)
	}
	e.rest.SetMessage(discord.Message{ID: ago(time.Second), ChannelID: threadOld})
	if got := e.purgeIn(t, threadOld, purgeArgs{count: 1}); got != "Purge: 1 deleted." {
		t.Errorf("archived thread: %q", got)
	}
	if r := e.row(t); r.channel != threadOld || r.details.Parent != general || r.details.Name != "old" || r.details.Private {
		t.Errorf("row %+v", r)
	}
}

// TestPurgeUnreadable: messages the bot can't read are refused, or Discord is unavailable.
func TestPurgeUnreadable(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		err  error
		want string
	}{
		"no access":   {refusal(rest.JSONErrorCodeMissingAccess), "Bot has no access here."},
		"unavailable": {errors.New("connection reset"), "Discord unavailable. Nothing done."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, method := range []string{discordtest.MethodGetMessages, discordtest.MethodGetMessage} {
				e := newChannelEnv(t, envOpts{})
				ids := e.fill(general, 3)
				e.rest.Fail(method, tt.err)
				if got := e.purgeIn(t, general, purgeArgs{after: ids[2].String()}); got != tt.want {
					t.Errorf("%s: answer %q, want %q", method, got, tt.want)
				}
				if len(e.deleted()) != 0 || len(e.actionRows(t)) != 0 {
					t.Errorf("%s: something was done", method)
				}
			}
		})
	}
}

// gateREST holds each bulk delete until release is closed or the call's context ends.
type gateREST struct {
	discordREST
	entered chan struct{}
	release chan struct{}
}

func (g *gateREST) BulkDeleteMessages(channelID snowflake.ID, ids []snowflake.ID, opts ...rest.RequestOpt) error {
	g.entered <- struct{}{}
	select {
	case <-g.release:
		return g.discordREST.BulkDeleteMessages(channelID, ids, opts...)
	case <-discordtest.RequestCtx(opts).Done():
		return discordtest.RequestCtx(opts).Err()
	}
}

func newGate() *gateREST {
	return &gateREST{entered: make(chan struct{}, 100), release: make(chan struct{})}
}

func (g *gateREST) wrap(r discordREST) discordREST { g.discordREST = r; return g }

// TestPurgeQueued: a purge that takes longer answers that it is queued and still ends, once, in its
// row and post; another in the same channel waits for it.
func TestPurgeQueued(t *testing.T) {
	t.Parallel()
	gate := newGate()
	e := newChannelEnv(t, envOpts{rest: gate.wrap, wait: time.Nanosecond})
	e.fill(general, 6)
	if got := e.purgeIn(t, general, purgeArgs{count: 3}); got != "Queued." {
		t.Fatalf("answer %q", got)
	}
	<-gate.entered
	if got := e.purgeIn(t, general, purgeArgs{count: 2}); got != "Queued." {
		t.Fatalf("answer %q", got)
	}
	for _, r := range e.actionRows(t) {
		if r.state != StateRunning || r.finishedAt != nil {
			t.Errorf("row %+v, want running", r)
		}
	}
	if len(gate.entered) != 0 {
		t.Error("two purges of one channel at once")
	}
	close(gate.release)
	<-e.mod.queue.Settled()
	for i, r := range e.actionRows(t) {
		if want := 2 + i; r.state != StateDone || r.details.Purge.Deleted != want {
			t.Errorf("row %+v %+v, want %d deleted", r, r.details.Purge, want)
		}
	}
	if posts := e.modPosts(t); len(posts) != 2 {
		t.Errorf("posts %q", posts)
	}
}

// liveShared is a shared settings group a test changes.
type liveShared struct{ v atomic.Pointer[core.Shared] }

func (l *liveShared) Current() core.Shared { return *l.v.Load() }

func (l *liveShared) set(logs core.LogChannels) { l.v.Store(&core.Shared{Logs: logs}) }

// TestPurgeRechecked: what a purge finds when its turn comes. Pinned meanwhile: kept. Waited too long
// (what it picked may have grown too old for a bulk delete), no longer allowed, or the pins can't be
// read: nothing deleted, and the row says why.
func TestPurgeRechecked(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name         string
		change       func(e testEnv, c *clock, s *liveShared, ids []snowflake.ID)
		state, cause string
		kept         int // of ids, one of them kept though the purge ran
		result       string
	}{
		{"nothing changed", func(testEnv, *clock, *liveShared, []snowflake.ID) {}, StateDone, "", -1, "3 deleted"},
		{"waited two minutes", func(_ testEnv, c *clock, _ *liveShared, _ []snowflake.ID) { c.add(maxQueued) }, StateDone, "", -1, "3 deleted"},
		{
			"waited longer", func(_ testEnv, c *clock, _ *liveShared, _ []snowflake.ID) { c.add(maxQueued + 1) },
			StateFailed, "busy", 0, "Failed: busy",
		},
		{
			"one pinned", func(e testEnv, _ *clock, _ *liveShared, ids []snowflake.ID) { e.rest.Pin(ids[1], testNow()) },
			StateDone, "", 1, "2 of 3 deleted",
		},
		{
			"pins without an answer", func(e testEnv, _ *clock, _ *liveShared, _ []snowflake.ID) {
				e.rest.Fail(discordtest.MethodGetChannelPins, errors.New("connection reset"))
			}, StateFailed, "pins", 0, "Failed: pins unreadable",
		},
		{
			"pins refused", func(e testEnv, _ *clock, _ *liveShared, _ []snowflake.ID) {
				e.rest.Fail(discordtest.MethodGetChannelPins, refusal(rest.JSONErrorCodeMissingAccess))
			}, StateFailed, "permissions", 0, "Failed: missing permissions",
		},
		{
			"the moderator's role taken", func(e testEnv, _ *clock, _ *liveShared, _ []snowflake.ID) {
				e.client.Caches.AddMember(discord.Member{User: discord.User{ID: staffID}, GuildID: discordtest.GuildID})
			}, StateFailed, "permissions", 0, "Failed: missing permissions",
		},
		{
			"the moderator gone", func(e testEnv, _ *clock, _ *liveShared, _ []snowflake.ID) {
				e.client.Caches.RemoveMember(discordtest.GuildID, staffID)
			}, StateFailed, "permissions", 0, "Failed: missing permissions",
		},
		{
			"denied in the channel", func(e testEnv, _ *clock, _ *liveShared, _ []snowflake.ID) {
				e.cacheChannel(strings.ReplaceAll(channelJSON(noManage), noManage.String(), general.String()))
			}, StateFailed, "permissions", 0, "Failed: missing permissions",
		},
		{
			"the bot without the history", func(e testEnv, _ *clock, _ *liveShared, _ []snowflake.ID) {
				e.cacheChannel(strings.ReplaceAll(channelJSON(botBlind), botBlind.String(), general.String()))
			}, StateFailed, "permissions", 0, "Failed: missing permissions",
		},
		{
			"channel deleted", func(e testEnv, _ *clock, _ *liveShared, _ []snowflake.ID) { e.client.Caches.RemoveChannel(general) },
			StateFailed, "unknown_channel", 0, "Failed: channel deleted",
		},
		{
			"a log channel now", func(_ testEnv, _ *clock, s *liveShared, _ []snowflake.ID) {
				s.set(core.LogChannels{Mod: modLog, Messages: general})
			}, StateFailed, "log_channel", 0, "Failed: log channel",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gate, c, shared := newGate(), newClock(), &liveShared{}
			shared.set(core.LogChannels{Mod: modLog})
			e := newChannelEnv(t, envOpts{rest: gate.wrap, wait: time.Nanosecond, now: c.now, shared: shared})
			e.fill(general, 2)
			ids := make([]snowflake.ID, 3)
			for i := range ids {
				ids[i] = ago(time.Duration(i+1) * time.Minute)
				e.rest.SetMessage(discord.Message{ID: ids[i], ChannelID: general, Author: discord.User{ID: 9}})
			}
			e.purgeIn(t, general, purgeArgs{count: 2})
			<-gate.entered
			if got := e.purgeIn(t, general, purgeArgs{count: 3, member: 9}); got != "Queued." {
				t.Fatalf("answer %q", got)
			}
			tt.change(e, c, shared, ids)
			close(gate.release)
			<-e.mod.queue.Settled()
			want := ids
			switch {
			case tt.state == StateFailed:
				want = nil
			case tt.kept >= 0:
				want = slices.Delete(slices.Clone(ids), tt.kept, tt.kept+1)
			}
			if got := slices.Concat(e.deleted()[1:]...); !slices.Equal(got, want) {
				t.Errorf("deleted %v, want %v", got, want)
			}
			r := e.actionRows(t)[0]
			if r.state != tt.state || r.details.Cause != tt.cause || r.details.Unclear || r.details.Purge.Asked != 3 || r.details.Purge.Deleted != len(want) {
				t.Errorf("row %+v %+v", r, r.details.Purge)
			}
			if posts := e.modPosts(t); !strings.HasSuffix(posts[len(posts)-1], "Result: "+tt.result) {
				t.Errorf("posts %q, want %q", posts, tt.result)
			}
		})
	}
}

// TestPurgePinned: a message pinned after its preview stays, and the answer says how many are gone.
func TestPurgePinned(t *testing.T) {
	t.Parallel()
	e := newChannelEnv(t, envOpts{})
	ids := e.fill(general, 51)
	e.purgeIn(t, general, purgeArgs{count: 51})
	e.rest.Pin(ids[7], testNow())
	if got := e.press(t, general, e.lastButton(t)); got != "Purge: 50 of 51 deleted." {
		t.Errorf("answer %q", got)
	}
	if got := slices.Concat(e.deleted()...); !slices.Equal(got, slices.Delete(slices.Clone(ids), 7, 8)) {
		t.Errorf("deleted %v", got)
	}
}

// TestPins: every page of them, though disgo cuts the time between two pages to whole seconds.
func TestPins(t *testing.T) {
	t.Parallel()
	e := newChannelEnv(t, envOpts{})
	ids := e.fill(general, 120)
	for i, id := range ids {
		e.rest.Pin(id, testNow().Add(-time.Duration(i)*300*time.Millisecond))
	}
	pins, err := e.mod.pins(t.Context(), general)
	if err != nil || len(pins) != len(ids) {
		t.Errorf("%d pins, want %d (%v)", len(pins), len(ids), err)
	}
	for _, id := range ids { // more in one second than a page holds
		e.rest.Pin(id, testNow())
	}
	if pins, err = e.mod.pins(t.Context(), general); err == nil {
		t.Errorf("%d pins and no error, though the pages don't go on", len(pins))
	}
}

// TestPurgeGlobalLimit: no purge starts while a global rate limit is pending.
func TestPurgeGlobalLimit(t *testing.T) {
	t.Parallel()
	e := newChannelEnv(t, envOpts{global: fixedLimit{testNow().Add(time.Hour)}, wait: time.Nanosecond})
	e.fill(general, 2)
	if got := e.purgeIn(t, general, purgeArgs{count: 2}); got != "Queued." {
		t.Fatalf("answer %q", got)
	}
	if err := e.mod.Drain(t.Context()); err == nil || len(e.deleted()) != 0 {
		t.Errorf("drained with %v, deleted %v", err, e.deleted())
	}
}

// TestPurgeReason: every delete names the moderator in Discord's audit log.
func TestPurgeReason(t *testing.T) {
	t.Parallel()
	e := newChannelEnv(t, envOpts{})
	e.fill(general, 3)
	e.purgeIn(t, general, purgeArgs{count: 2})
	e.purgeIn(t, general, purgeArgs{count: 1})
	got := map[string]string{}
	for _, c := range e.rest.Calls() {
		if c.Method == discordtest.MethodDeleteMessage || c.Method == discordtest.MethodBulkDeleteMessages {
			got[c.Method] = c.Reason
		}
	}
	want := map[string]string{discordtest.MethodBulkDeleteMessages: "By someone", discordtest.MethodDeleteMessage: "By someone"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("reasons %v, want %v", got, want)
	}
}

// TestLogChannels: none of them can be purged, nor their threads.
func TestLogChannels(t *testing.T) {
	t.Parallel()
	for name, logs := range map[string]core.LogChannels{
		"messages":       {Messages: general},
		"members":        {Members: general},
		"member updates": {MemberUpdates: general},
		"mod":            {Mod: general},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newChannelEnv(t, envOpts{shared: core.Fixed(core.Shared{Logs: logs})})
			for _, ch := range []snowflake.ID{general, thread} {
				e.fill(ch, 1)
				if got := e.purgeIn(t, ch, purgeArgs{count: 1}); got != "Log channel." {
					t.Errorf("%d: answer %q", ch, got)
				}
			}
			if d := e.deleted(); len(d) != 0 {
				t.Errorf("deleted %v", d)
			}
		})
	}
}

// TestPurgeBusy: a full queue refuses a purge, with a failed row.
func TestPurgeBusy(t *testing.T) {
	t.Parallel()
	e := newChannelEnv(t, envOpts{})
	ids := e.fill(general, 1)
	block, entered := make(chan struct{}), make(chan struct{}, purgeWorkers+purgeItems)
	busy := func(key int) {
		e.mod.queue.Enqueue(t.Context(), actionq.Item{Key: snowflake.ID(key + 1), Name: "block", Run: func(context.Context) error {
			entered <- struct{}{}
			<-block
			return nil
		}})
	}
	for i := range purgeWorkers {
		busy(i)
	}
	for range purgeWorkers {
		<-entered
	}
	for i := range purgeItems {
		busy(i)
	}
	got := e.purgeIn(t, general, purgeArgs{count: 1})
	close(block)
	if got != "Busy. Nothing done." {
		t.Fatalf("answer %q", got)
	}
	r := e.row(t)
	if r.state != StateFailed || r.details.Cause != "busy" || len(e.deleted()) != 0 {
		t.Errorf("row %+v, deleted %v of %v", r, e.deleted(), ids)
	}
	if posts := e.modPosts(t); len(posts) != 1 || !strings.HasSuffix(posts[0], "Result: Failed: busy") {
		t.Errorf("posts %q", posts)
	}
}

// TestDrain: a shutdown lets a purge end its chunk; out of time, the row says what was confirmed.
func TestDrain(t *testing.T) {
	t.Parallel()
	t.Run("runs", func(t *testing.T) {
		t.Parallel()
		gate := newGate()
		e := newChannelEnv(t, envOpts{rest: gate.wrap, wait: time.Nanosecond})
		e.fill(general, 3)
		e.purgeIn(t, general, purgeArgs{count: 3})
		<-gate.entered
		close(gate.release)
		if err := e.mod.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
		if r := e.row(t); r.state != StateDone {
			t.Errorf("row %+v", r)
		}
	})
	t.Run("out of time", func(t *testing.T) {
		t.Parallel()
		gate := newGate()
		e := newChannelEnv(t, envOpts{rest: gate.wrap, wait: time.Nanosecond})
		e.fill(general, 6)
		e.purgeIn(t, general, purgeArgs{count: 3})
		<-gate.entered
		e.purgeIn(t, general, purgeArgs{count: 3}) // waits behind it
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := e.mod.Drain(ctx); err == nil {
			t.Error("no error for the dropped purge")
		}
		<-e.mod.queue.Settled()
		rows := e.actionRows(t)
		if rows[1].state != StatePartial || !rows[1].details.Unclear {
			t.Errorf("the one running: %+v", rows[1])
		}
		if rows[0].state != StateRunning {
			t.Errorf("the one waiting: %+v, want running for the next start", rows[0])
		}
	})
	t.Run("between chunks", func(t *testing.T) {
		t.Parallel()
		e := newChannelEnv(t, envOpts{})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		n := 100
		state, cause, unclear := purgeEnd(e.mod.deleteChunks(ctx, Actor{}, general, []snowflake.ID{1, 2}, &n), n)
		if state != StatePartial || cause != "stopped" || unclear || len(e.deleted()) != 0 {
			t.Errorf("%s %s %v", state, cause, unclear)
		}
	})
}

// job is what the module's job name runs.
func (e testEnv) job(t *testing.T, name string) func(context.Context) error {
	t.Helper()
	for _, j := range e.mod.Jobs() {
		if j.Name == name {
			return j.Run
		}
	}
	t.Fatalf("no job %s", name)
	return nil
}

// TestInterrupted: at start the purges and slowmodes an earlier run left running are interrupted and
// posted, once; this run's own and finished ones stay.
func TestInterrupted(t *testing.T) {
	t.Parallel()
	e := newChannelEnv(t, envOpts{})
	delay := 30
	add := func(action string, at time.Time, d actionDetails) int64 {
		id, err := insertAction(t.Context(), e.pool, discordtest.GuildID, channelAction{
			channel: general, action: action, moderator: staffID, source: "bot", details: d, createdAt: at,
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	purge := actionDetails{Purge: &purgeRecord{Asked: 5, Oldest: ago(time.Hour), Newest: ago(time.Minute)}}
	first := add(ActionPurge, testNow().Add(-time.Minute), purge)
	second := add(ActionSlowmode, testNow().Add(-time.Second), actionDetails{Delay: &delay})
	own := add(ActionPurge, testNow(), purge)
	for range 2 {
		if err := e.job(t, "interrupted")(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	got := map[int64]string{}
	for _, r := range e.actionRows(t) {
		got[r.id] = r.state
	}
	if want := map[int64]string{first: StateInterrupted, second: StateInterrupted, own: StateRunning}; !reflect.DeepEqual(got, want) {
		t.Errorf("states %v, want %v", got, want)
	}
	posts := e.modPosts(t)
	if len(posts) != 2 || !strings.HasSuffix(posts[0], "Result: Interrupted: bot restarted") ||
		!strings.HasSuffix(posts[1], "Result: Interrupted: bot restarted") {
		t.Errorf("posts %q", posts)
	}
	if err := finishAction(t.Context(), e.pool, channelAction{id: first, state: StateDone}, testNow()); !errors.Is(err, errNotRunning) {
		t.Errorf("a finished row finished again: %v", err)
	}
}

// slowmodeIn runs /slowmode in general and returns its answer, at once or edited in.
func (e testEnv) slowmodeIn(t *testing.T, ch snowflake.ID, delay string, target snowflake.ID) string {
	t.Helper()
	opts := fmt.Sprintf(`{"type":3,"name":"delay","value":%q}`, delay)
	if target != 0 {
		opts += fmt.Sprintf(`,{"type":7,"name":"channel","value":"%d"}`, target)
	}
	ev, got := commandIn(e.client, ch, "slowmode", opts, testNow(), staffID, staffRole)
	e.host.OnEvent(ev)
	if r := one(t, got); r.Type == discord.InteractionResponseTypeCreateMessage {
		return ephemeralMessage(t, r).Content
	}
	return e.lastAnswer(t)
}

// TestSlowmode: the delay goes to the channel as the only change, in the form its type takes.
func TestSlowmode(t *testing.T) {
	t.Parallel()
	n := func(n int) *int { return &n }
	for _, tt := range []struct {
		name   string
		in     snowflake.ID
		delay  string
		target snowflake.ID
		want   string
		update discord.ChannelUpdate
	}{
		{"here", general, "30s", 0, "Slowmode: 30s.", discord.GuildTextChannelUpdate{RateLimitPerUser: n(30)}},
		{"off", general, " 0 ", 0, "Slowmode: off.", discord.GuildTextChannelUpdate{RateLimitPerUser: n(0)}},
		{"longest", general, "6h", 0, "Slowmode: 6h.", discord.GuildTextChannelUpdate{RateLimitPerUser: n(21600)}},
		{"forum", general, "1h30m", forum, "Slowmode: 1h30m.", discord.GuildForumChannelUpdate{RateLimitPerUser: n(5400)}},
		{"media", general, "5m", media, "Slowmode: 5m.", discord.GuildMediaChannelUpdate{RateLimitPerUser: n(300)}},
		{"voice", general, "5m", voice, "Slowmode: 5m.", discord.GuildVoiceChannelUpdate{RateLimitPerUser: n(300)}},
		{"stage", general, "5m", stage, "Slowmode: 5m.", discord.GuildStageVoiceChannelUpdate{RateLimitPerUser: n(300)}},
		{"thread", thread, "5m", 0, "Slowmode: 5m.", discord.GuildThreadUpdate{RateLimitPerUser: n(300)}},
		{"another thread", general, "5m", thread, "Slowmode: 5m.", discord.GuildThreadUpdate{RateLimitPerUser: n(300)}},
		{"too long", general, "6h1s", 0, "Slowmode: 0 to 6h, whole seconds.", nil},
		{"part of a second", general, "1500ms", 0, "Slowmode: 0 to 6h, whole seconds.", nil},
		{"negative", general, "-5s", 0, "Slowmode: 0 to 6h, whole seconds.", nil},
		{"no duration", general, "slow", 0, "Slowmode: 0 to 6h, whole seconds.", nil},
		{"news", news, "5m", 0, "No slowmode here.", nil},
		{"archived, in it", threadOld, "5m", 0, "Archived.", nil},
		{"archived, from outside", general, "5m", threadOld, "Archived.", nil},
		{"denied there", general, "5m", noManage, "Missing here: Manage Channels.", nil},
		{"hidden", general, "5m", noView, "Missing here: View Channels.", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newChannelEnv(t, envOpts{})
			if got := e.slowmodeIn(t, tt.in, tt.delay, tt.target); got != tt.want {
				t.Errorf("answer %q, want %q", got, tt.want)
			}
			var calls []discordtest.Call
			for _, c := range e.rest.Calls() {
				if c.Method == discordtest.MethodUpdateChannel {
					calls = append(calls, c)
				}
			}
			if tt.update == nil {
				if len(calls) != 0 || len(e.actionRows(t)) != 0 {
					t.Errorf("calls %+v, rows %+v", calls, e.actionRows(t))
				}
				return
			}
			target := tt.target
			if target == 0 {
				target = tt.in
			}
			if len(calls) != 1 || calls[0].ChannelID != target || !reflect.DeepEqual(e.rest.ChannelUpdates()[0], tt.update) || calls[0].Reason != "By someone" {
				t.Fatalf("calls %+v, want %+v on %d", calls, tt.update, target)
			}
			if r := e.row(t); r.state != StateDone || r.channel != target || r.details.Delay == nil || r.action != ActionSlowmode {
				t.Errorf("row %+v", r)
			}
			if posts := e.modPosts(t); len(posts) != 1 || !strings.HasPrefix(posts[0], "Slowmode | Channel: <#"+target.String()+">") {
				t.Errorf("posts %q", posts)
			}
		})
	}
}

// TestSlowmodeFails: a refusal is failed, no answer is told as such.
func TestSlowmodeFails(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, answer, state, result string
		err                         error
	}{
		{"permissions", "Slowmode failed: missing permissions.", StateFailed, "Failed: missing permissions", refusal(rest.JSONErrorCodeLackPermissionsToPerformAction)},
		{"archived meanwhile", "Slowmode failed: archived.", StateFailed, "Failed: archived", discordError(http.StatusBadRequest, rest.JSONErrorCodeOperationOnArchivedThread)},
		{"no answer", "No answer from Discord. Check before trying again.", StateInterrupted, "30s, no answer from Discord", errors.New("connection reset")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newChannelEnv(t, envOpts{})
			e.rest.Fail(discordtest.MethodUpdateChannel, tt.err)
			if got := e.slowmodeIn(t, general, "30s", 0); got != tt.answer {
				t.Errorf("answer %q, want %q", got, tt.answer)
			}
			if r := e.row(t); r.state != tt.state || r.finishedAt == nil {
				t.Errorf("row %+v", r)
			}
			if posts := e.modPosts(t); len(posts) != 1 || !strings.HasSuffix(posts[0], "Result: "+tt.result) {
				t.Errorf("posts %q", posts)
			}
		})
	}
}

// TestPurgeMargin: a preview's life, the longest wait and an item's time end before a picked message
// is 14 days old.
func TestPurgeMargin(t *testing.T) {
	t.Parallel()
	if spent := previewAge + maxQueued + purgeTimeout; spent >= ageMargin {
		t.Errorf("%s from preview to the last chunk, margin %s", spent, ageMargin)
	}
	m := new(Module)
	if command, dashboard := m.answerWait(Actor{Via: cases.SourceBot}), m.answerWait(Actor{Via: cases.SourceDashboard}); command >= purgeCommandTimeout || dashboard >= 15*time.Second {
		t.Errorf("answers after %s and %s outlive a command and a dashboard request", command, dashboard)
	}
}
