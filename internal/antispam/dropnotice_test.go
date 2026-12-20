package antispam

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/dropnote"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// The notice of members whose actions were dropped (ADR 0014 G5b): the items' subjects, the
// warning and the post, and the hard cases of its design at the spec's numbers.

// queuedPost is a post queued to a channel.
type queuedPost struct {
	channel snowflake.ID
	post    logpost.Post
	at      time.Time
	warned  int // warned's count when it was queued
}

// recordingPoster records each post queued, then hands it to next if set.
type recordingPoster struct {
	next   poster
	warned func() int // counted when a post is queued, if set

	mu    sync.Mutex
	posts []queuedPost
}

func (p *recordingPoster) Enqueue(ctx context.Context, channelID snowflake.ID, post logpost.Post) {
	warned := 0
	if p.warned != nil {
		warned = p.warned()
	}
	p.mu.Lock()
	p.posts = append(p.posts, queuedPost{channel: channelID, post: post, at: time.Now(), warned: warned})
	p.mu.Unlock()
	if p.next != nil {
		p.next.Enqueue(ctx, channelID, post)
	}
}

// all is every post queued, in order.
func (p *recordingPoster) all() []queuedPost {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.posts)
}

// firsts is the First posts queued, in order.
func (p *recordingPoster) firsts() []queuedPost {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []queuedPost
	for i := range p.posts {
		if p.posts[i].post.First {
			out = append(out, p.posts[i])
		}
	}
	return out
}

// liveShared is a shared settings source a test can change.
type liveShared struct {
	mu sync.Mutex
	v  core.Shared
}

func (l *liveShared) Current() core.Shared {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.v
}

func (l *liveShared) setMod(id snowflake.ID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.v.Logs.Mod = id
}

// ids is n IDs from first on.
func ids(first snowflake.ID, n int) []snowflake.ID {
	out := make([]snowflake.ID, n)
	for i := range out {
		out[i] = first + snowflake.ID(i)
	}
	return out
}

// report is a period's report listing the first dropnote.Listed of subjects, with distinct and
// capped as given.
func report(subjects []snowflake.ID, distinct int, capped bool) dropnote.Report {
	since := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	return dropnote.Report{
		Since: since, Last: since.Add(3 * time.Minute),
		Subjects: subjects[:min(len(subjects), dropnote.Listed)], Distinct: distinct, Capped: capped,
		Units: map[string]int64{"queue bytes full": int64(distinct) * 3},
	}
}

// withUnits is r with its units per kind set to units.
func withUnits(r dropnote.Report, units map[string]int64) dropnote.Report {
	r.Units = units
	return r
}

// TestItemSubjects: honeypot and duplicate actions carry the member as Subject, delete batches
// none: dropped at shutdown, only the first two are listed.
func TestItemSubjects(t *testing.T) {
	t.Parallel()
	m, _ := fakeModule(&fakeREST{}, nil, clock)
	var got []actionq.DropReport
	m.queue = newActionQueue(m.now, actionQueueBytes, nil, func(_ context.Context, r actionq.DropReport) {
		got = append(got, r)
	}, m.log)
	const hp, dup, del = snowflake.ID(1215000000000200001), snowflake.ID(1215000000000200002), snowflake.ID(1215000000000200003)
	m.queueHoneypot(t.Context(), guildID, sender{User: discord.User{ID: hp}}, message(1, honeypotCh, spamText), 1)
	m.queueDuplicates(t.Context(), guildID, sender{User: discord.User{ID: dup}}, message(2, chanA, spamText), Verdict{},
		dupRun{token: 2, reason: spamReason})
	m.queueDelete(t.Context(), del, testDelete(3, honeypotCh, honeypotReason))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.queue.Drain(ctx); err == nil {
		t.Fatal("drain = nil, want the three actions dropped")
	}
	if len(got) != 1 {
		t.Fatalf("reports = %+v, want one", got)
	}
	if s := slices.Sorted(slices.Values(got[0].Shutdown.Subjects)); !slices.Equal(s, []snowflake.ID{hp, dup}) {
		t.Errorf("listed %v, want the honeypot and duplicates members, not the deletes'", s)
	}
}

// The first lines' first sentences: the span of report's times as Discord timestamps.
const (
	fullHead     = "Anti-spam's queue was full from <t:1796126400:f> to <t:1796126580:f>."
	shutdownHead = "The bot shut down with these actions waiting."
	// expiredHead and fullExpiredHead: a full period with expired items (ADR 0014 G3a, worded in
	// G3c), alone or with drops at the bound.
	expiredHead     = "Anti-spam's actions expired from <t:1796126400:f> to <t:1796126580:f>."
	fullExpiredHead = "Anti-spam's queue was full, and actions expired, from <t:1796126400:f> to <t:1796126580:f>."
)

// TestDropNoticePost: a report posts one First message to the mod log channel read at post time:
// embeds only, no content, mentions allowed to nobody and no mention markup, the IDs one per line
// in a code block, at most 100, then how many more (or more than how many). Both parts give two
// embeds, Full first; a part with no members left is omitted, and no post when neither has any.
// The warning goes first, for every part with members.
func TestDropNoticePost(t *testing.T) {
	t.Parallel()
	many := ids(1215000000000300000, 150)
	for _, tt := range []struct {
		name   string
		r      actionq.DropReport
		titles []string
		heads  []string // each embed's first line, up to its first full stop
		more   []string // each embed's line after the code block, "" for none
		listed []int
	}{
		{
			"full, three",
			actionq.DropReport{Full: report(many[:3], 3, false)},
			[]string{"Actions dropped for 3 members"},
			[]string{fullHead},
			[]string{""},
			[]int{3},
		},
		{
			"one member",
			actionq.DropReport{Full: report(many[:1], 1, false)},
			[]string{"Actions dropped for 1 member"},
			[]string{fullHead},
			[]string{""},
			[]int{1},
		},
		{
			"full, 150",
			actionq.DropReport{Full: report(many, 150, false)},
			[]string{"Actions dropped for 150 members"},
			[]string{fullHead},
			[]string{"…and 50 more"},
			[]int{100},
		},
		{
			"capped",
			actionq.DropReport{Full: report(many, dropnote.MaxSubjects, true)},
			[]string{"Actions dropped for 10,000 members"},
			[]string{fullHead},
			[]string{"…and more than 9,900 more"},
			[]int{100},
		},
		{
			"both at shutdown",
			actionq.DropReport{Full: report(many[:2], 2, false), Shutdown: report(many[2:103], 101, false)},
			[]string{"Actions dropped for 2 members", "Actions dropped for 101 members"},
			[]string{fullHead, shutdownHead},
			[]string{"", "…and 1 more"},
			[]int{2, 100},
		},
		{
			"full forgotten",
			actionq.DropReport{Full: report(nil, 0, false), Shutdown: report(many[:4], 4, false)},
			[]string{"Actions dropped for 4 members"},
			[]string{shutdownHead},
			[]string{""},
			[]int{4},
		},
		{
			"capped, few left",
			actionq.DropReport{Full: report(many[:5], 5, true)},
			[]string{"Actions dropped for 5 members"},
			[]string{fullHead},
			[]string{""},
			[]int{5},
		},
		{
			"expired",
			actionq.DropReport{Full: withUnits(report(many[:3], 3, false), map[string]int64{actionq.KindExpired: 3})},
			[]string{"Actions dropped for 3 members"},
			[]string{expiredHead},
			[]string{""},
			[]int{3},
		},
		{
			"full and expired, at shutdown",
			actionq.DropReport{
				Full:     withUnits(report(many[:3], 3, false), map[string]int64{"queue full": 2, actionq.KindExpired: 1}),
				Shutdown: report(many[3:5], 2, false),
			},
			[]string{"Actions dropped for 3 members", "Actions dropped for 2 members"},
			[]string{fullExpiredHead, shutdownHead},
			[]string{"", ""},
			[]int{3, 2},
		},
		{"nothing left", actionq.DropReport{Full: report(nil, 0, false)}, nil, nil, nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m, logs := fakeModule(&fakeREST{}, nil, clock)
			posts := &recordingPoster{}
			shared := &liveShared{}
			m.posts, m.shared = posts, shared
			posts.warned = func() int { return len(logs.warnings("members with dropped actions")) }
			shared.setMod(alertCh) // after New: read when the report comes
			m.reportDropped(t.Context(), tt.r)
			if n := len(logs.warnings("members with dropped actions")); n != len(tt.titles) {
				t.Errorf("warnings = %d, want one per part with members (%d)", n, len(tt.titles))
			}
			all := posts.firsts()
			if len(tt.titles) == 0 {
				if len(posts.posts) != 0 {
					t.Errorf("posts = %+v, want none", posts.posts)
				}
				return
			}
			if len(all) != 1 || len(posts.posts) != 1 || all[0].channel != alertCh {
				t.Fatalf("posts = %+v, want one First post to the mod log", posts.posts)
			}
			if all[0].warned != len(tt.titles) {
				t.Errorf("%d warnings logged when the post was queued, want all %d first", all[0].warned, len(tt.titles))
			}
			p := all[0].post
			if p.Content != "" || p.AllowedMentions == nil || len(p.AllowedMentions.Parse) != 0 ||
				len(p.AllowedMentions.Users) != 0 || len(p.AllowedMentions.Roles) != 0 || len(p.Files) != 0 {
				t.Errorf("post %+v, want embeds only, mentions allowed to nobody", p)
			}
			if len(p.Embeds) != len(tt.titles) {
				t.Fatalf("embeds = %d, want %d", len(p.Embeds), len(tt.titles))
			}
			for i, e := range p.Embeds {
				if e.Title != tt.titles[i] {
					t.Errorf("embed %d title %q, want %q", i, e.Title, tt.titles[i])
				}
				if strings.Contains(e.Title+e.Description, "<@") {
					t.Errorf("embed %d has mention markup: %q", i, e.Description)
				}
				head, block, ok := strings.Cut(e.Description, "\n```\n")
				body, tail, ok2 := strings.Cut(block, "```")
				if !ok || !ok2 {
					t.Fatalf("embed %d description %q, want a code block", i, e.Description)
				}
				lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
				for _, l := range lines {
					if _, err := snowflake.Parse(l); err != nil {
						t.Errorf("embed %d: line %q in the code block isn't an ID", i, l)
					}
				}
				if len(lines) != tt.listed[i] || strings.TrimPrefix(tail, "\n") != tt.more[i] {
					t.Errorf("embed %d: %d IDs and %q after, want %d and %q", i, len(lines), tail, tt.listed[i], tt.more[i])
				}
				if !strings.HasPrefix(head, tt.heads[i]) || !strings.HasSuffix(head, "they may still be in the server.") {
					t.Errorf("embed %d first line %q, want it to start %q", i, head, tt.heads[i])
				}
			}
		})
	}
}

// TestDropNoticeNoChannel: with no mod log channel nothing is posted, and the warning still
// carries the reason, the count (with + when capped), the IDs and the span.
func TestDropNoticeNoChannel(t *testing.T) {
	t.Parallel()
	m, logs := fakeModule(&fakeREST{}, nil, clock)
	posts := &recordingPoster{}
	m.posts = posts
	r := report(ids(1215000000000300000, 3), 3, false)
	r.Units = map[string]int64{"queue full": 2, "queue bytes full": 4}
	capped := report(ids(1215000000000400000, 120), dropnote.MaxSubjects, true)
	m.reportDropped(t.Context(), actionq.DropReport{Full: r, Shutdown: capped})
	if len(posts.posts) != 0 {
		t.Errorf("posts = %+v, want none without a channel", posts.posts)
	}
	w := logs.warnings("members with dropped actions")
	if len(w) != 2 {
		t.Fatalf("warnings = %v, want one per part", w)
	}
	if w[0]["reason"] != "queue bytes full, queue full" || w[0]["members"] != "3" ||
		w[0]["ids"] != "1215000000000300000 1215000000000300001 1215000000000300002" ||
		w[0]["since"] != r.Since.String() || w[0]["last"] != r.Last.String() {
		t.Errorf("full part's warning = %v", w[0])
	}
	if w[1]["reason"] != "shutdown" || w[1]["members"] != "10000+" || len(strings.Fields(w[1]["ids"])) != dropnote.Listed {
		t.Errorf("shutdown part's warning = %v", w[1])
	}
}

// worstReport is the largest notice: both parts, each with 100 IDs of 20 digits and the capped
// count, the full one with the longest first line (drops at the bound and expired items, G3c).
func worstReport() actionq.DropReport {
	worst := ids(snowflake.ID(18446744073709551615-dropnote.Listed), dropnote.Listed)
	return actionq.DropReport{
		Full: withUnits(report(worst, dropnote.MaxSubjects, true),
			map[string]int64{"queue bytes full": 1, actionq.KindExpired: 1}),
		Shutdown: report(worst, dropnote.MaxSubjects, true),
	}
}

// TestDropNoticeSize: the largest notice, in English and in en-XA, stays under 4096 characters
// an embed and 6000 a message, and under logpost's 32 KiB for a First post: a real Poster takes
// it and sends it as one message.
func TestDropNoticeSize(t *testing.T) {
	t.Parallel()
	parts := dropParts(worstReport())
	for _, tt := range []struct {
		name string
		text func(core.Msg) string
	}{
		{"en", core.Msg.English},
		{"en-XA", i18ntest.Pseudo(t).Text},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := dropNotice(tt.text, parts, clock())
			total, size := 0, 256 // logpost's count: 256 B a post and an embed, plus the text
			for _, e := range p.Embeds {
				n := utf8.RuneCountInString(e.Title) + utf8.RuneCountInString(e.Description)
				total += n
				size += 256 + len(e.Title) + len(e.Description)
				if n >= 4096 || utf8.RuneCountInString(e.Description) >= 4096 {
					t.Errorf("embed of %d characters, want under 4096", n)
				}
			}
			t.Logf("%d characters, ~%d bytes by logpost's count", total, size)
			if total >= 6000 || size > 32<<10 {
				t.Errorf("message of %d characters and %d bytes, want under 6000 and 32 KiB", total, size)
			}
			if tt.name == "en-XA" {
				for _, e := range p.Embeds {
					head, _, _ := strings.Cut(e.Description, "\n```")
					_, more, _ := strings.Cut(e.Description, "```\n")
					_, more, _ = strings.Cut(more, "```")
					i18ntest.NoEnglish(t, e.Title, head, strings.TrimPrefix(more, "\n"))
				}
			}
			r := &discordtest.Rest{}
			poster := logpost.New(r, time.Now, slog.New(slog.DiscardHandler))
			poster.Enqueue(t.Context(), alertCh, p)
			poster.Flush(t.Context())
			if h := poster.Health(t.Context()); fieldOf(h, "Dropped posts") != "0" || len(r.Created()) != 1 {
				t.Errorf("logpost: %+v, %d messages; want it taken and sent as one", h, len(r.Created()))
			}
		})
	}
}

// fieldOf is the value of h's field named name, "" if absent.
func fieldOf(h core.Health, name string) string { return field(h.Fields, name) }

// slowSender is a mod log channel that sends one message a second, recording each with when it
// started.
type slowSender struct {
	mu   sync.Mutex
	sent []sentMessage
}

type sentMessage struct {
	at time.Time
	mc discord.MessageCreate
}

func (s *slowSender) CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error) {
	s.mu.Lock()
	s.sent = append(s.sent, sentMessage{at: time.Now(), mc: mc})
	s.mu.Unlock()
	select {
	case <-time.After(time.Second):
	case <-discordtest.RequestContext(opts).Done():
		return nil, context.Cause(discordtest.RequestContext(opts))
	}
	return &discord.Message{ID: snowflake.New(time.Now()), ChannelID: channelID}, nil
}

func (*slowSender) UpdateMessage(_, _ snowflake.ID, _ discord.MessageUpdate, _ ...rest.RequestOpt) (*discord.Message, error) {
	return &discord.Message{}, nil
}

func (s *slowSender) messages() []sentMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.sent)
}

// TestShutdownNotice: a shutdown with protected work queued. Three actions run (an app owner's
// whose member fetch hangs, and two bans the bucket holds), five bans wait. The drain's cut
// cancels the three: failed actions, not listed (a cut fetch included, ADR 0014 G2); the five
// waiting are dropped and listed. The notice is in logpost when Drain returns, and with the mod
// log sending one message a second and 50 posts waiting, logpost's Close sends it as the first
// message after the one in flight.
func TestShutdownNotice(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		hang := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		r := &fakeREST{ban: hang, member: func(ctx context.Context, _ snowflake.ID) (*discord.Member, error) {
			return nil, hang(ctx)
		}}
		m, logs := fakeModule(r, nil, time.Now)
		ch := &slowSender{}
		poster := logpost.New(ch, time.Now, slog.New(slog.DiscardHandler))
		posts := &recordingPoster{next: poster}
		m.posts, m.shared = posts, core.Fixed(core.Shared{Logs: core.LogChannels{Mod: alertCh}})
		for i := range 50 {
			poster.Enqueue(t.Context(), alertCh, logpost.Post{Content: fmt.Sprintf("post %d", i)})
		}
		jobCtx, endPoster := context.WithCancel(t.Context())
		defer endPoster()
		go func() { _ = poster.Jobs()[0].Run(jobCtx) }()
		endJob := startQueue(t, m.queue)

		stepApp(t, m, 1, userID) // runs: its member fetch hangs
		raiders := ids(1215000000000100000, 7)
		for i, u := range raiders {
			hit(t, m, i+2, u) // the first two run, the bucket holding them; five wait
		}
		time.Sleep(500 * time.Millisecond)
		if _, _, fields := m.queue.Health(t.Context()); field(fields, "Queued actions") != "5" {
			t.Fatalf("queue %v, want 3 running and 5 waiting before the drain", fields)
		}
		endJob()
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second) // the cut 2 s in, inside the fetch's 5 s
		defer cancel()
		if err := m.Drain(ctx); err == nil || !strings.HasSuffix(err.Error(), "5 actions dropped") {
			t.Errorf("Drain = %v, want the five waiting dropped", err)
		}
		drained := time.Now()
		firsts := posts.firsts()
		if len(firsts) != 1 {
			t.Fatalf("notices when Drain returned = %d, want one", len(firsts))
		}
		e := firsts[0].post.Embeds
		if len(e) != 1 || e[0].Title != "Actions dropped for 5 members" ||
			!strings.HasPrefix(e[0].Description, "The bot shut down with these actions waiting.") {
			t.Fatalf("notice %+v, want the shutdown part for 5 members", e)
		}
		for _, u := range raiders[2:] {
			if !strings.Contains(e[0].Description, "\n"+u.String()+"\n") {
				t.Errorf("waiting raider %v not listed", u)
			}
		}
		for _, u := range append([]snowflake.ID{userID}, raiders[:2]...) {
			if strings.Contains(e[0].Description, u.String()) {
				t.Errorf("cut action's member %v listed", u)
			}
		}
		if _, _, fields := m.queue.Health(t.Context()); field(fields, "Failed actions") != "3" ||
			field(fields, "Dropped protected actions") != "5" {
			t.Errorf("health %v, want 3 failed (the cut ones) and 5 dropped", fields)
		}
		if w := logs.warnings("members with dropped actions"); len(w) != 1 || w[0]["members"] != "5" || w[0]["reason"] != "shutdown" {
			t.Errorf("warnings = %v, want one for the 5 at shutdown", w)
		}

		var cutAlerts int
		queued := posts.all()
		for i := range queued {
			if q := &queued[i]; !q.post.First && len(q.post.Embeds) == 1 && q.post.Embeds[0].Title == "Honeypot: ban failed" {
				cutAlerts++
			}
		}
		if cutAlerts != 2 {
			t.Errorf("ban failed alerts = %d, want the two cut bans' own", cutAlerts)
		}

		closeCtx, closeCancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer closeCancel()
		_ = poster.Close(closeCtx) // the backlog past its 5 s is discarded
		var next *sentMessage
		sent := ch.messages()
		for i := range sent {
			if sent[i].at.After(drained) {
				next = &sent[i]
				break
			}
		}
		if next == nil || len(next.mc.Embeds) != 1 || next.mc.Embeds[0].Title != "Actions dropped for 5 members" {
			t.Errorf("first message after the one in flight: %+v, want the notice", next)
		}
	})
}

// TestDropNoticeQuietDay: a day at the design load (100 000 messages a day from a server of
// 50 000 members, here an hour of it, with a honeypot hit every ten minutes) drops nothing and
// posts no notice.
func TestDropNoticeQuietDay(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		bans := &fakeREST{ban: banBucket()}
		m, logs := fakeModule(bans, nil, time.Now)
		posts := &recordingPoster{}
		m.posts, m.shared = posts, core.Fixed(core.Shared{Logs: core.LogChannels{Mod: alertCh}})
		startQueue(t, m.queue)
		const perHour = 100_000 / 24
		channels := []snowflake.ID{chanA, chanB, chanC}
		hits := 0
		for i := range perHour {
			user := snowflake.ID(1215000000001000000 + i*7919%50_000)
			ch, text := channels[i%3], fmt.Sprintf("message %d of the day, nothing to see", i)
			if i%(perHour/6) == 0 {
				ch = honeypotCh
				hits++
			}
			ev := discordtest.GuildMessage(nil, messageFrom(i+1, user, ch, text))
			if _, err := m.OnMessage(t.Context(), &core.Message{Event: ev}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Hour / perHour)
		}
		time.Sleep(dropnote.MaxSpan)
		synctest.Wait()
		if st := m.queue.Stats(); st.Dropped != 0 || len(posts.firsts()) != 0 ||
			len(logs.warnings("members with dropped actions")) != 0 {
			t.Errorf("dropped %d, %d notices; want none", st.Dropped, len(posts.firsts()))
		}
		if n := len(bans.bannedIDs()); n != hits {
			t.Errorf("banned %d, want the %d honeypot hits", n, hits)
		}
	})
}

// TestDropNoticeCappedRaid: a raid of 20 000 distinct raiders against a held ban route fills the
// queue; one notice after the quiet minute lists 100 of the 10 000 held, more than 9900 more.
func TestDropNoticeCappedRaid(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		hold := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		m, logs := fakeModule(&fakeREST{ban: hold}, shapeSize(1000), time.Now)
		posts := &recordingPoster{}
		m.posts, m.shared = posts, core.Fixed(core.Shared{Logs: core.LogChannels{Mod: alertCh}})
		startQueue(t, m.queue)
		st := raid(t, m, 20_000, 1, 0)
		if st.protected["queue full"] <= dropnote.MaxSubjects {
			t.Fatalf("protected drops %v, want most of the raid at queue full", st.protected)
		}
		time.Sleep(dropnote.Quiet)
		synctest.Wait()
		firsts := posts.firsts()
		if len(firsts) != 1 {
			t.Fatalf("notices = %d, want one", len(firsts))
		}
		e := firsts[0].post.Embeds[0]
		if e.Title != "Actions dropped for 10,000 members" || !strings.HasSuffix(e.Description, "```\n…and more than 9,900 more") {
			t.Errorf("notice %q / …%q, want 10000 and the capped line", e.Title, e.Description[max(0, len(e.Description)-40):])
		}
		if w := logs.warnings("members with dropped actions"); len(w) != 1 || w[0]["members"] != "10000+" {
			t.Errorf("warnings = %v, want 10000+", w)
		}
	})
}

// TestDropNoticeGlobalPause: a global reset (a Discord outage answering 429s) pauses the queue,
// which fills and drops; the notice waits for the reset to pass, then goes out once.
func TestDropNoticeGlobalPause(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		m, _ := fakeModule(&fakeREST{}, shapeSize(1000), time.Now)
		posts := &recordingPoster{}
		m.posts, m.shared = posts, core.Fixed(core.Shared{Logs: core.LogChannels{Mod: alertCh}})
		m.queue = newActionQueue(m.now, actionQueueBytes, g, m.reportDropped, m.log)
		startQueue(t, m.queue)
		until := time.Now().Add(5 * time.Minute)
		g.set(until)
		synctest.Wait()
		st := raid(t, m, actionQueueSize+150, 1, 10*time.Millisecond)
		if st.protected["queue full"] != 150 {
			t.Fatalf("protected drops %v, want 150 at queue full", st.protected)
		}
		time.Sleep(time.Until(until) - time.Second) // well past the quiet minute
		synctest.Wait()
		if n := len(posts.firsts()); n != 0 {
			t.Fatalf("notices during the reset = %d, want none", n)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		firsts := posts.firsts()
		if len(firsts) != 1 || firsts[0].post.Embeds[0].Title != "Actions dropped for 150 members" || firsts[0].at.Before(until) {
			t.Errorf("notices = %+v, want one for 150 once the reset passed", firsts)
		}
	})
}
