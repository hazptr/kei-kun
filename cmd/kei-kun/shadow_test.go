package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/antispam"
	"github.com/hazptr/kei-kun/internal/autoresp"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extannounce"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/levels"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/sticky"
	"github.com/hazptr/kei-kun/internal/tags"
	"github.com/hazptr/kei-kun/internal/tagtext"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
	"github.com/hazptr/kei-kun/internal/welcome"
)

// The channels and the member of the Shadow tests through the host.
const (
	shadowChat   = snowflake.ID(1215000000000000041)
	shadowModLog = snowflake.ID(1215000000000000054)
	shadowMember = snowflake.ID(1215000000000000020)
)

// messageLog records the messages logged, for a test waiting on one.
type messageLog struct {
	mu   sync.Mutex
	msgs []string
}

func (*messageLog) Enabled(context.Context, slog.Level) bool { return true }

func (l *messageLog) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.msgs = append(l.msgs, r.Message)
	return nil
}

func (l *messageLog) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *messageLog) WithGroup(string) slog.Handler      { return l }

func (l *messageLog) has(msg string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.msgs, msg)
}

// shadowHost is the host main builds over set, every feature module Off but module, in mode,
// with the mod log set, on a recording REST fake; started, with its poster.
type shadowHost struct {
	h      *host.Host
	posts  *logpost.Poster
	shadow *shadowlog.Service
	pool   *pgxpool.Pool
	rest   *discordtest.Rest
	client *bot.Client
	logs   *messageLog
	errs   *errorCounter
}

func startShadowHost(t *testing.T, module string, mode core.Mode, set botSettings, setup func(c *bot.Client)) *shadowHost {
	t.Helper()
	return startModesHost(t, map[string]core.Mode{module: mode}, set, setup)
}

// startModesHost is startShadowHost with several modules built, each in its mode.
func startModesHost(t *testing.T, modes map[string]core.Mode, set botSettings, setup func(c *bot.Client)) *shadowHost {
	t.Helper()
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	set.modes = allModes(core.ModeOff)
	maps.Copy(set.modes, modes)
	set.shared = group[core.Shared]{src: core.Fixed(core.Shared{Locale: "en", Logs: core.LogChannels{Mod: shadowModLog}})}
	s := &shadowHost{pool: testdb.Pool(t), rest: &discordtest.Rest{}, logs: &messageLog{}, errs: &errorCounter{}}
	s.client = discordtest.Client(s.rest)
	s.client.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID}})
	if setup != nil {
		setup(s.client)
	}
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, set, s.pool, i18ntest.Catalog(t), s.client,
		readyGateway{}, boundGuard(t, discordtest.GuildID), nil, slog.New(slog.NewMultiHandler(s.logs, s.errs)), testOps())
	if err != nil {
		t.Fatal(err)
	}
	s.h, s.posts, s.shadow = built.host, built.posts, built.shadow
	if err := s.h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

// say is a member's message in the chat channel.
func (s *shadowHost) say(at time.Time, content string) {
	s.h.OnEvent(discordtest.GuildMessage(s.client, discord.Message{
		ID: snowflake.New(at), ChannelID: shadowChat, Content: content,
		Author: discord.User{ID: shadowMember, Username: "someone"},
	}))
}

// writes are the REST calls that changed Discord, the mod log's posts left out: what Shadow
// allows is reads and the mod log (ADR 0020 §1).
func (s *shadowHost) writes() []discordtest.Call {
	var out []discordtest.Call
	for _, c := range s.rest.Calls() {
		switch {
		case strings.HasPrefix(c.Method, "Get"):
		case c.Method == discordtest.MethodCreateMessage && c.ChannelID == shadowModLog:
		default:
			out = append(out, c)
		}
	}
	return out
}

// checkShadowLog fails t unless the shadow log holds want entries, all of module.
func (s *shadowHost) checkShadowLog(t *testing.T, module string, want int) {
	t.Helper()
	if err := s.shadow.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	var all, of int
	if err := s.pool.QueryRow(t.Context(), `SELECT count(*), count(*) FILTER (WHERE module = $1) FROM shadow_log`, module).Scan(&all, &of); err != nil {
		t.Fatal(err)
	}
	if all != want || of != want {
		t.Errorf("%d shadow log entries, %d of %s; want %d", all, of, module, want)
	}
}

// checkRegistered fails t unless the host registered module's commands exactly when it runs On
// (Shadow registers none, nor gates of its components: ADR 0020 §1).
func (s *shadowHost) checkRegistered(t *testing.T, module string, mode core.Mode, want ...string) {
	t.Helper()
	cmds := s.h.Commands()
	names := make([]string, 0, len(cmds))
	for _, c := range cmds {
		names = append(names, c.CommandName())
	}
	gates := 0
	for _, g := range s.h.Gates() {
		if g.Module == module {
			gates++
		}
	}
	for _, c := range want {
		if slices.Contains(names, c) != (mode == core.ModeOn) {
			t.Errorf("%s %s: /%s registered %v", module, mode, c, slices.Contains(names, c))
		}
	}
	if (gates > 0) != (mode == core.ModeOn) {
		t.Errorf("%s %s: %d gates", module, mode, gates)
	}
}

// silentOf is module's health row's silent switches.
func (s *shadowHost) silentOf(t *testing.T, module string) []string {
	t.Helper()
	rows := s.h.Health(t.Context())
	for i := range rows {
		if rows[i].Module == module {
			return rows[i].Health.Silent
		}
	}
	t.Fatalf("no health row for %s", module)
	return nil
}

// waitUpTo polls cond every 50 ms for up to d.
func waitUpTo(d time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return cond()
}

// TestTagsShadowThroughHost: tags on the host main builds, the tag set to
// delete its calls. In Shadow a prefix call reaches Discord with no write (no reply, no delete;
// only reads and mod log posts get through) and /tag isn't registered; On, the same call is
// answered in the channel and then deleted, so the test sees the writes it guards against.
func TestTagsShadowThroughHost(t *testing.T) {
	t.Parallel()
	for _, mode := range []core.Mode{core.ModeShadow, core.ModeOn} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			set := defaultSettings()
			set.tags.src = core.Fixed(tags.Settings{Prefix: "!"})
			s := startShadowHost(t, "tags", mode, set, nil)
			s.checkRegistered(t, "tags", mode, "tag", "tags")
			addTag(t, s, "cf", "Cloudflare")
			at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
			s.say(at, "!cf")
			stopHost(t, s.h, s.posts)
			s.checkShadowLog(t, "tags", map[core.Mode]int{core.ModeShadow: 1}[mode])
			w := s.writes()
			switch mode {
			case core.ModeShadow:
				if len(w) != 0 {
					t.Errorf("Discord writes in Shadow: %+v", w)
				}
				if !s.logs.has("would answer tag") {
					t.Error("no would answer tag log")
				}
			default:
				if len(w) != 2 || w[0].Method != discordtest.MethodCreateMessage || w[0].ChannelID != shadowChat ||
					w[1].Method != discordtest.MethodDeleteMessage || w[1].MessageID != snowflake.New(at) {
					t.Errorf("writes On %+v, want the tag's reply, then the call deleted", w)
				}
			}
			if errs := s.errs.errors(); len(errs) != 0 {
				t.Errorf("error records: %q", errs)
			}
		})
	}
}

// TestShadowLogDeletesThroughHost: on the host main builds, a message's delete, a bulk delete, and the
// delete of a thread or a channel each blank the entry of a tag call.
func TestShadowLogDeletesThroughHost(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	call, g := snowflake.New(at), discordtest.GuildID
	for name, ev := range map[string]bot.Event{
		"message": discordtest.GuildMessageDelete(nil, g, shadowChat, call),
		"bulk":    discordtest.BulkDelete(nil, g, shadowChat, call),
		"thread":  discordtest.ThreadDelete(nil, g, 1, shadowChat, discord.GuildThread{}),
		"channel": discordtest.ChannelDelete(nil, g, shadowChat, nil),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			set := defaultSettings()
			set.tags.src = core.Fixed(tags.Settings{Prefix: "!"})
			s := startShadowHost(t, "tags", core.ModeShadow, set, nil)
			addTag(t, s, "cf", "Cloudflare")
			s.say(at, "!cf")
			s.h.OnEvent(ev)
			stopHost(t, s.h, s.posts)
			s.checkShadowLog(t, "tags", 1)
			var gone bool
			if err := s.pool.QueryRow(t.Context(), `SELECT content = '' AND detail ? 'deleted' FROM shadow_log`).Scan(&gone); err != nil || !gone {
				t.Errorf("entry blanked: %v, %v", gone, err)
			}
		})
	}
}

// addTag creates a tag through the built module's cores, as the Tags page does (a DB-only
// action, which works in Shadow too), set to delete its calls, and reloads its index.
func addTag(t *testing.T, s *shadowHost, name, content string) {
	t.Helper()
	for _, m := range s.h.Modules() {
		tm, ok := m.(*tags.Module)
		if !ok {
			continue
		}
		p, refusal, err := tm.PrepareCreate(t.Context(), tags.Actor{ID: shadowMember, Via: tags.ViaDashboard}, name, tags.Body{Content: content},
			tags.Options{DeleteCall: true})
		if err != nil || refusal.ID != "" {
			t.Fatalf("prepare: %v %v", refusal, err)
		}
		if _, refusal, err := p.Run(t.Context()); err != nil || refusal.ID != "" {
			t.Fatalf("create: %v %v", refusal, err)
		}
		tm.Reload(t.Context())
		return
	}
	t.Fatal("tags not built")
}

// TestAutorespShadowThroughHost: auto responses on the host main builds, a rule set to delete what
// it answers. In Shadow a matching message is logged as would answer with no Discord write; On, it
// is answered in the channel and then deleted. The module has no command or component to register.
func TestAutorespShadowThroughHost(t *testing.T) {
	t.Parallel()
	for _, mode := range []core.Mode{core.ModeShadow, core.ModeOn} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			s := startShadowHost(t, "autoresp", mode, defaultSettings(), nil)
			addAutoResponse(t, s, autoresp.RuleInput{
				Name: "help", MatchType: autoresp.MatchWord, Pattern: "help", Response: "See the guide", DeleteMessage: true,
				Cooldown: "10s", Enabled: true,
			})
			at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
			s.say(at, "help me")
			stopHost(t, s.h, s.posts)
			s.checkShadowLog(t, autoresp.Name, map[core.Mode]int{core.ModeShadow: 1}[mode])
			w := s.writes()
			switch mode {
			case core.ModeShadow:
				if len(w) != 0 {
					t.Errorf("Discord writes in Shadow: %+v", w)
				}
				if !s.logs.has("would answer") {
					t.Error("no would answer log")
				}
			default:
				if len(w) != 2 || w[0].Method != discordtest.MethodCreateMessage || w[0].ChannelID != shadowChat ||
					w[1].Method != discordtest.MethodDeleteMessage || w[1].MessageID != snowflake.New(at) {
					t.Errorf("writes On %+v, want the response, then the message deleted", w)
				}
			}
			if errs := s.errs.errors(); len(errs) != 0 {
				t.Errorf("error records: %q", errs)
			}
		})
	}
}

// TestAutorespTagThroughHost: a rule answers with a tag of the tags module main builds beside it, On
// or in Shadow; without one, main gives it no tags.
func TestAutorespTagThroughHost(t *testing.T) {
	t.Parallel()
	for _, mode := range []core.Mode{core.ModeShadow, core.ModeOn} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			s := startModesHost(t, map[string]core.Mode{autoresp.Name: core.ModeOn, "tags": mode}, defaultSettings(), nil)
			addTag(t, s, "guide", "See {user}'s guide")
			var id int64
			for _, m := range s.h.Modules() {
				if tm, ok := m.(*tags.Module); ok {
					id = tm.Source().Tags()[0].ID
				}
			}
			addAutoResponse(t, s, autoresp.RuleInput{
				Name: "help", MatchType: autoresp.MatchWord, Pattern: "help", TagID: &id, Cooldown: "10s", Enabled: true,
			})
			s.say(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), "help me")
			stopHost(t, s.h, s.posts)
			if w := s.writes(); len(w) != 1 || w[0].Method != discordtest.MethodCreateMessage || w[0].Message.Content != "See someone's guide" {
				t.Errorf("writes %+v, want the tag's text", w)
			}
			if errs := s.errs.errors(); len(errs) != 0 {
				t.Errorf("error records: %q", errs)
			}
		})
	}
	set := defaultSettings()
	set.modes = allModes(core.ModeOff)
	client := discordtest.Client(&discordtest.Rest{})
	fb := testFeatureBuild(t, set, client, nil)
	d := featureDeps{guild: discordtest.GuildID, set: set, client: client, log: slog.New(slog.DiscardHandler)}
	if src := tagTexts(tagsModule(fb, d)); src != (tagtext.Off{}) {
		t.Errorf("tags Off: source %#v", src)
	}
}

// addAutoResponse creates a rule through the built module's dashboard route (a DB-only action,
// which works in Shadow too).
func addAutoResponse(t *testing.T, s *shadowHost, in autoresp.RuleInput) {
	t.Helper()
	s.post(t, autoresp.Name, autoresp.PathRules, in)
}

// post sends in as JSON to the POST route path of module's dashboard section, as the owner.
func (s *shadowHost) post(t *testing.T, module, path string, in any) {
	t.Helper()
	i := slices.IndexFunc(s.h.Modules(), func(m core.Module) bool { return m.Name() == module })
	m, ok := s.h.Modules()[i].(webapi.Provider)
	if !ok {
		t.Fatalf("%s not built", module)
	}
	section, err := webapi.Collect(m)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(webapi.WithViewer(r.Context(), webapi.Viewer{
		UserID: shadowMember, Name: "someone", Member: core.Member{Permissions: discord.PermissionAdministrator},
	}))
	for _, ep := range section.Endpoints {
		if ep.Method == http.MethodPost && ep.Path == path {
			if err := ep.Serve(httptest.NewRecorder(), r); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no route POST %s", path)
}

// TestWelcomeShadowThroughHost: a join on the host main builds, the welcome being a tag of the tags
// module beside it, itself in Shadow. In Shadow the join is logged as would welcome with no Discord
// write; On, the tag is posted, and it alone pings the new member.
func TestWelcomeShadowThroughHost(t *testing.T) {
	t.Parallel()
	for _, mode := range []core.Mode{core.ModeShadow, core.ModeOn} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			set := defaultSettings()
			set.welcome.src = core.Fixed(welcome.Settings{Channel: shadowChat, Tag: "Hello"})
			m := discord.Member{User: discord.User{ID: shadowMember, Username: "a_b"}, GuildID: discordtest.GuildID}
			s := startModesHost(t, map[string]core.Mode{welcome.Name: mode, "tags": core.ModeShadow}, set, func(c *bot.Client) {
				c.Caches.AddChannel(textChannel(t, shadowChat))
				c.Caches.AddMember(m)
			})
			addTag(t, s, "hello", "Welcome {mention} {user}")
			s.h.OnEvent(discordtest.MemberJoin(s.client, discordtest.GuildID, m))
			stopHost(t, s.h, s.posts)
			s.checkShadowLog(t, welcome.Name, map[core.Mode]int{core.ModeShadow: 1}[mode])
			w := s.writes()
			switch mode {
			case core.ModeShadow:
				if len(w) != 0 {
					t.Errorf("Discord writes in Shadow: %+v", w)
				}
				if !s.logs.has("would welcome") {
					t.Error("no would welcome log")
				}
			default:
				if len(w) != 1 || w[0].Method != discordtest.MethodCreateMessage || w[0].ChannelID != shadowChat ||
					w[0].Message.Content != "Welcome "+discord.UserMention(shadowMember)+` a\_b` ||
					!slices.Equal(w[0].Message.AllowedMentions.Users, []snowflake.ID{shadowMember}) {
					t.Errorf("writes On %+v, want the tag, pinging the new member", w)
				}
			}
			if errs := s.errs.errors(); len(errs) != 0 {
				t.Errorf("error records: %q", errs)
			}
		})
	}
}

// textChannel is a text channel id of the bound server.
func textChannel(t *testing.T, id snowflake.ID) discord.GuildTextChannel {
	t.Helper()
	var ch discord.GuildTextChannel
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":0,"guild_id":"%d","name":"chat"}`, id, discordtest.GuildID), &ch); err != nil {
		t.Fatal(err)
	}
	return ch
}

// TestStickyShadowThroughHost: a sticky on the host main builds. In Shadow it is logged as would
// post with no Discord call in its channel; On, it is posted.
func TestStickyShadowThroughHost(t *testing.T) {
	t.Parallel()
	for _, mode := range []core.Mode{core.ModeShadow, core.ModeOn} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			s := startShadowHost(t, sticky.Name, mode, defaultSettings(), func(c *bot.Client) {
				c.Caches.AddChannel(textChannel(t, shadowChat))
			})
			s.post(t, sticky.Name, sticky.PathStickies, sticky.CreateSticky{ChannelID: shadowChat, Sticky: sticky.Input{
				Kind: sticky.KindText, Content: "Read first", Quiet: "30s", Every: 10, Enabled: true,
			}})
			done := func() bool { return s.logs.has("would post sticky") }
			if mode == core.ModeOn {
				done = func() bool { return len(s.writes()) > 0 }
			}
			waitFor(t, "the sticky is due", done)
			stopHost(t, s.h, s.posts)
			s.checkShadowLog(t, sticky.Name, map[core.Mode]int{core.ModeShadow: 1}[mode])
			w := s.writes()
			switch mode {
			case core.ModeShadow:
				for _, c := range s.rest.Calls() {
					if c.ChannelID == shadowChat {
						t.Errorf("Discord call in Shadow: %+v", c)
					}
				}
				if len(w) != 0 {
					t.Errorf("Discord writes in Shadow: %+v", w)
				}
			default:
				if len(w) != 1 || w[0].Method != discordtest.MethodCreateMessage || w[0].ChannelID != shadowChat {
					t.Errorf("writes On %+v, want the sticky", w)
				}
			}
			if errs := s.errs.errors(); len(errs) != 0 {
				t.Errorf("error records: %q", errs)
			}
		})
	}
}

// TestLevelsShadowThroughHost: levels on the host main builds, reward roles on, announcements
// here. In Shadow a level-up is logged as would announce with no Discord write and /rank isn't
// registered; On, it is announced in the channel. One flush (10 s) each.
func TestLevelsShadowThroughHost(t *testing.T) {
	t.Parallel()
	for _, mode := range []core.Mode{core.ModeShadow, core.ModeOn} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			set := defaultSettings()
			ls := levels.DefaultSettings()
			ls.RewardRoles, ls.Announce, ls.XPMin, ls.XPMax = true, levels.AnnounceHere, 1000, 1000
			set.levels.src = core.Fixed(ls)
			s := startShadowHost(t, "levels", mode, set, nil)
			s.checkRegistered(t, "levels", mode, "rank", "leaderboard", "xp")
			s.say(time.Now(), "hello")
			done := func() bool {
				if mode == core.ModeShadow {
					return s.logs.has("would announce")
				}
				return len(s.writes()) > 0
			}
			if !waitUpTo(30*time.Second, done) {
				t.Fatalf("%s: no level-up handled", mode)
			}
			if mode == core.ModeShadow && len(s.silentOf(t, "levels")) != 0 {
				t.Errorf("silent in Shadow: %q", s.silentOf(t, "levels"))
			}
			stopHost(t, s.h, s.posts)
			s.checkShadowLog(t, "levels", map[core.Mode]int{core.ModeShadow: 1}[mode])
			w := s.writes()
			switch mode {
			case core.ModeShadow:
				if len(w) != 0 {
					t.Errorf("Discord writes in Shadow: %+v", w)
				}
			default:
				if len(w) != 1 || w[0].Method != discordtest.MethodCreateMessage || w[0].ChannelID != shadowChat {
					t.Errorf("writes On %+v, want the announcement", w)
				}
			}
		})
	}
}

// TestAntispamNoticeShadowThroughHost: anti-spam on the host main builds with a honeypot channel
// and its notice on. In Shadow the notice's job reads the channel, logs that it would post and
// writes nothing; On it posts the notice in the honeypot.
func TestAntispamNoticeShadowThroughHost(t *testing.T) {
	t.Parallel()
	const honeypot = snowflake.ID(1215000000000000046)
	for _, mode := range []core.Mode{core.ModeShadow, core.ModeOn} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			set := defaultSettings()
			as := antispam.DefaultSettings()
			as.HoneypotChannel = honeypot
			set.antispam.src = core.Fixed(as)
			var ch discord.UnmarshalChannel
			if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":0,"guild_id":"%d","name":"honeypot"}`,
				honeypot, discordtest.GuildID), &ch); err != nil {
				t.Fatal(err)
			}
			text, ok := ch.Channel.(discord.GuildChannel)
			if !ok {
				t.Fatalf("%T", ch.Channel)
			}
			s := startShadowHost(t, "antispam", mode, set, func(c *bot.Client) { c.Caches.AddChannel(text) })
			done := func() bool {
				if mode == core.ModeShadow {
					return s.logs.has("honeypot notice: would post")
				}
				return len(s.writes()) > 0
			}
			if !waitUpTo(30*time.Second, done) {
				t.Fatalf("%s: no notice handled", mode)
			}
			stopHost(t, s.h, s.posts)
			s.checkShadowLog(t, "antispam", map[core.Mode]int{core.ModeShadow: 1}[mode])
			w := s.writes()
			switch mode {
			case core.ModeShadow:
				if len(w) != 0 {
					t.Errorf("Discord writes in Shadow: %+v", w)
				}
			default:
				if len(w) != 1 || w[0].Method != discordtest.MethodCreateMessage || w[0].ChannelID != honeypot {
					t.Errorf("writes On %+v, want the notice", w)
				}
			}
		})
	}
}

// TestRepoModulesShadowThroughHost: github and extannounce on the host main builds. Their
// passive paths need GitHub or a fetched index (module tests: github's TestShadowNoDiscordWrite,
// extannounce's TestShadowWouldAnnounce); here Shadow registers neither /issue nor the Dismiss
// button, On does, neither reports a silent switch in Shadow, and nothing writes.
func TestRepoModulesShadowThroughHost(t *testing.T) {
	t.Parallel()
	for _, module := range []string{"github", extannounce.Name} {
		for _, mode := range []core.Mode{core.ModeShadow, core.ModeOn} {
			t.Run(module+" "+string(mode), func(t *testing.T) {
				t.Parallel()
				set := defaultSettings()
				gs := github.DefaultSettings()
				gs.Hints = github.HintsTrial
				gs.Repositories = []github.Repository{{Repo: "example-org/app", Match: github.MatchOn}}
				set.github.src = core.Fixed(gs)
				s := startShadowHost(t, module, mode, set, nil)
				if module == "github" {
					s.checkRegistered(t, module, mode, "issue")
					if got := s.silentOf(t, module); (mode == core.ModeShadow) != (len(got) == 0) {
						t.Errorf("silent %q in %s", got, mode)
					}
				}
				stopHost(t, s.h, s.posts)
				if w := s.writes(); len(w) != 0 {
					t.Errorf("Discord writes: %+v", w)
				}
			})
		}
	}
}
