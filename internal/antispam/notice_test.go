package antispam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/banlock"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
)

// The honeypot notice's tests (ADR 0021) run the module's queue and notice job in a synctest
// bubble, on discordtest.Rest and an in-memory row; the row's queries are TestNoticeQueries'.

const (
	noticeHeading = "DO NOT SEND MESSAGES IN THIS CHANNEL"
	noticeBan     = "This channel is a trap for spam bots. Any message sent here results in **an immediate ban**."
	forumCh       = snowflake.ID(1215000000000000045)

	mGet  = discordtest.MethodGetMessage
	mScan = discordtest.MethodGetMessages
	mPost = discordtest.MethodCreateMessage
	mEdit = discordtest.MethodUpdateMessage
	mDel  = discordtest.MethodDeleteMessage
)

// memNotices is the notice's row and the count of bans in memory (a noticeStore); fail makes its
// writes and counts fail.
type memNotices struct {
	mu     sync.Mutex
	rows   map[snowflake.ID]noticeRow
	fail   error
	writes int
	banned int64
	counts int // counts read
}

func newMemNotices() *memNotices { return &memNotices{rows: map[snowflake.ID]noticeRow{}} }

func (s *memNotices) notice(_ context.Context, guildID snowflake.ID) (noticeRow, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[guildID]
	return r, ok, nil
}

func (s *memNotices) saveNotice(_ context.Context, guildID snowflake.ID, r noticeRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if s.fail != nil {
		return s.fail
	}
	s.rows[guildID] = r
	return nil
}

func (s *memNotices) bans(context.Context, snowflake.ID) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts++
	return s.banned, s.fail
}

// row is the row's channel and message; card what it says they show.
func (s *memNotices) row() (noticeRow, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[guildID]
	r.Card = ""
	return r, ok
}

func (s *memNotices) card() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rows[guildID].Card
}

func (s *memNotices) setBans(n int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.banned = n
}

func (s *memNotices) set(r noticeRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[guildID] = r
}

func (s *memNotices) setFail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = err
}

func (s *memNotices) writeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writes
}

// noticeShared is the shared settings of a notice test; set changes them as a save would.
type noticeShared struct {
	mu sync.Mutex
	v  core.Shared
}

func (l *noticeShared) Current() core.Shared {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.v
}

func (l *noticeShared) set(f func(*core.Shared)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f(&l.v)
}

// noticeOpts configure newNoticeEnv.
type noticeOpts struct {
	shadow bool
	rest   *discordtest.Rest // nil: a new one; shared by two starts of one deployment
	store  *memNotices       // likewise
	cfg    func(*Settings)
	shared core.Shared
	logs   []snowflake.ID // the channels the bot logs to
	// overwrites is the honeypot channel's permission overwrites as JSON; "" none.
	overwrites string
	// stopped: neither the queue's workers nor the job start.
	stopped bool
}

// noticeEnv is the module with its action queue and notice job in a synctest bubble.
type noticeEnv struct {
	t      *testing.T
	m      *Module
	rest   *discordtest.Rest
	caches interface {
		RemoveChannel(snowflake.ID) (discord.GuildChannel, bool)
	}
	live  *liveSettings
	store *memNotices
	logs  *logtest.Log
	would *shadowlogtest.Log
}

// guildChannel is a cached channel of kind with the permission overwrites given as JSON.
func guildChannel(tb testing.TB, id snowflake.ID, kind discord.ChannelType, overwrites string) discord.GuildChannel {
	tb.Helper()
	if overwrites == "" {
		overwrites = "[]"
	}
	var ch discord.UnmarshalChannel
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","name":"c","permission_overwrites":%s}`,
		id, kind, guildID, overwrites), &ch); err != nil {
		tb.Fatal(err)
	}
	gc, ok := ch.Channel.(discord.GuildChannel)
	if !ok {
		tb.Fatalf("%T isn't a guild channel", ch.Channel)
	}
	return gc
}

// newNoticeEnv builds the module with the guild cached (@everyone may view, send and read
// history; the bot a member without roles), honeypotCh and chanA text channels and forumCh a
// forum, and the notice on in honeypotCh; unless stopped it starts it. Call it in a bubble.
func newNoticeEnv(t *testing.T, o noticeOpts) *noticeEnv {
	t.Helper()
	r, store := o.rest, o.store
	if r == nil {
		r = &discordtest.Rest{}
	}
	if store == nil {
		store = newMemNotices()
	}
	c := discordtest.Client(r)
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: guildID, OwnerID: ownerID}})
	c.Caches.AddRole(discord.Role{ID: guildID, GuildID: guildID, Permissions: discord.PermissionViewChannel |
		discord.PermissionSendMessages | discord.PermissionReadMessageHistory | discord.PermissionAttachFiles})
	c.Caches.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID, Bot: true}, GuildID: guildID})
	c.Caches.AddChannel(guildChannel(t, honeypotCh, discord.ChannelTypeGuildText, o.overwrites))
	c.Caches.AddChannel(guildChannel(t, chanA, discord.ChannelTypeGuildText, ""))
	c.Caches.AddChannel(guildChannel(t, forumCh, discord.ChannelTypeGuildForum, ""))
	set := DefaultSettings()
	set.HoneypotChannel = honeypotCh
	if o.cfg != nil {
		o.cfg(&set)
	}
	live := &liveSettings{v: set}
	shared := &noticeShared{v: o.shared}
	logs, would := &logtest.Log{}, &shadowlogtest.Log{}
	m := New(Deps{
		GuildID: guildID, Settings: live, Shared: shared, LogChannels: func() []snowflake.ID { return o.logs },
		Locales: i18n.NewLocales(i18ntest.Catalog(t), shared), Access: testAccess(staffRole), DB: nopDB{}, Cases: nopCases{},
		REST: r, Caches: c.Caches, Self: c, BanLocks: banlock.New(), Posts: nopPoster{}, Would: would, Now: time.Now, Log: slog.New(logs),
	})
	m.notices = store
	if o.shadow {
		m.EnterShadow()
	}
	e := &noticeEnv{t: t, m: m, rest: r, caches: c.Caches, live: live, store: store, logs: logs, would: would}
	if !o.stopped {
		e.startQueue()
		e.startJob()
	}
	return e
}

func (e *noticeEnv) startQueue() {
	startQueue(e.t, e.m.queue)
	synctest.Wait()
}

// startJob starts the notice job; cleanup stops it, before the queue's drain.
func (e *noticeEnv) startJob() {
	ctx, cancel := context.WithCancel(context.WithoutCancel(e.t.Context()))
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := e.m.noticeJob().Run(ctx); err != nil {
			e.t.Errorf("notice job = %v", err)
		}
	})
	e.t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	synctest.Wait()
}

// advance moves the bubble's clock on by d and lets everything due run.
func (*noticeEnv) advance(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// methods are the REST calls' methods from the n-th on.
func (e *noticeEnv) methods(from int) []string {
	m := e.rest.Methods()
	if from >= len(m) {
		return nil
	}
	return m[from:]
}

// status is the notice's health figure.
func (e *noticeEnv) status() string {
	h := e.m.Health(e.t.Context())
	return healthtest.Figure(&h, "Honeypot notice")
}

// writes are the calls that changed Discord.
func (e *noticeEnv) writes() []discordtest.Call {
	var out []discordtest.Call
	for _, c := range e.rest.Calls() {
		if !strings.HasPrefix(c.Method, "Get") {
			out = append(out, c)
		}
	}
	return out
}

// settled reports whether the last item settled on the wanted state now.
func (e *noticeEnv) settled() bool {
	want, _ := e.m.noticeWanted()
	e.m.notice.mu.Lock()
	defer e.m.notice.mu.Unlock()
	return e.m.notice.settled && e.m.notice.settledWant == want
}

// cardNow is the card the module wants with its settings now and n bans.
func (e *noticeEnv) cardNow(n int64) string {
	want, _ := e.m.noticeWanted()
	sum, err := e.m.noticeCard(want.look, n).sum()
	if err != nil {
		e.t.Fatal(err)
	}
	return sum
}

// ban counts n bans as recorded hits do.
func (e *noticeEnv) ban(n int64) {
	e.store.mu.Lock()
	e.store.banned += n
	e.store.mu.Unlock()
	e.m.noticeBanned()
}

// cardParts are a card's heading, text, picture and counter as sent.
func cardParts(t *testing.T, cs []discord.LayoutComponent) (heading, text, image, counter string) {
	t.Helper()
	if len(cs) != 1 {
		t.Fatalf("%d components, want one container", len(cs))
	}
	box, ok := cs[0].(discord.ContainerComponent)
	if !ok || box.ID != cardID || len(box.Components) == 0 {
		t.Fatalf("component %+v, want the card's container", cs[0])
	}
	sec, ok := box.Components[0].(discord.SectionComponent)
	if !ok || len(sec.Components) != 2 {
		t.Fatalf("part %+v, want a section of two texts", box.Components[0])
	}
	h, _ := sec.Components[0].(discord.TextDisplayComponent)
	b, _ := sec.Components[1].(discord.TextDisplayComponent)
	th, _ := sec.Accessory.(discord.ThumbnailComponent)
	if len(box.Components) == 2 {
		row, _ := box.Components[1].(discord.ActionRowComponent)
		if len(row.Components) != 1 {
			t.Fatalf("part %+v, want a row of one button", box.Components[1])
		}
		btn, _ := row.Components[0].(discord.ButtonComponent)
		if !btn.Disabled || btn.CustomID == "" || btn.Style != discord.ButtonStyleSecondary {
			t.Errorf("counter %+v, want a disabled grey button with an ID", btn)
		}
		counter = btn.Label
	}
	return h.Content, b.Content, th.Media.URL, counter
}

// lastEdit is the counter and the text of the last edit.
func (e *noticeEnv) lastEdit() (text, counter string) {
	u := e.rest.Updated()
	if len(u) == 0 {
		return "", ""
	}
	_, text, _, counter = cardParts(e.t, *u[len(u)-1].Update.Components)
	return text, counter
}

// cardMessage is the bot's message n in honeypotCh showing c.
func cardMessage(n int, c card) discord.Message {
	m := botMessage(n, "")
	m.Flags, m.Components = discord.MessageFlagIsComponentsV2, c.components()
	return m
}

// defaultCard is the card of the default settings with no bans.
func defaultCard() card {
	return card{Heading: noticeHeading, Text: noticeBan, Alt: "Honeypot", Counter: "Bans: 0"}
}

func sumOf(t *testing.T, c card) string {
	t.Helper()
	s, err := c.sum()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// botMessage is the bot's plain message n in honeypotCh with content, embeds suppressed: a notice
// of before the card.
func botMessage(n int, content string) discord.Message {
	return discord.Message{
		ID: messageID(n), ChannelID: honeypotCh, Content: content, Type: discord.MessageTypeDefault,
		Author: discord.User{ID: discordtest.SelfID, Bot: true}, Flags: discord.MessageFlagSuppressEmbeds,
	}
}

func apiErr(status int, code rest.JSONErrorCode, msg string) error {
	return &rest.Error{
		Response: &http.Response{StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status))},
		Code:     code, Message: msg,
	}
}

func missingPerms() error {
	return apiErr(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction, "Missing Permissions")
}

func noticeLink(channelID, messageID snowflake.ID) string {
	return discord.MessageURL(guildID, channelID, messageID)
}

// postedFigure is the notice's health figure while it is up as messageID in channelID.
func postedFigure(channelID, messageID snowflake.ID) string {
	return "Posted <" + noticeLink(channelID, messageID) + ">"
}

// checkCards fails unless every post and edit of the notice is a card alone, pinging nobody, its
// picture uploaded when it is the bot's own.
func checkCards(t *testing.T, r *discordtest.Rest) {
	t.Helper()
	quiet := func(m *discord.AllowedMentions) bool { return m != nil && len(m.Parse) == 0 && !m.RepliedUser }
	for _, c := range r.Created() {
		_, _, image, _ := cardParts(t, c.Message.Components)
		if !quiet(c.Message.AllowedMentions) || c.Message.Flags != discord.MessageFlagIsComponentsV2 ||
			c.Message.Content != "" || len(c.Message.Embeds) != 0 {
			t.Errorf("post %+v: want a card alone, no mentions", c.Message)
		}
		if up := len(c.Files) == 1 && c.Files[0].Name == cardPicture && c.Files[0].Content == string(honeypotPNG); up != (image == "attachment://"+cardPicture) {
			t.Errorf("post: picture %q, %d files", image, len(c.Files))
		}
	}
	updated := r.Updated()
	for i := range updated {
		u := &updated[i].Update
		if u.Components == nil {
			t.Fatalf("edit %+v without components", u)
		}
		_, _, image, _ := cardParts(t, *u.Components)
		if !quiet(u.AllowedMentions) || u.Flags == nil || *u.Flags != discord.MessageFlagIsComponentsV2 ||
			u.Content != nil && *u.Content != "" || u.Embeds != nil || u.Attachments == nil ||
			(len(u.Files) == 1) != (image == "attachment://"+cardPicture) {
			t.Errorf("edit %+v: want a card alone, no mentions, the attachments replaced", u)
		}
	}
}

// TestNoticeText: the default text per action in the server locale, read at each item, and an
// override as written whatever the action and locale.
func TestNoticeText(t *testing.T) {
	t.Parallel()
	cat := i18ntest.Translated(t, "de", map[string]string{
		"antispam.honeypot_notice": "{action, select, softban {Softban-Falle.} other {Bann-Falle.}}",
	})
	shared := &noticeShared{}
	m := &Module{locales: i18n.NewLocales(cat, shared)}
	softban := "This channel is a trap for spam bots. Anyone who posts here is **removed from the server** " +
		"and their recent messages are deleted."
	tests := []struct {
		name, locale, override string
		action                 Action
		want                   string
	}{
		{"ban", "", "", ActionBan, noticeBan},
		{"softban", "en", "", ActionSoftban, softban},
		{"ban in the server locale", "de", "", ActionBan, "Bann-Falle."},
		{"softban in the server locale", "de", "", ActionSoftban, "Softban-Falle."},
		{"override", "de", "Keep out.\n@everyone", ActionSoftban, "Keep out.\n@everyone"},
	}
	for _, tt := range tests {
		shared.set(func(s *core.Shared) { s.Locale = tt.locale })
		if got := m.noticeCard(noticeLook{text: tt.override, action: tt.action, locale: tt.locale}, 0).Text; got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// TestNoticePlaceholder: the heading's and the text's placeholders are the default texts the
// notice renders.
func TestNoticePlaceholder(t *testing.T) {
	t.Parallel()
	p := i18ntest.Catalog(t).Printer()
	want := map[string]string{
		keyHoneypotNoticeHeading: p.Text(msgHoneypotHeading()),
		keyHoneypotNoticeText: "Ban: " + p.Text(msgHoneypotNotice(string(ActionBan))) +
			"\nSoftban: " + p.Text(msgHoneypotNotice(string(ActionSoftban))),
	}
	seen := 0
	for _, f := range specFields(t) {
		if w, ok := want[f.Key]; ok {
			seen++
			if got := p.Text(f.Placeholder); got != w {
				t.Errorf("%s: placeholder = %q\nwant %q", f.Key, got, w)
			}
		}
	}
	if seen != len(want) {
		t.Errorf("%d fields found, want %d", seen, len(want))
	}
}

// noticeStep is one case of TestNoticeSteps.
type noticeStep struct {
	name    string
	row     *noticeRow
	msgs    []discord.Message
	fail    map[string]error // method: the error of all its calls
	cfg     func(*Settings)
	logs    []snowflake.ID // the channels the bot logs to
	over    string         // the honeypot channel's permission overwrites
	calls   []string
	wantRow *noticeRow // nil: none, and the server never had a notice
	status  string
	degr    string // the Degraded detail; "" OK
	// In Shadow: the calls, the status and the row (nil: as it was).
	shadowCalls  []string
	shadowStatus string
	shadowRow    *noticeRow
	oldKept      bool // the old notice's delete refused: warned, shown
}

func rowOf(channelID, id snowflake.ID) *noticeRow {
	return &noticeRow{ChannelID: channelID, MessageID: id}
}

// noticeSteps are the steps of a notice item (ADR 0021 §3). The fake gives a post ID 1.
func noticeSteps(t *testing.T) []noticeStep {
	t.Helper()
	posted := rowOf(honeypotCh, 1)
	postedAt := postedFigure(honeypotCh, 1)
	old := rowOf(honeypotCh, messageID(1))
	oldAt := postedFigure(honeypotCh, messageID(1))
	plain := botMessage(1, "Old text.")
	same := cardMessage(1, defaultCard())
	// The row says what the message shows: this card, another, or (Card "") that it isn't known.
	shows, other := *old, *old
	shows.Card, other.Card = sumOf(t, defaultCard()), "other"
	// unadoptable is a card without its container's ID: a scan won't adopt it again.
	unadoptable := same
	unadoptable.Components = []discord.LayoutComponent{discord.ContainerComponent{ID: 1}}
	elsewhere := rowOf(chanA, messageID(1))
	none := rowOf(honeypotCh, 0) // had a notice, none now
	return []noticeStep{
		{
			name: "post and row", calls: []string{mScan, mPost}, wantRow: posted, status: postedAt,
			shadowCalls: []string{mScan}, shadowStatus: "Would post",
		},
		{
			name: "nothing to do", row: &shows, msgs: []discord.Message{same},
			calls: []string{mGet}, wantRow: old, status: oldAt, shadowCalls: []string{mGet}, shadowStatus: "Up to date",
		},
		{
			name: "edit", row: &other, msgs: []discord.Message{same},
			calls: []string{mGet, mEdit}, wantRow: old, status: oldAt, shadowCalls: []string{mGet}, shadowStatus: "Would edit",
		},
		{
			name: "edit: what it shows isn't known", row: old, msgs: []discord.Message{same},
			calls: []string{mGet, mEdit}, wantRow: old, status: oldAt, shadowCalls: []string{mGet}, shadowStatus: "Would edit",
		},
		{
			name: "plain notice edited into the card, others left", row: old, msgs: []discord.Message{plain, botMessage(2, "Another.")},
			calls: []string{mGet, mEdit}, wantRow: old, status: oldAt, shadowCalls: []string{mGet}, shadowStatus: "Would edit",
		},
		{
			name: "plain notice kept when the edit is refused", row: old, msgs: []discord.Message{plain, botMessage(2, "Another.")},
			fail:  map[string]error{mEdit: discordtest.ErrInvalidForm},
			calls: []string{mGet, mEdit}, wantRow: old, status: "Not posted", degr: "Honeypot notice: Refused by Discord: Invalid Form Body",
			shadowCalls: []string{mGet}, shadowStatus: "Would edit",
		},
		{
			name: "plain notice kept when the picture can't be uploaded", row: old, msgs: []discord.Message{plain},
			over:  fmt.Sprintf(`[{"id":"%d","type":0,"allow":"0","deny":"%d"}]`, guildID, discord.PermissionAttachFiles),
			fail:  map[string]error{mEdit: missingPerms()},
			calls: []string{mGet, mEdit}, wantRow: old, status: "Not posted", degr: "Honeypot notice: Missing: Attach Files",
			shadowCalls: []string{mGet}, shadowStatus: "Would edit",
		},
		{
			name: "deleted, then reposted, plain messages left", row: old, msgs: []discord.Message{botMessage(2, "Another.")},
			calls: []string{mGet, mScan, mPost}, wantRow: posted, status: postedAt, shadowCalls: []string{mGet}, shadowStatus: "Would post",
		},
		{
			name: "had a notice: a card is adopted, plain messages left", row: rowOf(honeypotCh, 0),
			msgs:  []discord.Message{same, botMessage(2, "Another.")},
			calls: []string{mScan, mEdit}, wantRow: old, status: oldAt, shadowCalls: []string{mScan}, shadowStatus: "Would edit", shadowRow: old,
		},
		{
			name: "had a notice elsewhere: plain messages left", row: rowOf(chanA, 0), msgs: []discord.Message{plain},
			calls: []string{mScan, mPost}, wantRow: posted, status: postedAt, shadowCalls: []string{mScan}, shadowStatus: "Would post",
		},
		{
			name: "edit answering 10008", row: old, msgs: []discord.Message{unadoptable},
			fail:  map[string]error{mEdit: discordtest.ErrUnknownMessage},
			calls: []string{mGet, mEdit, mScan, mPost}, wantRow: posted, status: postedAt,
			shadowCalls: []string{mGet}, shadowStatus: "Would edit",
		},
		{
			name: "channel change", row: elsewhere,
			calls: []string{mDel, mScan, mPost}, wantRow: posted, status: postedAt, shadowStatus: "Would post",
		},
		{
			name: "old delete 10008", row: elsewhere, fail: map[string]error{mDel: discordtest.ErrUnknownMessage},
			calls: []string{mDel, mScan, mPost}, wantRow: posted, status: postedAt, shadowStatus: "Would post",
		},
		{
			name: "old delete 10003", row: elsewhere, fail: map[string]error{mDel: discordtest.ErrUnknownChannel},
			calls: []string{mDel, mScan, mPost}, wantRow: posted, status: postedAt, shadowStatus: "Would post",
		},
		{
			name: "old delete 403", row: elsewhere, fail: map[string]error{mDel: missingPerms()},
			calls: []string{mDel, mScan, mPost}, wantRow: posted, status: postedAt, shadowStatus: "Would post", oldKept: true,
		},
		{
			name: "notice off", row: old, cfg: func(s *Settings) { s.HoneypotNotice = false },
			calls: []string{mDel}, wantRow: none, status: "Off", shadowStatus: "Would delete",
		},
		{
			name: "channel unset", row: old, cfg: func(s *Settings) { s.HoneypotChannel = 0 },
			calls: []string{mDel}, wantRow: none, status: "Off", shadowStatus: "Would delete",
		},
		{name: "off, no row", cfg: func(s *Settings) { s.HoneypotNotice = false }, status: "Off", shadowStatus: "Off"},
		{
			name: "50013 names the missing permission",
			over: fmt.Sprintf(`[{"id":"%d","type":0,"allow":"0","deny":"%d"}]`, guildID, discord.PermissionSendMessages),
			fail: map[string]error{mPost: missingPerms()}, calls: []string{mScan, mPost},
			status: "Not posted", degr: "Honeypot notice: Missing: Send Messages",
			shadowCalls: []string{mScan}, shadowStatus: "Would post",
		},
		{
			name: "50013, nothing missing in the cache", fail: map[string]error{mScan: missingPerms()},
			calls: []string{mScan}, status: "Not posted", degr: "Honeypot notice: Refused by Discord: Missing Permissions",
			shadowCalls: []string{mScan}, shadowStatus: "Not posted",
		},
		{
			name: "log channel", logs: []snowflake.ID{chanA, honeypotCh},
			status: "Not posted", degr: "Honeypot notice: Honeypot is a log channel. Choose another",
			shadowStatus: "Not posted",
		},
		{
			name: "forum", cfg: func(s *Settings) { s.HoneypotChannel = forumCh },
			status: "Not in a forum", shadowStatus: "Not in a forum",
		},
		{
			name: "channel not found", row: rowOf(chanB, messageID(1)), cfg: func(s *Settings) { s.HoneypotChannel = chanB },
			fail:  map[string]error{mGet: discordtest.ErrUnknownChannel},
			calls: []string{mGet}, wantRow: rowOf(chanB, 0), status: "Not posted", degr: "Honeypot notice: Channel deleted",
			shadowCalls: []string{mGet}, shadowStatus: "Not posted",
		},
		{
			name: "channel not found, no row", cfg: func(s *Settings) { s.HoneypotChannel = chanB },
			status: "Not posted", degr: "Honeypot notice: Channel deleted",
			shadowStatus: "Not posted",
		},
	}
}

// TestNoticeSteps: each step of ADR 0021 §3 from a fresh start, On and in Shadow: the calls, the
// row left, the health field and state; every post and edit the default card; in Shadow no
// write and the row as it was.
func TestNoticeSteps(t *testing.T) {
	t.Parallel()
	for _, tt := range noticeSteps(t) {
		for _, shadow := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s shadow=%v", tt.name, shadow), func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) { runStep(t, tt, shadow) })
			})
		}
	}
}

func runStep(t *testing.T, tt noticeStep, shadow bool) {
	t.Helper()
	r := &discordtest.Rest{}
	for i := range tt.msgs {
		r.SetMessage(tt.msgs[i])
	}
	for method, err := range tt.fail {
		r.Fail(method, err)
	}
	store := newMemNotices()
	if tt.row != nil {
		store.set(*tt.row)
	}
	e := newNoticeEnv(t, noticeOpts{shadow: shadow, rest: r, store: store, cfg: tt.cfg, logs: tt.logs, overwrites: tt.over})
	want, status, wantRow, degr := tt.calls, tt.status, tt.wantRow, tt.degr
	if shadow {
		want, status, wantRow = tt.shadowCalls, tt.shadowStatus, tt.row
		if tt.shadowRow != nil {
			wantRow = tt.shadowRow
		}
		if status != tt.status {
			degr = ""
		}
		if w := e.writes(); len(w) != 0 {
			t.Errorf("writes in Shadow: %+v", w)
		}
	}
	if got := e.methods(0); !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}
	row, ok := store.row()
	if ok && !shadow && strings.HasPrefix(status, "Posted") && store.card() != e.cardNow(0) {
		t.Errorf("row's card %q, want the one posted", store.card())
	}
	if (wantRow != nil) != ok || ok && (row.ChannelID != wantRow.ChannelID || row.MessageID != wantRow.MessageID) {
		t.Errorf("row = %+v %v, want %+v", row, ok, wantRow)
	}
	h := e.m.Health(t.Context())
	if got := healthtest.Figure(&h, "Honeypot notice"); got != status {
		t.Errorf("status = %q, want %q", got, status)
	}
	if (h.Worst() == core.StateDegraded) != (degr != "") || healthtest.Problems(&h) != degr {
		t.Errorf("health %s %q, want detail %q", h.Worst(), healthtest.Problems(&h), degr)
	}
	checkCards(t, r)
	check := func(what string, cs []discord.LayoutComponent) {
		if h, text, image, counter := cardParts(t, cs); h != "## "+noticeHeading || text != noticeBan ||
			image != "attachment://"+cardPicture || counter != "Bans: 0" {
			t.Errorf("%s %q %q %q %q, want the default card", what, h, text, image, counter)
		}
	}
	updated := r.Updated()
	for i := range updated {
		check("edit", *updated[i].Update.Components)
	}
	for _, c := range r.Created() {
		check("post", c.Message.Components)
		if c.ChannelID != honeypotCh {
			t.Errorf("post in %d, want the honeypot", c.ChannelID)
		}
	}
	kept := tt.oldKept && !shadow
	if got := healthtest.Figure(&h, "Old notice"); (got == "Not deleted <"+noticeLink(chanA, messageID(1))+">") != kept || !kept && got != "" {
		t.Errorf("Old notice = %q", got)
	}
	if n := len(e.logs.Find("honeypot notice: old message not deleted")); (n == 1) != kept {
		t.Errorf("old message not deleted logged %d times", n)
	}
	failed := strings.Contains(degr, "Refused") || strings.Contains(degr, "Missing")
	if !failed && !e.settled() {
		t.Error("not settled")
	}
}

// TestNoticeSettles (must-fix 1): a settled state makes no call over hours, On and in Shadow,
// and logs a Shadow would-do once; an unverify, then a wanted-state change, each make one item
// and settle again.
func TestNoticeSettles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name                 string
		shadow               bool
		cfg                  func(*Settings)
		logs                 []snowflake.ID
		status               string
		unverified, afterSet []string // the calls of the item an unverify and a change make
	}{
		{name: "posted", status: postedFigure(honeypotCh, 1), unverified: []string{mGet}, afterSet: []string{mEdit}},
		{name: "shadow", shadow: true, status: "Would post", unverified: []string{mScan}, afterSet: []string{mScan}},
		{name: "unsupported", cfg: func(s *Settings) { s.HoneypotChannel = forumCh }, status: "Not in a forum"},
		{name: "log channel", logs: []snowflake.ID{honeypotCh}, status: "Not posted"},
		{name: "channel not found", cfg: func(s *Settings) { s.HoneypotChannel = chanB }, status: "Not posted"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newNoticeEnv(t, noticeOpts{shadow: tt.shadow, cfg: tt.cfg, logs: tt.logs})
				if got := e.status(); got != tt.status {
					t.Fatalf("status = %q, want %q", got, tt.status)
				}
				quiet := func(what string) {
					t.Helper()
					if !e.settled() {
						t.Errorf("%s: not settled", what)
					}
					n := len(e.rest.Calls())
					e.advance(6 * time.Hour)
					if got := e.methods(n); len(got) != 0 {
						t.Errorf("%s: calls over 6 hours settled: %v", what, got)
					}
				}
				quiet("start")

				n := len(e.rest.Calls())
				e.m.unverifyNotice()
				synctest.Wait()
				if got := e.methods(n); !slices.Equal(got, tt.unverified) {
					t.Errorf("unverify: calls %v, want %v", got, tt.unverified)
				}
				quiet("unverify")

				n = len(e.rest.Calls())
				e.live.set(func(s *Settings) { s.HoneypotAction = ActionSoftban })
				e.advance(noticeTick)
				if got := e.methods(n); !slices.Equal(got, tt.afterSet) {
					t.Errorf("change: calls %v, want %v", got, tt.afterSet)
				}
				quiet("change")
				if tt.shadow && len(e.logs.Find("honeypot notice: would post")) != 1 {
					t.Errorf("would post logged %d times, want once", len(e.logs.Find("honeypot notice: would post")))
				}
				if tt.shadow {
					e.would.Want(t, shadowlog.Entry{Kind: shadowlog.KindNoticePost, Channel: honeypotCh})
				} else {
					e.would.Want(t)
				}
			})
		})
	}
}

// TestNoticeRetry: after a definite failure the next item waits 10 minutes, after a transient
// one a minute; a wanted-state change goes at once; the messages route isn't touched.
func TestNoticeRetry(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		err    error
		floor  time.Duration
		status string
	}{
		{"failed", missingPerms(), noticeRetryFailed, "Not posted"},
		{"retrying", apiErr(http.StatusInternalServerError, 0, "Internal Server Error"), noticeRetryTransient, "Trying again"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := &discordtest.Rest{}
				r.Fail(mPost, tt.err)
				e := newNoticeEnv(t, noticeOpts{rest: r})
				if got := e.status(); !strings.HasPrefix(got, tt.status) {
					t.Fatalf("status = %q, want %q…", got, tt.status)
				}
				posts := func() int { return len(e.rest.Created()) }
				e.advance(tt.floor - noticeTick)
				if posts() != 1 {
					t.Errorf("%d posts before the floor, want 1", posts())
				}
				e.advance(2 * noticeTick)
				if posts() != 2 {
					t.Errorf("%d posts past the floor, want 2", posts())
				}
				e.live.set(func(s *Settings) { s.HoneypotNoticeText = "Keep out." })
				e.advance(noticeTick)
				if posts() != 3 {
					t.Errorf("%d posts after a change, want 3", posts())
				}
				if st := e.m.queue.Stats().Routes[routeMessages]; st.Failures != 0 || st.Answers != 0 {
					t.Errorf("messages route %+v, want untouched", st)
				}
				// The notice's failures are its own: not the queue's Failed actions, no error log.
				if got := failedActions(t, e.m); got != 0 {
					t.Errorf("Failed actions = %d, want 0", got)
				}
				if len(e.logs.Errors()) != 0 || len(e.logs.Find("honeypot notice failed")) != 3 {
					t.Errorf("%d error logs, %d warnings; want none, one per try", len(e.logs.Errors()), len(e.logs.Find("honeypot notice failed")))
				}
			})
		})
	}
}

// TestNoticeShadowKeepsRow (must-fix 2): Shadow keeps a row of another channel, showing would
// post, then would delete when the notice is turned off, and writes nothing; the next start On
// deletes that old notice and posts.
func TestNoticeShadowKeepsRow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &discordtest.Rest{}
		old := botMessage(1, noticeBan)
		old.ChannelID = chanA
		r.SetMessage(old)
		store := newMemNotices()
		store.set(*rowOf(chanA, messageID(1)))
		shadow := newNoticeEnv(t, noticeOpts{shadow: true, rest: r, store: store})
		if got := shadow.status(); got != "Would post" {
			t.Errorf("Shadow status = %q, want Would post", got)
		}
		shadow.live.set(func(s *Settings) { s.HoneypotNotice = false })
		shadow.advance(noticeTick)
		if got := shadow.status(); got != "Would delete" {
			t.Errorf("Shadow, notice off: %q, want Would delete", got)
		}
		shadow.would.Want(t, shadowlog.Entry{Kind: shadowlog.KindNoticePost, Channel: honeypotCh}, shadowlog.Entry{Kind: shadowlog.KindNoticeDelete, Channel: chanA})
		if row, ok := store.row(); !ok || row != *rowOf(chanA, messageID(1)) || store.writeCount() != 0 || len(r.Calls()) != 0 {
			t.Errorf("Shadow: row %+v %v, %d row writes, calls %v; want the row kept, no call", row, ok, store.writeCount(), r.Methods())
		}

		on := newNoticeEnv(t, noticeOpts{rest: r, store: store})
		w := on.writes()
		if len(w) != 2 || w[0].Method != mDel || w[0].MessageID != messageID(1) || w[0].ChannelID != chanA ||
			w[1].Method != mPost || w[1].ChannelID != honeypotCh {
			t.Errorf("On writes %+v, want the old notice deleted, then a post", w)
		}
		if row, ok := store.row(); !ok || row != *rowOf(honeypotCh, 1) {
			t.Errorf("row %+v %v, want the new notice", row, ok)
		}
	})
}

// TestNoticeShadowAdopts (must-fix 2): Shadow writes a row only by adopting; a message gone
// later in Shadow is would post, its row kept.
func TestNoticeShadowAdopts(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &discordtest.Rest{}
		r.SetMessage(botMessage(3, "Hand-posted notice."))
		store := newMemNotices()
		e := newNoticeEnv(t, noticeOpts{shadow: true, rest: r, store: store})
		if row, ok := store.row(); !ok || row != *rowOf(honeypotCh, messageID(3)) {
			t.Errorf("row %+v %v, want the adopted message", row, ok)
		}
		if got := e.status(); got != "Would edit" || len(e.writes()) != 0 {
			t.Errorf("status %q, writes %+v; want Would edit, none", got, e.writes())
		}
		r.RemoveMessage(messageID(3))
		e.m.unverifyNotice()
		synctest.Wait()
		if got := e.status(); got != "Would post" || store.writeCount() != 1 || len(e.writes()) != 0 {
			t.Errorf("status %q, %d row writes; want Would post, the adoption's only", got, store.writeCount())
		}
	})
}

// TestNoticeAdoption (must-fix 3): the newest plain bot message is adopted, a link preview
// included, and edited into the card, on a server that never had a notice; a card is taken before a newer plain message; a github reference reply resent without its reference (a rich embed) and bot
// messages with components, attachments, a reference, a webhook or interaction metadata are
// skipped, others counted; with none, the scan is logged; an adopted message gone at its edit is
// logged as such and a notice posted.
func TestNoticeAdoption(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &discordtest.Rest{}
		older := botMessage(1, "An older bot message.")
		preview := botMessage(2, noticeBan)
		preview.Flags = 0
		preview.Embeds = []discord.Embed{{Type: discord.EmbedTypeLink, URL: "https://example.org"}}
		fallback := botMessage(3, "")
		fallback.Embeds = []discord.Embed{{Type: discord.EmbedTypeRich, Title: "example/app#123"}}
		buttons := botMessage(4, "With a button.")
		buttons.Components = []discord.LayoutComponent{discord.ActionRowComponent{}}
		file := botMessage(5, "With a file.")
		file.Attachments = []discord.Attachment{{ID: 9, Filename: "a.txt"}}
		replyTo := messageID(1)
		replied := botMessage(6, "A reply.")
		replied.MessageReference = &discord.MessageReference{MessageID: &replyTo}
		member := botMessage(7, "A member's message.")
		member.Author = discord.User{ID: userID}
		hook := snowflake.ID(77)
		webhook := botMessage(8, "Through a webhook.")
		webhook.WebhookID = &hook
		followUp := botMessage(9, "A tag's reply, its reference gone.")
		followUp.InteractionMetadata = &discord.InteractionMetadata{ID: 5, Type: discord.InteractionTypeApplicationCommand}
		for _, m := range []discord.Message{older, preview, fallback, buttons, file, replied, member, webhook, followUp} {
			r.SetMessage(m)
		}
		store := newMemNotices()
		e := newNoticeEnv(t, noticeOpts{rest: r, store: store})
		if row, ok := store.row(); !ok || row != *rowOf(honeypotCh, messageID(2)) {
			t.Errorf("row %+v %v, want the link preview's message", row, ok)
		}
		if got := e.methods(0); !slices.Equal(got, []string{mScan, mEdit}) {
			t.Errorf("calls %v, want the scan and an edit", got)
		}
		if m, _ := r.Message(messageID(2)); !isCard(&m) || m.Content != "" {
			t.Errorf("message %+v, want the card", m)
		}
		if len(e.logs.Find("honeypot notice: other bot messages left")) != 1 || len(e.logs.Find("honeypot notice: scan found no notice")) != 0 {
			t.Error("want the older bot message counted and no scan-found-none line")
		}
	})
	t.Run("a card before a newer plain message", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			r := &discordtest.Rest{}
			r.SetMessage(cardMessage(1, defaultCard()))
			r.SetMessage(botMessage(2, "Something else."))
			e := newNoticeEnv(t, noticeOpts{rest: r})
			if row, ok := e.store.row(); !ok || row != *rowOf(honeypotCh, messageID(1)) {
				t.Errorf("row %+v %v, want the card's", row, ok)
			}
			if got := e.methods(0); !slices.Equal(got, []string{mScan, mEdit}) {
				t.Errorf("calls %v, want the scan and an edit", got)
			}
		})
	})
	t.Run("adopted, gone at the edit", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			r := &discordtest.Rest{}
			r.SetMessage(cardMessage(1, defaultCard()))
			r.FailWhere(mEdit, discordtest.ErrUnknownMessage, func(c discordtest.Call) bool { return c.MessageID == messageID(1) })
			e := newNoticeEnv(t, noticeOpts{rest: r})
			if got := e.methods(0); !slices.Equal(got, []string{mScan, mEdit, mPost}) {
				t.Errorf("calls %v, want the scan, the failed edit, a post", got)
			}
			if len(e.logs.Find("honeypot notice: adopted message gone")) != 1 || len(e.logs.Find("honeypot notice: scan found no notice")) != 0 {
				t.Error("want the adopted message logged gone, not the scan finding none")
			}
		})
	})
	t.Run("none", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newNoticeEnv(t, noticeOpts{})
			if len(e.logs.Find("honeypot notice: scan found no notice")) != 1 {
				t.Error("no scan-found-none line")
			}
		})
	})
}

// TestNoticeRoute (must-fix 4): the notice's calls are observed under its own route: it runs
// while messages is paused, and its success leaves messages paused.
func TestNoticeRoute(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newNoticeEnv(t, noticeOpts{stopped: true})
		e.startQueue()
		for i := range 5 {
			e.m.queue.Enqueue(t.Context(), actionq.Item{
				Key: snowflake.ID(i + 1), Name: "deletes", Low: true, Routes: deleteRoutes,
				Run: func(ctx context.Context) error {
					actionq.Observe(ctx, routeMessages, apiErr(http.StatusBadGateway, 0, "Bad Gateway"))
					return nil
				},
			})
		}
		synctest.Wait()
		if st := e.m.queue.Stats().Routes[routeMessages]; st.State != "open" {
			t.Fatalf("messages %+v, want open", st)
		}
		e.startJob()
		st := e.m.queue.Stats().Routes
		if len(e.rest.Created()) != 1 || st[routeNotice].Successes != 2 || st[routeMessages].State != "open" ||
			st[routeMessages].Successes != 0 {
			t.Errorf("posts %d, routes %+v; want the notice posted, messages still open", len(e.rest.Created()), st)
		}
	})
}

// TestNoticeShortCalls: a hung read is cut at noticeCallTimeout, freeing the worker long before
// the action's minute; the item retries at its floor.
func TestNoticeShortCalls(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &discordtest.Rest{}
		r.Block(mScan)
		start := time.Now()
		e := newNoticeEnv(t, noticeOpts{rest: r})
		if got := e.status(); got != "Not posted yet" {
			t.Errorf("status %q while the read hangs, want Pending", got)
		}
		e.advance(noticeCallTimeout)
		want := start.Add(noticeCallTimeout + noticeRetryTransient).UTC().Format(time.RFC3339)
		h := e.m.Health(t.Context())
		if got := healthtest.Figure(&h, "Notice next try"); got != want || e.status() != "Trying again" {
			t.Errorf("status %q, next try %q, want a retry at %q", e.status(), got, want)
		}
		if b := e.m.queue.Stats().Bytes; b != 0 {
			t.Errorf("queue holds %d bytes, want the item done", b)
		}
		if c := r.Calls(); len(c) != 1 || !c[0].HasDeadline {
			t.Errorf("calls %+v, want one with a deadline", c)
		}
	})
}

// TestNoticeEvents: the applied message's delete, or a bulk delete naming it, makes the next item
// read it and repost; other deletes make no item; GuildReady and dropped deletes make one read;
// other drops nothing.
func TestNoticeEvents(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		send  func(e *noticeEnv, id snowflake.ID) error
		gone  bool
		calls []string
	}{
		{"delete", func(e *noticeEnv, id snowflake.ID) error {
			return e.m.onDelete(e.t.Context(), discordtest.GuildMessageDelete(nil, guildID, honeypotCh, id))
		}, true, []string{mGet, mScan, mPost}},
		{"bulk delete", func(e *noticeEnv, id snowflake.ID) error {
			return e.m.onBulkDelete(e.t.Context(), discordtest.BulkDelete(nil, guildID, honeypotCh, messageID(9), id))
		}, true, []string{mGet, mScan, mPost}},
		{"other delete", func(e *noticeEnv, _ snowflake.ID) error {
			return e.m.onDelete(e.t.Context(), discordtest.GuildMessageDelete(nil, guildID, honeypotCh, messageID(9)))
		}, false, nil},
		{"other bulk delete", func(e *noticeEnv, _ snowflake.ID) error {
			return e.m.onBulkDelete(e.t.Context(), discordtest.BulkDelete(nil, guildID, honeypotCh, messageID(9), messageID(10)))
		}, false, nil},
		{"ready", func(e *noticeEnv, _ snowflake.ID) error {
			return e.m.onNoticeReady(e.t.Context(), discordtest.GuildReady(nil, guildID))
		}, false, []string{mGet}},
		{"dropped deletes", func(e *noticeEnv, _ snowflake.ID) error {
			e.m.EventsDropped(e.t.Context(), core.EventDrops{Events: map[string]int64{"GuildMessageDeleteBulk": 2}})
			return nil
		}, false, []string{mGet}},
		{"dropped ready", func(e *noticeEnv, _ snowflake.ID) error {
			e.m.EventsDropped(e.t.Context(), core.EventDrops{Events: map[string]int64{"GuildReady": 1}})
			return nil
		}, false, []string{mGet}},
		{"dropped leaves", func(e *noticeEnv, _ snowflake.ID) error {
			e.m.EventsDropped(e.t.Context(), core.EventDrops{Events: map[string]int64{"GuildMemberLeave": 2}})
			return nil
		}, false, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newNoticeEnv(t, noticeOpts{})
				row, _ := e.store.row()
				n := len(e.rest.Calls())
				if tt.gone {
					e.rest.RemoveMessage(row.MessageID)
				}
				if err := tt.send(e, row.MessageID); err != nil {
					t.Fatal(err)
				}
				e.advance(time.Hour)
				if got := e.methods(n); !slices.Equal(got, tt.calls) {
					t.Errorf("calls %v, want %v", got, tt.calls)
				}
			})
		})
	}
}

// TestNoticeSeam: the event handlers and the drop observer make no Discord call (ADR 0014 §2).
func TestNoticeSeam(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newNoticeEnv(t, noticeOpts{stopped: true})
		e.m.notice.has, e.m.notice.row = true, *rowOf(honeypotCh, 1)
		done := e.rest.Forbid(t)
		ctx := t.Context()
		for _, err := range []error{
			e.m.onDelete(ctx, discordtest.GuildMessageDelete(nil, guildID, honeypotCh, 1)),
			e.m.onBulkDelete(ctx, discordtest.BulkDelete(nil, guildID, honeypotCh, 1, 2)),
			e.m.onNoticeReady(ctx, discordtest.GuildReady(nil, guildID)),
		} {
			if err != nil {
				t.Error(err)
			}
		}
		e.m.EventsDropped(ctx, core.EventDrops{Events: map[string]int64{"GuildMessageDelete": 1}})
		done()
		if c := e.rest.Calls(); len(c) != 0 {
			t.Errorf("calls %+v, want none", c)
		}
	})
}

// TestNoticeLowShare: past the queue's low share the notice item is refused uncounted while a
// ban is still admitted, and the job queues it again once the backlog is worked off.
func TestNoticeLowShare(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newNoticeEnv(t, noticeOpts{stopped: true})
		for i := range actionQueueSize / 2 {
			e.m.queue.Enqueue(t.Context(), actionq.Item{
				Key: snowflake.ID(i + 1), Name: "deletes", Low: true,
				Run: func(context.Context) error { return nil },
			})
		}
		e.m.noticeCheck(t.Context())
		e.m.notice.mu.Lock()
		queued := e.m.notice.queued
		e.m.notice.mu.Unlock()
		if st := e.m.queue.Stats(); st.Dropped != 0 || st.Reason != "" || queued {
			t.Errorf("dropped %d (%q), notice queued %v; want it refused uncounted", st.Dropped, st.Reason, queued)
		}
		if h := e.m.Health(t.Context()); strings.HasPrefix(healthtest.Problems(&h), "Actions: Full") {
			t.Errorf("health %s %q after a refused notice, want no drop", h.Worst(), healthtest.Problems(&h))
		}
		ban := make(chan struct{})
		e.m.queue.Enqueue(t.Context(), actionq.Item{
			Key: userID, Name: "honeypot", Class: classBan, Subject: userID,
			Run: func(context.Context) error { close(ban); return nil },
		})
		e.startQueue()
		waitFor(t, ban, "the ban")
		e.startJob()
		if c := e.rest.Created(); len(c) != 1 {
			t.Errorf("%d posts, want the notice once the backlog is gone", len(c))
		}
		if st := e.m.queue.Stats(); st.Dropped != 0 {
			t.Errorf("dropped %d, want none", st.Dropped)
		}
	})
}

// TestNoticeShutdown: a notice item still queued at shutdown is dropped uncounted; a post that
// landed though its call was cut is adopted by the next start, not posted again.
func TestNoticeShutdown(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &discordtest.Rest{}
		store := newMemNotices()
		first := newNoticeEnv(t, noticeOpts{rest: r, store: store, stopped: true})
		first.m.noticeCheck(t.Context())
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_ = first.m.queue.Drain(ctx) // cut on purpose: it reports the drop
		first.m.notice.mu.Lock()
		queued := first.m.notice.queued
		first.m.notice.mu.Unlock()
		if st := first.m.queue.Stats(); st.Dropped != 0 || queued {
			t.Errorf("dropped %d, queued %v; want the notice dropped uncounted", st.Dropped, queued)
		}

		r.SetMessage(cardMessage(4, defaultCard())) // the cut post, landed, with no row
		second := newNoticeEnv(t, noticeOpts{rest: r, store: store})
		if c := r.Created(); len(c) != 0 {
			t.Errorf("%d posts, want the landed one adopted", len(c))
		}
		if row, ok := store.row(); !ok || row != *rowOf(honeypotCh, messageID(4)) {
			t.Errorf("row %+v %v, want the adopted message", row, ok)
		}
		if got := second.status(); got != postedFigure(honeypotCh, messageID(4)) {
			t.Errorf("status %q", got)
		}
	})
}

// heldREST holds the notice's calls of method, once answered, until released.
type heldREST struct {
	*discordtest.Rest
	method  string
	release chan struct{}
	held    chan struct{}
}

func newHeldREST(r *discordtest.Rest, method string) *heldREST {
	return &heldREST{Rest: r, method: method, release: make(chan struct{}), held: make(chan struct{}, 1)}
}

func (h *heldREST) hold(method string) {
	if method == h.method {
		select {
		case h.held <- struct{}{}:
		default:
		}
		<-h.release
	}
}

func (h *heldREST) CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error) {
	m, err := h.Rest.CreateMessage(channelID, mc, opts...)
	h.hold(mPost)
	return m, err
}

func (h *heldREST) GetMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error) {
	m, err := h.Rest.GetMessage(channelID, messageID, opts...)
	h.hold(mGet)
	return m, err
}

func (h *heldREST) UpdateMessage(channelID, messageID snowflake.ID, mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error) {
	m, err := h.Rest.UpdateMessage(channelID, messageID, mu, opts...)
	h.hold(mEdit)
	return m, err
}

// TestNoticeChanges: two changes inside one tick make one edit; a change while an item runs
// makes a second item; the channel leaving the cache makes one item, after which the row names no message.
func TestNoticeChanges(t *testing.T) {
	t.Parallel()
	t.Run("two within a tick", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newNoticeEnv(t, noticeOpts{})
			n := len(e.rest.Calls())
			e.live.set(func(s *Settings) { s.HoneypotNoticeText = "First." })
			e.advance(2 * time.Second)
			e.live.set(func(s *Settings) { s.HoneypotNoticeText = "Second." })
			e.advance(time.Hour)
			text, _ := e.lastEdit()
			if got := e.methods(n); !slices.Equal(got, []string{mEdit}) || text != "Second." {
				t.Errorf("calls %v, want one edit to Second.", got)
			}
		})
	})
	t.Run("during an item", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			r := &discordtest.Rest{}
			h := newHeldREST(r, mPost)
			e := newNoticeEnv(t, noticeOpts{rest: r, stopped: true})
			e.m.rest = h
			e.startQueue()
			e.startJob()
			<-h.held
			e.live.set(func(s *Settings) { s.HoneypotNoticeText = "Changed." })
			close(h.release)
			e.advance(time.Hour)
			if got := e.methods(0); !slices.Equal(got, []string{mScan, mPost, mEdit}) {
				t.Errorf("calls %v, want the post, then an edit without a read", got)
			}
		})
	})
	t.Run("deleted before its post was recorded", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			// The post landed; before the item records it, it is deleted: the delete in the
			// honeypot while the item runs unverifies, so the next item reads it and reposts.
			r := &discordtest.Rest{}
			h := newHeldREST(r, mPost)
			e := newNoticeEnv(t, noticeOpts{rest: r, stopped: true})
			e.m.rest = h
			e.startQueue()
			e.startJob()
			<-h.held
			r.RemoveMessage(1)
			if err := e.m.onDelete(t.Context(), discordtest.GuildMessageDelete(nil, guildID, honeypotCh, 1)); err != nil {
				t.Fatal(err)
			}
			close(h.release)
			e.advance(time.Hour)
			if got := e.methods(0); !slices.Equal(got, []string{mScan, mPost, mGet, mScan, mPost}) {
				t.Errorf("calls %v, want a read after the post, then a repost", got)
			}
			if row, ok := e.store.row(); !ok || row.MessageID != 2 {
				t.Errorf("row %+v %v, want the repost", row, ok)
			}
		})
	})
	t.Run("other channels' deletes during an item", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			r := &discordtest.Rest{}
			h := newHeldREST(r, mPost)
			e := newNoticeEnv(t, noticeOpts{rest: r, stopped: true})
			e.m.rest = h
			e.startQueue()
			e.startJob()
			<-h.held
			if err := e.m.onDelete(t.Context(), discordtest.GuildMessageDelete(nil, guildID, chanA, 1)); err != nil {
				t.Fatal(err)
			}
			close(h.release)
			e.advance(time.Hour)
			if got := e.methods(0); !slices.Equal(got, []string{mScan, mPost}) {
				t.Errorf("calls %v, want the post alone", got)
			}
		})
	})
	t.Run("unverified during an item", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			// A ready unverifies; once its read found the message, the message is deleted: the
			// read's answer settles nothing, so the next item reads again and reposts.
			r := &discordtest.Rest{}
			e := newNoticeEnv(t, noticeOpts{rest: r})
			h := newHeldREST(r, mGet)
			e.m.rest = h
			row, _ := e.store.row()
			n := len(r.Calls())
			if err := e.m.onNoticeReady(t.Context(), discordtest.GuildReady(nil, guildID)); err != nil {
				t.Fatal(err)
			}
			<-h.held
			r.RemoveMessage(row.MessageID)
			if err := e.m.onDelete(t.Context(), discordtest.GuildMessageDelete(nil, guildID, honeypotCh, row.MessageID)); err != nil {
				t.Fatal(err)
			}
			close(h.release)
			e.advance(time.Hour)
			if got := e.methods(n); !slices.Equal(got, []string{mGet, mGet, mScan, mPost}) {
				t.Errorf("calls %v, want a second read, then a repost", got)
			}
		})
	})
	t.Run("channel leaves the cache", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newNoticeEnv(t, noticeOpts{})
			n := len(e.rest.Calls())
			e.rest.Fail(mGet, discordtest.ErrUnknownChannel)
			e.caches.RemoveChannel(honeypotCh)
			e.advance(time.Hour)
			if got := e.methods(n); !slices.Equal(got, []string{mGet}) {
				t.Errorf("calls %v, want one read", got)
			}
			if row, ok := e.store.row(); !ok || row != *rowOf(honeypotCh, 0) {
				t.Errorf("row %+v %v, want one without a message", row, ok)
			}
			if h := e.m.Health(t.Context()); h.Worst() != core.StateDegraded || e.status() != "Not posted" {
				t.Errorf("health %s %q", h.Worst(), e.status())
			}
		})
	})
}

// TestNoticeRowWriteFails: a failed row write keeps the row in memory and fails the item; the
// next writes it without posting again.
func TestNoticeRowWriteFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store := newMemNotices()
		store.setFail(errors.New("database down"))
		e := newNoticeEnv(t, noticeOpts{store: store})
		if !strings.HasPrefix(e.status(), "Trying again") {
			t.Errorf("status %q, want retrying", e.status())
		}
		store.setFail(nil)
		e.advance(noticeRetryTransient + noticeTick)
		if row, ok := store.row(); !ok || row.MessageID != 1 || len(e.rest.Created()) != 1 {
			t.Errorf("row %+v %v, %d posts; want the first post's row, one post", row, ok, len(e.rest.Created()))
		}
		if got := e.status(); got != postedFigure(honeypotCh, 1) {
			t.Errorf("status %q", got)
		}
	})
}

// TestNoticeRhythm: a wake-up between two ticks has the job compare at once and doesn't move the next tick.
func TestNoticeRhythm(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newNoticeEnv(t, noticeOpts{})
		e.advance(noticeTick / 2)
		n := len(e.rest.Calls())
		e.m.unverifyNotice()
		synctest.Wait()
		if got := e.methods(n); len(got) != 1 {
			t.Fatalf("woken: %q, want one read", got)
		}
		e.live.set(func(s *Settings) { s.HoneypotNoticeText = "Changed." })
		e.advance(noticeTick/2 - time.Nanosecond)
		if n := len(e.writes()); n != 1 {
			t.Errorf("%d writes before the tick, want the post alone", n)
		}
		e.advance(time.Nanosecond)
		if n := len(e.writes()); n != 2 {
			t.Errorf("%d writes at the tick, want the edit too", n)
		}
	})
}
