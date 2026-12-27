package starboard

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

const (
	thumb = "👍"
	heart = "❤️"
	blob  = "blob:1215000000000000777" // another server's
)

var thumbEmoji = discord.PartialEmoji{Name: new(thumb)} //nolint:gochecknoglobals // a fixture, never written

const (
	normal = discord.MessageReactionTypeNormal
	super  = discord.MessageReactionTypeBurst
)

// anyEnv is env with any emoji counting, and 5 members needed.
func anyEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.set.Change(func(s *Settings) { s.Reactions, s.Needed = ReactionsAny, 5 })
	return e
}

// given are the reactions to a message: who gave each emoji, super ones under its name and a "+".
type given map[string][]discord.User

// react makes on the reactions to m, instead of those it had.
func (e *env) react(m *discord.Message, on given) {
	e.t.Helper()
	msg, err := e.rest.Rest.GetMessage(m.ChannelID, m.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, k := range reactionsOn(msg, true).kinds {
		e.rest.SetReactions(m.ID, k.emoji, k.typ)
	}
	for emoji, by := range on {
		typ := normal
		if n := len(emoji) - 1; emoji[n] == '+' {
			emoji, typ = emoji[:n], super
		}
		e.rest.SetReactions(m.ID, emoji, typ, by...)
	}
}

// thumbs is the event of a 👍 on m.
func (e *env) thumbs(m *discord.Message) {
	e.t.Helper()
	e.send(discordtest.ReactionAdd(e.client, g, m.ChannelID, m.ID, discord.Member{User: discord.User{ID: fan}}, thumbEmoji))
}

// thumbsTaken is the event of a 👍 taken back from m.
func (e *env) thumbsTaken(m *discord.Message) {
	e.t.Helper()
	e.send(discordtest.ReactionRemove(e.client, g, m.ChannelID, m.ID, fan, thumbEmoji))
}

// upBy has a message on the starboard that 5 members gave one 👍 each.
func (e *env) upBy() discord.Message {
	e.t.Helper()
	m := e.message(general, nil)
	e.react(&m, given{thumb: users(fan, 5)})
	e.thumbs(&m)
	e.after(lookAfter)
	if r, ok := e.row(&m); !ok || r.post == 0 || !r.anyEmoji {
		e.t.Fatalf("not posted: %+v", r)
	}
	return m
}

// emojis are n emoji.
func emojis(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = string(rune('🍇' + i))
	}
	return out
}

// TestAnyCounts: with any emoji a member counts once, whatever they give; who doesn't count for ⭐ doesn't here. With ⭐
// alone none of these is posted.
func TestAnyCounts(t *testing.T) {
	t.Parallel()
	const newcomer = snowflake.ID(1215000000000000090)
	four := users(fan, 4)
	one := func(id snowflake.ID, bot bool) []discord.User { return []discord.User{{ID: id, Bot: bot}} }
	all := given{}
	for _, x := range emojis(20) {
		all[x] = four
	}
	for _, tt := range []struct {
		name string
		on   given
		want string // "" no post
	}{
		{"one each", given{thumb: users(fan, 2), heart: users(fan+2, 2), blob: users(fan+4, 1)}, "⭐ **5** · "},
		{"custom ones", given{blob: users(fan, 6)}, "⭐ **6** · "},
		{"super ones", given{thumb + "+": users(fan, 3), blob + "+": users(fan+3, 2)}, "⭐ **5** · "},
		{"overlapping", given{thumb: users(fan, 5), heart: users(fan+1, 5), heart + "+": users(fan, 3)}, "⭐ **6** · "},
		{"20 emoji by the same 4", all, ""},
		{"one member, many emoji", given{thumb: one(fan, false), heart: one(fan, false), blob: one(fan, false), blob + "+": one(fan, false), "🎉": one(fan, false)}, ""},
		{"the author", given{thumb: four, heart: one(artist, false)}, ""},
		{"a bot", given{thumb: four, heart: one(1215000000000000092, true)}, ""},
		{"who left", given{thumb: four, heart: one(1215000000000000093, false)}, ""},
		{"joined an hour ago", given{thumb: four, heart: one(newcomer, false)}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for _, counts := range []Reactions{ReactionsStar, ReactionsAny} {
				e := anyEnv(t)
				e.set.Change(func(s *Settings) { s.Reactions = counts })
				joined := e.clk.Now().Add(-time.Hour)
				e.client.Caches.AddMember(discord.Member{User: discord.User{ID: newcomer}, GuildID: g, JoinedAt: &joined})
				m := e.message(general, nil)
				e.react(&m, tt.on)
				e.thumbs(&m)
				e.after(lookAfter)
				if counts == ReactionsStar || tt.want == "" {
					e.wantPosts(tt.name)
					continue
				}
				e.wantPosts(tt.name, tt.want)
			}
		})
	}
}

// TestAnyReads: what a look at a message costs that isn't up: nothing more than its numbers where they are too
// few, and of who reacted only what may still change something.
func TestAnyReads(t *testing.T) {
	t.Parallel()
	lists := func(n int, by []discord.User) given {
		on := given{}
		for _, x := range emojis(n) {
			on[x] = by
		}
		return on
	}
	many := users(fan, 60)
	for _, tt := range []struct {
		name  string
		on    given
		full  bool // no room in the hour
		bot   bool // the message is a bot's
		lists int
		posts int
	}{
		{name: "4 reactions", on: lists(4, many[:1])},
		{name: "5 by one", on: lists(5, many[:1]), lists: 2},
		{name: "2 by each of 4", on: lists(2, many[:4]), lists: 2},
		{name: "one list", on: given{thumb: many}, lists: 1, posts: 1},
		{name: "8 lists", on: lists(8, many), lists: 8, posts: 1},
		{name: "40 lists", on: func() given {
			on := lists(20, many)
			for x := range lists(20, nil) {
				on[x+"+"] = many
			}
			return on
		}(), lists: maxNumberReads, posts: 1},
		{name: "8 lists, no room", on: lists(8, many), full: true, lists: 1},
		{name: "a bot's", on: lists(8, many), bot: true},
	} {
		e := anyEnv(t)
		if tt.full {
			for range maxHourly {
				e.m.hourly.take(e.clk.Now())
			}
		}
		m := e.message(general, func(m *discord.Message) { m.Author.Bot = tt.bot })
		e.react(&m, tt.on)
		e.thumbs(&m)
		calls := e.calls(func() { e.after(lookAfter) })
		if n := count(calls, discordtest.MethodGetReactions); n != tt.lists || count(calls, discordtest.MethodGetMessage) != 1 {
			t.Errorf("%s: calls %v, want %d lists", tt.name, calls, tt.lists)
		}
		if n := len(e.posts()); n != tt.posts || e.m.hourly.reached(e.clk.Now()) != tt.full {
			t.Errorf("%s: %d posts, held back %v", tt.name, n, e.m.hourly.reached(e.clk.Now()))
		}
	}
}

// TestAnyGoes: with any emoji a post goes when fewer than half of the 5 people it needed are under its message, and
// only when that is sure. Nobody counts as gone for having left.
func TestAnyGoes(t *testing.T) {
	t.Parallel()
	by := func(emoji []string, who []discord.User) given {
		on := given{}
		for _, x := range emoji {
			on[x] = who
		}
		return on
	}
	fewer := by(emojis(5), users(fan, 1)) // 5 reactions, one person
	most := by(emojis(20), users(fan, 2))
	for x := range by(emojis(20), nil) {
		most[x+"+"] = users(fan, 2)
	}
	for _, tt := range []struct {
		name string
		on   given
		also func(e *env, m *discord.Message)
		goes bool
	}{
		{name: "2 reactions", on: given{thumb: users(fan, 1), heart: users(fan+1, 1)}, goes: true},
		{name: "none", goes: true},
		{name: "5 emoji by one", on: fewer, goes: true},
		{name: "every kind by the same two", on: most, goes: true},
		{name: "3 people, one emoji", on: given{thumb: users(fan, 3)}},
		{name: "3 people, an emoji each", on: given{thumb: users(fan, 1), heart: users(fan+1, 1), blob: users(fan+2, 1)}},
		{name: "3 people, the third in the last list", on: given{"🍇": users(fan, 2), "🍈": users(fan, 2), "🍉": users(fan, 2), "🍊": users(fan+2, 1)}},
		{name: "3 people who left", on: given{thumb: users(1, 1), heart: users(2, 1), blob: users(3, 1)}},
		{name: "the givers left", on: given{thumb: users(fan, 1), heart: users(fan+1, 1), blob: users(fan+2, 1)}, also: func(e *env, _ *discord.Message) {
			for i := range 5 {
				e.client.Caches.RemoveMember(g, fan+snowflake.ID(i))
			}
		}},
		{name: "a list shorter than its number", on: fewer, also: func(e *env, m *discord.Message) {
			m.Reactions = []discord.MessageReaction{{Emoji: discord.Emoji{Name: thumb}, Count: 2, CountDetails: discord.ReactionCountDetails{Normal: 2}}}
			e.rest.SetMessage(*m)
		}},
		{name: "one more in a list, and one short", on: given{thumb: users(fan, 1), blob: users(fan, 1)}, also: func(e *env, m *discord.Message) {
			m.Reactions = []discord.MessageReaction{{Emoji: discord.Emoji{Name: "🎉"}, Count: 1, CountDetails: discord.ReactionCountDetails{Normal: 1}}}
			e.rest.SetMessage(*m)
			e.rest.during = map[string]func(){discordtest.MethodGetReactions: func() { e.rest.SetReactions(m.ID, thumb, normal, users(fan, 2)...) }}
		}},
		{name: "a number without its kinds", on: fewer, also: func(e *env, m *discord.Message) {
			m.Reactions = []discord.MessageReaction{{Emoji: discord.Emoji{Name: thumb}, Count: 2}}
			e.rest.SetMessage(*m)
		}},
		{name: "a list fails", on: fewer, also: func(e *env, _ *discord.Message) {
			e.rest.Fail(discordtest.MethodGetReactions, discordtest.RESTError(http.StatusInternalServerError, 0))
		}},
		{name: "a list refused", on: fewer, also: func(e *env, _ *discord.Message) {
			e.rest.Fail(discordtest.MethodGetReactions, discordtest.RESTError(http.StatusForbidden, 50001))
		}},
		{name: "an emoji unknown", on: fewer, also: func(e *env, _ *discord.Message) {
			e.rest.Fail(discordtest.MethodGetReactions, discordtest.RESTError(http.StatusBadRequest, rest.JSONErrorCodeUnknownEmoji))
		}},
		{name: "the members gone meanwhile", on: fewer, also: func(e *env, _ *discord.Message) {
			e.rest.during = map[string]func(){discordtest.MethodGetReactions: func() { e.listed.no.Store(true) }}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := anyEnv(t)
			m := e.upBy()
			e.set.Change(func(s *Settings) { s.Needed = 50 }) // it goes by the 5 it needed
			e.react(&m, tt.on)
			if tt.also != nil {
				tt.also(e, &m)
			}
			e.thumbsTaken(&m)
			e.after(restFor)
			e.after(restLong)
			if n := len(e.posts()); (n == 0) != tt.goes {
				t.Errorf("%d posts", n)
			}
			if !tt.goes && slices.Contains(e.rest.Methods(), discordtest.MethodDeleteMessage) {
				t.Error("deleted")
			}
			if tt.goes { // enough people again
				e.set.Change(func(s *Settings) { s.Needed = 5 })
				e.react(&m, given{heart: users(fan, 6)})
				e.thumbs(&m)
				e.after(restLong)
				e.wantPosts("again", "⭐ **6** · ")
			}
		})
	}
}

// TestAnySwapDuringLook: two change their emoji between the reads of two lists, so that one is in neither. The look
// decides nothing; the next one sees all three.
func TestAnySwapDuringLook(t *testing.T) {
	t.Parallel()
	e := anyEnv(t)
	m := e.upBy()
	ann, bob, carl := users(fan, 1), users(fan+1, 1), users(fan+2, 1)
	e.react(&m, given{thumb: slices.Concat(ann, bob), heart: carl})
	swapped := false
	e.rest.during = map[string]func(){discordtest.MethodGetReactions: func() {
		e.rest.during[discordtest.MethodGetReactions] = func() {
			swapped = true
			e.rest.SetReactions(m.ID, thumb, normal, slices.Concat(ann, carl)...)
			e.rest.SetReactions(m.ID, heart, normal, bob...)
			_ = e.m.onRemove(t.Context(), discordtest.ReactionRemove(e.client, g, general, m.ID, bob[0].ID, thumbEmoji))
		}
	}}
	e.thumbsTaken(&m)
	e.after(restFor)
	e.after(restLong)
	if !swapped {
		t.Fatal("nothing changed during the look")
	}
	e.wantPosts("3 people", "⭐ **3** · ")
}

// TestAnyNumberAfterSwap: a number counted while two swapped their emoji is counted again, though Discord's numbers are
// what they were; that of a post that just went up too.
func TestAnyNumberAfterSwap(t *testing.T) {
	t.Parallel()
	for _, up := range []bool{true, false} {
		e := anyEnv(t)
		m := e.message(general, nil)
		if up {
			m = e.upBy()
		}
		first, last := users(fan, 4), users(fan+4, 3) // 7 people
		e.react(&m, given{thumb: first, heart: last})
		e.rest.during = map[string]func(){discordtest.MethodGetReactions: func() {
			e.rest.during[discordtest.MethodGetReactions] = func() {
				e.rest.SetReactions(m.ID, thumb, normal, slices.Concat(first[1:], last[:1])...)
				e.rest.SetReactions(m.ID, heart, normal, slices.Concat(last[1:], first[:1])...)
				_ = e.m.onRemove(t.Context(), discordtest.ReactionRemove(e.client, g, general, m.ID, fan, thumbEmoji))
			}
		}}
		e.thumbs(&m)
		e.after(restFor)
		e.wantPosts("during the swap", "⭐ **")
		e.after(restFor)
		e.wantPosts("the next look", "⭐ **7** · ")
	}
}

// TestAnyListRefused: an emoji Discord refuses to list, whatever it says why, holds up neither an edit, nor the number
// of the others, nor a new message. One refused for want of access ends the look.
func TestAnyListRefused(t *testing.T) {
	t.Parallel()
	e := anyEnv(t)
	m := e.upBy()
	refuse := func(status int) {
		e.rest.during = map[string]func(){discordtest.MethodGetReactions: func() {
			e.rest.fail = map[string]error{discordtest.MethodGetReactions: discordtest.RESTError(status, rest.JSONErrorCodeInvalidFormBody)}
		}}
	}
	on := given{blob: users(fan, 8), thumb: users(fan, 7)} // the longer list is read first
	refuse(http.StatusForbidden)
	e.react(&m, on)
	m.Content = "Another text"
	e.change(&m, func(*discord.Message) {})
	e.after(restFor)
	e.wantPosts("403", "⭐ **5** · ")
	refuse(http.StatusBadRequest)
	e.thumbs(&m)
	e.after(restFor)
	e.wantPosts("400", "⭐ **7** · ")
	other := e.message(general, nil)
	e.react(&other, on)
	refuse(http.StatusBadRequest)
	e.thumbs(&other)
	e.after(restFor)
	e.wantPosts("a new message", "⭐ **7** · ", "⭐ **7** · ")
}

// TestOlderVersion: for one that knows only ⭐, a post with any emoji needs none, so it never takes it off. The number
// that version puts there is counted anew afterwards, though the reactions are the same.
func TestOlderVersion(t *testing.T) {
	t.Parallel()
	e := anyEnv(t)
	m := e.upBy()
	var needed, neededAny int
	if err := e.pool.QueryRow(t.Context(), `SELECT needed, needed_any FROM starboard_posts WHERE message_id = $1`, int64(m.ID)).Scan(&needed, &neededAny); err != nil {
		t.Fatal(err)
	}
	if needed != 0 || neededAny != 5 {
		t.Errorf("needed %d, with any emoji %d", needed, neededAny)
	}
	// As its SetShown leaves the row.
	if _, err := e.pool.Exec(t.Context(), `UPDATE starboard_posts SET stars = 0`); err != nil {
		t.Fatal(err)
	}
	e.start(false)
	e.after(restFor)
	if r, _ := e.row(&m); r.stars != 5 || r.needed != 5 || !slices.Contains(e.rest.Methods(), discordtest.MethodUpdateMessage) {
		t.Errorf("row %+v", r)
	}
	e.wantPosts("back", "⭐ **5** · ")
}

// TestAnyCleared: staff clear one emoji or all.
func TestAnyCleared(t *testing.T) {
	t.Parallel()
	for name, clears := range map[string]func(e *env, m *discord.Message){
		"emoji": func(e *env, m *discord.Message) {
			e.react(m, given{heart: users(fan, 1)})
			e.send(discordtest.ReactionRemoveEmoji(e.client, g, m.ChannelID, m.ID, thumbEmoji))
		},
		"all": func(e *env, m *discord.Message) {
			e.react(m, nil)
			e.send(discordtest.ReactionRemoveAll(e.client, g, m.ChannelID, m.ID))
		},
	} {
		e := anyEnv(t)
		m := e.upBy()
		clears(e, &m)
		calls := e.calls(func() { e.after(restFor) })
		e.wantPosts(name)
		if slices.Contains(calls, discordtest.MethodGetReactions) {
			t.Errorf("%s: calls %v: the numbers alone say it", name, calls)
		}
	}
}

// TestRuleIsForNewPosts: a post keeps the rule it was posted by when the setting changes, in what is counted, listened
// to and taken off. New posts go by the new one at once.
func TestRuleIsForNewPosts(t *testing.T) {
	t.Parallel()
	t.Run("star, then any", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		m := e.up(general, nil)
		e.set.Change(func(s *Settings) { s.Reactions = ReactionsAny })
		e.rest.SetReactions(m.ID, thumb, normal, users(fan, 40)...)
		e.thumbs(&m)
		if e.m.looks.due != 0 {
			t.Error("another emoji is noted")
		}
		e.stars(&m, 6)
		e.after(restFor)
		e.wantPosts("⭐ alone", "⭐ **6** · ")
		other := e.message(general, nil)
		e.react(&other, given{heart: users(fan, 7)})
		e.thumbs(&other)
		e.after(lookAfter)
		e.wantPosts("a new one", "⭐ **7** · ", "⭐ **6** · ")
		e.start(false)
		e.rest.SetReactions(m.ID, thumb, normal, users(fan, 40)...)
		e.removeStars(&m, 2) // before the posts are read
		e.after(lookAfter)
		e.wantPosts("stars taken back", "⭐ **7** · ")
	})
	t.Run("any, then star", func(t *testing.T) {
		t.Parallel()
		e := anyEnv(t)
		m := e.upBy()
		e.set.Change(func(s *Settings) { s.Reactions = ReactionsStar })
		e.react(&m, given{thumb: users(fan, 5), heart: users(fan+5, 3)})
		e.thumbs(&m)
		e.after(restFor)
		e.wantPosts("any", "⭐ **8** · ")
		e.start(false) // it has no ⭐ at all
		e.after(0)
		e.after(restFor)
		e.wantPosts("after a restart", "⭐ **8** · ")
		e.react(&m, given{thumb: users(fan, 2)})
		e.thumbsTaken(&m)
		e.after(restFor)
		e.wantPosts("taken back")
		e.react(&m, given{thumb: users(fan, 9)})
		e.thumbs(&m)
		e.add(&m)
		e.after(restLong)
		e.wantPosts("now by the star")
	})
}

// TestRuleChangesDuringLook: a message counted by one rule isn't posted by the other.
func TestRuleChangesDuringLook(t *testing.T) {
	t.Parallel()
	e := anyEnv(t)
	m := e.message(general, nil)
	e.react(&m, given{thumb: users(fan, 5)})
	e.rest.during = map[string]func(){discordtest.MethodGetReactions: func() { e.set.Change(func(s *Settings) { s.Reactions = ReactionsStar }) }}
	e.thumbs(&m)
	e.after(lookAfter)
	e.after(restFor)
	e.wantPosts("star by then")
}

// TestAnyAtStart: a post whose message has the reactions it had costs one request after a restart, an edited one
// no list either. One whose reactions changed is counted.
func TestAnyAtStart(t *testing.T) {
	t.Parallel()
	e := anyEnv(t)
	m := e.upBy()
	restart := func() []string {
		e.clk.Advance(restFor)
		e.start(false)
		return e.calls(func() { e.after(0); e.after(restFor) })
	}
	if calls := restart(); !slices.Equal(calls, []string{discordtest.MethodGetMessage}) {
		t.Errorf("unchanged: calls %v", calls)
	}
	m.Content = "Another text"
	e.rest.SetMessage(m)
	if calls := restart(); !slices.Equal(calls, []string{discordtest.MethodGetMessage, discordtest.MethodUpdateMessage}) {
		t.Errorf("edited: calls %v", calls)
	}
	e.react(&m, given{thumb: users(fan, 5), heart: users(fan, 5)}) // the same people: nothing to edit, and noted
	if calls := restart(); count(calls, discordtest.MethodGetReactions) != 2 || slices.Contains(calls, discordtest.MethodUpdateMessage) {
		t.Errorf("more reactions, same people: calls %v", calls)
	}
	if calls := restart(); count(calls, discordtest.MethodGetReactions) != 0 {
		t.Errorf("counted again: calls %v", calls)
	}
	e.react(&m, given{thumb: users(fan, 8)})
	restart()
	e.wantPosts("missed", "⭐ **8** · ")
	e.react(&m, given{thumb: users(fan, 2)})
	restart()
	e.wantPosts("taken back meanwhile")
}

// TestAnyNumberBounded: the number shown is of what 20 requests say, the longest lists first, and doesn't fall for want
// of more.
func TestAnyNumberBounded(t *testing.T) {
	t.Parallel()
	e := anyEnv(t)
	joined := e.clk.Now().AddDate(-1, 0, 0)
	many := users(fan, 900)
	for _, u := range many {
		e.client.Caches.AddMember(discord.Member{User: u, GuildID: g, JoinedAt: &joined})
	}
	on := given{}
	for i, x := range emojis(20) {
		on[x] = many[:300+i]
	}
	on["🍇"] = many[:800] // 8 requests, then 3 lists of 4
	m := e.message(general, nil)
	e.react(&m, on)
	e.thumbs(&m)
	calls := e.calls(func() { e.after(lookAfter) })
	if n := count(calls, discordtest.MethodGetReactions); n != maxNumberReads {
		t.Errorf("%d lists read", n)
	}
	e.wantPosts("first", "⭐ **800** · ")
	on["🍇"] = many[800:850] // no list read has these, and who gave the others is far fewer
	e.react(&m, on)
	e.thumbs(&m)
	if calls = e.calls(func() { e.after(restFor) }); len(calls) != 0 {
		t.Errorf("looked again after %s: %v", restFor, calls)
	}
	e.after(maxNumberReads * readPause)
	e.wantPosts("not all read", "⭐ **800** · ")
}

// TestAnyTakenBackAsksNothing: with any emoji a reaction taken back from a message that isn't up isn't even noted.
func TestAnyTakenBackAsksNothing(t *testing.T) {
	t.Parallel()
	e := anyEnv(t)
	e.after(0) // the posts are read
	m := e.message(general, nil)
	e.thumbsTaken(&m)
	e.send(discordtest.ReactionRemoveEmoji(e.client, g, general, m.ID, starEmoji))
	e.send(discordtest.ReactionRemoveAll(e.client, g, general, m.ID))
	if len(e.m.looks.kept) != 0 {
		t.Errorf("%d noted", len(e.m.looks.kept))
	}
}

// TestAnyFlood: in a flood a post that must go doesn't wait for the looks at new messages, all of which are made.
func TestAnyFlood(t *testing.T) {
	t.Parallel()
	e := anyEnv(t)
	m := e.upBy()
	e.after(restFor)
	for range maxWaiting + 10 {
		x := e.message(general, nil)
		e.react(&x, given{thumb: users(fan, 3), heart: users(fan, 3)}) // 2 lists to know that it's 3 people
		e.thumbs(&x)
	}
	if _, dropped := e.m.looks.waitingNow(); dropped != 10 {
		t.Fatalf("%d dropped", dropped)
	}
	e.react(&m, given{heart: users(fan, 2), blob: users(fan, 2)})
	e.thumbsTaken(&m)
	calls := e.calls(func() { e.after(lookAfter) })
	e.wantPosts("in the flood")
	if at := slices.Index(calls, discordtest.MethodDeleteMessage); at < 0 || at > 100 {
		t.Errorf("deleted after %d of %d calls", at, len(calls))
	}
	if n := count(calls, discordtest.MethodGetMessage); n != maxWaiting+1 {
		t.Errorf("%d messages read", n)
	}
}

// TestAnyShadow: Shadow counts by the same rule.
func TestAnyShadow(t *testing.T) {
	t.Parallel()
	e := anyEnv(t)
	e.start(true)
	m, few := e.message(general, nil), e.message(general, nil)
	e.react(&m, given{thumb: users(fan, 3), blob: users(fan+2, 4)})
	e.react(&few, given{thumb: users(fan, 3), blob: users(fan, 3)})
	e.thumbs(&m)
	e.thumbs(&few)
	e.after(lookAfter)
	e.would.Want(t, shadowlog.Entry{
		Kind: shadowlog.KindStarboard, Channel: general, Message: m.ID, Content: m.Content, Users: []snowflake.ID{artist}, Detail: shadowlog.Detail{Stars: 6},
	})
	e.wantPosts("Shadow")
}

// TestAnyEvents: a reaction of the author, of a bot, or on a message that is too old or can't be shown asks nothing, and the
// handlers do nothing but note.
func TestAnyEvents(t *testing.T) {
	t.Parallel()
	e := anyEnv(t)
	e.after(0) // loaded
	defer e.rest.Forbid(t)()
	own := discordtest.ReactionAdd(e.client, g, general, 5, discord.Member{User: discord.User{ID: artist}}, thumbEmoji)
	own.MessageAuthorID = new(artist)
	e.send(own)
	e.send(discordtest.ReactionAdd(e.client, g, general, 5, discord.Member{User: discord.User{ID: fan, Bot: true}}, thumbEmoji))
	if len(e.m.looks.kept) != 0 {
		t.Errorf("%d noted", len(e.m.looks.kept))
	}
	msgs := make([]discord.Message, 1000)
	for i := range msgs {
		msgs[i] = e.messageAt(staffRoom, e.clk.Now(), nil)
	}
	old := e.messageAt(general, e.clk.Now().Add(-maxAge-time.Hour), nil)
	if n := e.queries(func() {
		e.thumbs(&old)
		for i := range 10_000 {
			e.thumbs(&msgs[i%len(msgs)])
		}
	}); n != 0 {
		t.Errorf("%d statements in the handlers", n)
	}
	e.after(lookAfter)
}

// TestScheduleFresh: posts are looked at before new messages, of which at most so many at once, and have room of
// their own.
func TestScheduleFresh(t *testing.T) {
	t.Parallel()
	s := newSchedule()
	for i := range maxWaiting {
		s.note(snowflake.ID(i+1), 2, true, false, at(-time.Minute), 0)
	}
	if s.note(9001, 2, true, false, noon, 0) || !s.note(9002, 2, false, true, noon, 0) {
		t.Fatal("room for a new message, or none for a post")
	}
	up := func(id snowflake.ID) bool { return id > 9000 }
	got, _ := s.take(noon, time.Minute, up)
	if len(got) != 1+maxAtOnce || got[0].message != 9002 {
		t.Fatalf("looks %+v", got)
	}
	if more, _ := s.take(noon, time.Minute, up); len(more) != 0 {
		t.Errorf("%d more while %d run", len(more), maxAtOnce)
	}
	s.note(9003, 2, false, true, noon, 0)
	if more, _ := s.take(noon, time.Minute, up); len(more) != 1 || more[0].message != 9003 {
		t.Errorf("a post waits for new messages: %+v", more)
	}
	s.done(got[1], outcome{}, noon)
	if more, _ := s.take(noon, time.Minute, up); len(more) != 1 {
		t.Errorf("%d after one ended", len(more))
	}
	if n := s.behind(at(time.Hour), behindAfter); n != maxWaiting-maxAtOnce-1 {
		t.Errorf("%d behind", n)
	}
}

// busyHour is an hour of reactions on 800 messages, a tenth of 8,000: most get one or two, 16 get 60 members with up to
// 20 emoji. A twentieth are ⭐, and more on those everybody likes. It returns the requests of each minute.
func busyHour(t *testing.T, counts Reactions) (minutes []int, edits int) {
	t.Helper()
	e := anyEnv(t)
	e.set.Change(func(s *Settings) { s.Reactions = counts })
	rnd := rand.New(rand.NewPCG(1, 2))
	type reaction struct {
		msg   int
		at    time.Duration
		emoji string
		by    discord.User
	}
	const messages = 800
	all := make([]reaction, 0, 8*messages)
	start := make([]time.Duration, messages)
	for i := range messages {
		start[i] = time.Duration(i) * time.Hour / messages
		people, kinds, each := 1+rnd.IntN(2), 1, 1
		switch {
		case i%50 == 0:
			people, kinds, each = 60, 8+rnd.IntN(13), 3
		case i%10 == 0:
			people, kinds, each = 4+rnd.IntN(12), 2+rnd.IntN(5), 2
		case i%4 == 0:
			people, kinds = 2+rnd.IntN(4), 1+rnd.IntN(3)
		}
		pool := emojis(kinds)
		if i%50 == 0 || rnd.IntN(20) == 0 {
			pool[0] = star
		}
		for p := range people {
			when := start[i] + time.Duration(rnd.ExpFloat64()*float64(10*time.Minute))
			for range each {
				all = append(all, reaction{msg: i, at: when, emoji: pool[rnd.IntN(kinds)], by: users(fan, fans)[p]})
			}
		}
	}
	slices.SortFunc(all, func(a, b reaction) int { return int(a.at - b.at) })
	msgs := map[int]*discord.Message{}
	on := map[string][]discord.User{}
	minutes = make([]int, 60)
	from, next := e.clk.Now(), 0
	for e.clk.Now().Sub(from) < time.Hour {
		now := e.clk.Now().Sub(from)
		for ; next < len(all) && all[next].at <= now; next++ {
			r := all[next]
			if msgs[r.msg] == nil {
				m := e.message(general, nil)
				msgs[r.msg] = &m
			}
			key := fmt.Sprint(r.msg, r.emoji)
			if slices.ContainsFunc(on[key], func(u discord.User) bool { return u.ID == r.by.ID }) {
				continue
			}
			on[key] = append(on[key], r.by)
			e.rest.SetReactions(msgs[r.msg].ID, r.emoji, normal, on[key]...)
			e.send(discordtest.ReactionAdd(e.client, g, general, msgs[r.msg].ID, discord.Member{User: r.by}, discord.PartialEmoji{Name: &r.emoji}))
		}
		calls := e.calls(func() { e.after(5 * time.Second) })
		minutes[int(now/time.Minute)] += count(calls, discordtest.MethodGetMessage) + count(calls, discordtest.MethodGetReactions)
		edits += count(calls, discordtest.MethodUpdateMessage) + count(calls, discordtest.MethodCreateMessage)
	}
	return minutes, edits
}

// TestBusyHour: what a busy hour costs with ⭐ alone and with any emoji.
func TestBusyHour(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		counts Reactions
		most   int // reads in the hour
	}{{ReactionsStar, 1200}, {ReactionsAny, 5000}} {
		minutes, edits := busyHour(t, tt.counts)
		sum := 0
		for _, n := range minutes {
			sum += n
		}
		t.Logf("%s: %d reads, at most %d a minute, %d posts and edits", tt.counts, sum, slices.Max(minutes), edits)
		if sum > tt.most || slices.Max(minutes) > 150 {
			t.Errorf("%s: %d reads, by minute %v", tt.counts, sum, minutes)
		}
	}
}
