package starboard

import (
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// quoteAlt describes the picture of a quote.
const quoteAlt = `Mira: "Finished at last"`

// quote is a quote of m, made now by a member with the bot, as Discord has it.
func (e *env) quote(m *discord.Message) discord.Message {
	e.t.Helper()
	q := e.message(m.ChannelID, asQuote)
	e.quotes.mu.Lock()
	defer e.quotes.mu.Unlock()
	if e.quotes.of == nil {
		e.quotes.of = map[snowflake.ID]snowflake.ID{}
	}
	e.quotes.of[q.ID] = m.ID
	return q
}

// asQuote makes m an answer of the bot with a picture.
func asQuote(m *discord.Message) {
	picture := attachment("quote.png", "image/png", 1200, 0)
	picture.Description = new(quoteAlt)
	m.Type, m.Content = discord.MessageTypeContextMenuCommand, ""
	m.Author, m.WebhookID = discord.User{ID: discordtest.SelfID, Username: "kei-kun", Bot: true}, new(discordtest.SelfID)
	m.Attachments = []discord.Attachment{picture}
}

// quoteUp has a quote on the starboard, with 5 stars of 5 needed, and its original.
func (e *env) quoteUp() (quote, original discord.Message) {
	e.t.Helper()
	e.set.Change(func(s *Settings) { s.Needed = 5 })
	original = e.message(general, nil)
	quote = e.quote(&original)
	e.stars(&quote, 5)
	e.after(lookAfter)
	if r, ok := e.row(&quote); !ok || r.post == 0 || r.original != original.ID {
		e.t.Fatalf("not posted: %+v", r)
	}
	return quote, original
}

// deleted deletes m, or messages with it, and is the event.
func (e *env) deleted(m *discord.Message) {
	e.t.Helper()
	e.rest.RemoveMessage(m.ID)
	e.send(discordtest.GuildMessageDelete(e.client, g, m.ChannelID, m.ID))
}

// TestQuotePosted: a quote is posted as the quoted member's: under their name, with the picture and its description,
// and the quote's own link and date.
func TestQuotePosted(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		ch   snowflake.ID
		set  func(e *env, author *discord.User)
		want string
	}{
		{"username", general, func(*env, *discord.User) {}, "mira"},
		{"nickname, in a thread", thread, func(e *env, _ *discord.User) {
			m, _ := e.client.Caches.Member(g, artist)
			m.Nick = new("Mira the Painter")
			e.client.Caches.AddMember(m)
		}, "Mira the Painter"},
		{"who left", general, func(e *env, u *discord.User) {
			u.GlobalName = new("Mira D")
			e.client.Caches.RemoveMember(g, artist)
		}, "Mira D"},
		{"who left, without a global name", general, func(e *env, _ *discord.User) { e.client.Caches.RemoveMember(g, artist) }, "mira"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			m := e.messageAt(tt.ch, e.clk.Now().Add(-90*24*time.Hour), func(m *discord.Message) { tt.set(e, &m.Author) }) // only the quote's age counts
			q := e.quote(&m)
			e.stars(&q, 3)
			e.after(lookAfter)
			post := e.wantPosts(tt.name, fmt.Sprintf("⭐ **3** · <#%d> · <t:%d:D>", tt.ch, q.ID.Time().Unix()))[0]
			box, _ := post.Components[0].(discord.ContainerComponent)
			if len(box.Components) != 3 {
				t.Fatalf("components %+v", box.Components)
			}
			section, _ := box.Components[0].(discord.SectionComponent)
			if b, _ := section.Accessory.(discord.ButtonComponent); b.URL != discord.MessageURL(g, tt.ch, q.ID) {
				t.Errorf("opens %s", b.URL)
			}
			if text, _ := box.Components[1].(discord.TextDisplayComponent); text.Content != "**"+tt.want+"**" {
				t.Errorf("text %q, want %s", text.Content, tt.want)
			}
			want := discord.MediaGalleryItem{Media: discord.UnfurledMediaItem{URL: cdn + "quote.png"}, Description: quoteAlt}
			if gallery, _ := box.Components[2].(discord.MediaGalleryComponent); len(gallery.Items) != 1 || gallery.Items[0] != want {
				t.Errorf("pictures %+v, want %+v", gallery.Items, want)
			}
			var author snowflake.ID
			if err := e.pool.QueryRow(t.Context(), "SELECT author_id FROM starboard_posts WHERE original_id = $1", int64(m.ID)).Scan(&author); err != nil || author != artist {
				t.Errorf("author %d, %v", author, err)
			}
		})
	}
}

// TestQuoteStars: the quoted member's star on a quote doesn't count, that of who made it does, unless they are the
// same; nor does it with any emoji, also once the quote is up.
func TestQuoteStars(t *testing.T) {
	t.Parallel()
	for _, reactions := range []Reactions{ReactionsStar, ReactionsAny} {
		t.Run(string(reactions), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.set.Change(func(s *Settings) { s.Reactions = reactions })
			m := e.message(general, nil)
			q := e.quote(&m)
			quoted, quoter := discord.User{ID: artist, Username: "mira"}, fan+2
			e.starsBy(&q, append(users(fan, 2), quoted)...)
			e.after(lookAfter)
			e.wantPosts("with the quoted member's")
			e.starsBy(&q, append(users(fan, 2), quoted, discord.User{ID: quoter})...)
			e.after(restFor)
			e.wantPosts("with that of who made it", "⭐ **3** · ")
			e.starsBy(&q, append(users(fan, 4), quoted)...)
			e.after(restFor)
			e.wantPosts("up", "⭐ **4** · ")
		})
	}
}

// TestNoQuote: other bots' messages, and the bot's own that are no quote, aren't posted. Quotes is asked once a look, and
// only about the bot's own.
func TestNoQuote(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		change func(m *discord.Message)
		asked  int
	}{
		{"member", nil, 0},
		{"another bot", func(m *discord.Message) { m.Author = discord.User{ID: 5, Bot: true} }, 0},
		{"another bot's picture", func(m *discord.Message) { asQuote(m); m.Author.ID = 5 }, 0},
		{"the bot's text", func(m *discord.Message) { m.Author = discord.User{ID: discordtest.SelfID, Bot: true} }, 1},
		{"the bot's picture", asQuote, 1}, // also a quote that is being made or removed: see quotes.TestOriginalOf
	} {
		e := newEnv(t)
		m := e.message(general, tt.change)
		e.stars(&m, 5)
		e.after(lookAfter)
		if tt.change != nil {
			e.wantPosts(tt.name)
			e.add(&m)
			if calls := e.calls(func() { e.after(restLong - time.Second) }); len(calls) != 0 {
				t.Errorf("%s: calls %v while it rests", tt.name, calls)
			}
		}
		if e.quotes.asked != tt.asked {
			t.Errorf("%s: asked %d times, want %d", tt.name, e.quotes.asked, tt.asked)
		}
	}
}

// TestQuoteLookFails: when Quotes can't be asked, or the original not read, the quote is looked at again by itself, and
// one that is up stays.
func TestQuoteLookFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, nil)
	q := e.quote(&m)
	e.quotes.err = errors.New("no database")
	e.stars(&q, 3)
	e.after(lookAfter)
	e.wantPosts("not asked")
	fail := func() { // the original, which is read second
		e.rest.during = map[string]func(){discordtest.MethodGetMessage: func() {
			e.rest.during = map[string]func(){discordtest.MethodGetMessage: func() { e.rest.fail = map[string]error{discordtest.MethodGetMessage: errLost} }}
		}}
	}
	fail()
	e.after(restFor)
	e.wantPosts("original not read")
	e.after(restFor)
	e.wantPosts("tried again", "⭐ **3** · ")
	fail()
	e.stars(&q, 4)
	e.after(restFor)
	e.wantPosts("up, original not read", "⭐ **3** · ")
	e.after(restFor)
	e.wantPosts("up", "⭐ **4** · ")
}

// two are a message and its quote, in either order.
func (e *env) two(quoteFirst bool) (first, second discord.Message) {
	e.t.Helper()
	m := e.message(general, nil)
	q := e.quote(&m)
	if quoteFirst {
		return q, m
	}
	return m, q
}

// TestOneOfTheTwo: of a message and its quote the first one up stays alone. The other isn't counted for it, and goes up
// at its next star once the first is off for want of stars; never when staff deleted the post.
func TestOneOfTheTwo(t *testing.T) {
	t.Parallel()
	for _, quoteFirst := range []bool{false, true} {
		for _, staff := range []bool{false, true} {
			t.Run(fmt.Sprintf("quote first %v, staff %v", quoteFirst, staff), func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				e.set.Change(func(s *Settings) { s.Needed = 5 })
				first, second := e.two(quoteFirst)
				e.stars(&first, 5)
				e.after(lookAfter)
				e.stars(&second, 9)
				if calls := e.calls(func() { e.after(lookAfter) }); !slices.Equal(calls, []string{discordtest.MethodGetMessage}) {
					t.Errorf("calls %v", calls)
				}
				e.wantPosts("the first", "⭐ **5** · ")
				if staff {
					post := discord.Message{ID: e.postOf(&first), ChannelID: board}
					e.deleted(&post)
				} else {
					e.removeStars(&first, 1)
				}
				e.after(restFor)
				e.after(restFor)
				e.wantPosts("the first is off")
				e.add(&second)
				e.after(restFor)
				if staff {
					e.wantPosts("deleted by staff")
					return
				}
				e.wantPosts("the second", "⭐ **9** · ")
				e.stars(&first, 9)
				e.after(restFor)
				e.wantPosts("not both", "⭐ **9** · ")
				if _, ok := e.row(&first); ok {
					t.Error("both have a row")
				}
			})
		}
	}
}

// TestBothAtOnce: a message and its quote counted at the same time get one post, one row and one place in the hour; in
// Shadow one entry.
func TestBothAtOnce(t *testing.T) {
	t.Parallel()
	for _, shadow := range []bool{false, true} {
		e := newEnv(t)
		if shadow {
			e.start(true)
		}
		m, q := e.two(false)
		met := make(chan struct{}) // both are past the look for the other, and neither has a row
		var lists atomic.Int32
		e.rest.reacted = func() {
			if lists.Add(1) == 2 {
				close(met)
			}
			select {
			case <-met:
			case <-time.After(20 * time.Second):
				t.Error("never both at once")
			}
		}
		e.stars(&m, 3)
		e.stars(&q, 3)
		e.after(lookAfter)
		if n := len(e.m.hourly.made); n != 1 {
			t.Errorf("shadow %v: %d places in the hour", shadow, n)
		}
		var rows int
		if err := e.pool.QueryRow(t.Context(), "SELECT count(*) FROM starboard_posts").Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if shadow {
			if n := len(e.would.Take()); n != 1 || rows != 0 {
				t.Errorf("Shadow: %d entries, %d rows", n, rows)
			}
			continue
		}
		e.wantPosts("at once", "⭐ **3** · ")
		if rows != 1 || e.m.posts.isUp(m.ID) == e.m.posts.isUp(q.ID) {
			t.Errorf("%d rows, message up %v, quote up %v", rows, e.m.posts.isUp(m.ID), e.m.posts.isUp(q.ID))
		}
	}
}

// TestQuoteGoes: a quote's post goes with the quote, with the original, and with the quoted member's data, also when that
// was while the bot was away.
func TestQuoteGoes(t *testing.T) {
	t.Parallel()
	for name, cause := range map[string]func(e *env, quote, original *discord.Message){
		"deleted": func(e *env, q, _ *discord.Message) { e.deleted(q) },
		"purged": func(e *env, q, _ *discord.Message) {
			e.rest.RemoveMessage(q.ID)
			e.send(discordtest.BulkDelete(e.client, g, q.ChannelID, 1, q.ID, 2))
		},
		"deleted while away": func(e *env, q, _ *discord.Message) {
			e.rest.RemoveMessage(q.ID)
			e.start(false)
		},
		"original gone at a look": func(e *env, q, m *discord.Message) {
			e.deleted(m) // the event says nothing here: Quotes deletes the quote for it
			e.wantPosts("until then", "⭐ **5** · ")
			e.add(q)
		},
		"original deleted while away": func(e *env, _, m *discord.Message) {
			e.rest.RemoveMessage(m.ID)
			e.start(false)
		},
		"Delete data": func(e *env, _, _ *discord.Message) {
			if err := DeleteMember(e.t.Context(), e.pool, artist); err != nil {
				e.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			q, m := e.quoteUp()
			cause(e, &q, &m)
			e.after(sweepEvery)
			e.after(sweepEvery)
			e.wantPosts(name)
		})
	}
}

// TestQuoteOriginalGone: a quote whose original is gone isn't posted.
func TestQuoteOriginalGone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, nil)
	q := e.quote(&m)
	e.rest.RemoveMessage(m.ID)
	e.stars(&q, 5)
	if calls := e.calls(func() { e.after(lookAfter) }); slices.Contains(calls, discordtest.MethodGetReactions) {
		t.Errorf("calls %v", calls)
	}
	e.wantPosts("original gone")
}

// TestQuoteForgotten: once Quotes knows a quote no more, a year later or because it is Off, its post stays and its number
// follows, also after a restart, and the original isn't posted beside it. No other quote goes up.
func TestQuoteForgotten(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	q, m := e.quoteUp()
	other := e.message(general, nil)
	late := e.quote(&other)
	e.quotes.mu.Lock()
	clear(e.quotes.of)
	asked := e.quotes.asked
	e.quotes.mu.Unlock()
	e.start(false)
	e.after(restFor)
	e.wantPosts("read again", "⭐ **5** · ")
	e.stars(&q, 7)
	e.after(restFor)
	e.wantPosts("another number", "⭐ **7** · ")
	if e.quotes.asked != asked {
		t.Error("asked for a quote that has a row")
	}
	e.stars(&m, 9)
	e.stars(&late, 9)
	e.after(restFor)
	e.wantPosts("no other", "⭐ **7** · ")
	if n := len(e.rest.Created()); n != 1 {
		t.Errorf("%d posts made", n)
	}
}

// TestQuoteLostAnswer: a quote whose post's answer was lost is found again, and keeps its original.
func TestQuoteLostAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, nil)
	q := e.quote(&m)
	e.rest.loseNext = true
	e.stars(&q, 3)
	e.after(lookAfter)
	e.start(false)
	e.after(0)
	post := e.wantPosts("found", "⭐ **3** · ")[0]
	if r, ok := e.row(&q); !ok || r.post != post.ID || r.original != m.ID {
		t.Errorf("row %+v", r)
	}
}

// TestQuoteShadow: Shadow records a quote as the quoted member's, and of a message and its quote only the first. One that
// an earlier run has up isn't recorded as the other either.
func TestQuoteShadow(t *testing.T) {
	t.Parallel()
	for _, quoteFirst := range []bool{false, true} {
		e := newEnv(t)
		_, up := e.quoteUp()
		e.start(true)
		first, second := e.two(quoteFirst)
		for _, m := range []*discord.Message{&first, &second, &up} {
			e.stars(m, 6)
			e.after(restFor)
		}
		e.add(&first)
		e.after(restFor)
		e.would.Want(t, shadowlog.Entry{
			Kind: shadowlog.KindStarboard, Channel: general, Message: first.ID, Content: first.Content, Users: []snowflake.ID{artist}, Detail: shadowlog.Detail{Stars: 6},
		})
	}
}

// TestQuoteSum: the checksum of what is shown is what it was before there were quotes, so an upgrade edits no post, and
// says nothing of a quote's original or description.
func TestQuoteSum(t *testing.T) {
	t.Parallel()
	c := content{text: "x", pictures: []picture{{url: cdn + "a.png"}, {url: cdn + "b.png", spoiler: true}}, files: []file{{name: "a.pdf"}}}
	want := oldSum(&c)
	if got := c.sum(false, emoji{name: star}); got != want {
		t.Errorf("sum %d, want %d", got, want)
	}
	c.original, c.alt = 5, quoteAlt
	if got := c.sum(false, emoji{name: star}); got != want {
		t.Errorf("of a quote %d, want %d", got, want)
	}
}

// TestQuoteFlagged: a quote whose picture Discord flagged isn't posted.
func TestQuoteFlagged(t *testing.T) {
	t.Parallel()
	m := discord.Message{}
	asQuote(&m)
	m.Attachments[0].Flags = discord.AttachmentFlagContainsExplicitContent
	if _, why := quoteContent(&m, 5); why != unshownFlagged {
		t.Errorf("shown: %q", why)
	}
}
