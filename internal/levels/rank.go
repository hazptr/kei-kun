package levels

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/levels/internal/queries"
)

// /rank's command and option names: also its interaction path and data keys.
const (
	cmdRank   = "rank"
	optMember = "member"
	optPublic = "public"
)

const (
	// publicEvery is a channel's limit on public answers (ADR 0015 §9): one per channel per 30 s.
	publicEvery = 30 * time.Second
	// barCells is the progress bar's width.
	barCells = 20
)

// RankView is what a rank answer shows (ADR 0015 §8).
type RankView struct {
	Member snowflake.ID
	Name   string // display name, escaped by the renderer
	Avatar string // CDN URL, "" for the default
	Level  int
	XP     int64 // total, stored plus unsaved
	Into   int64 // XP - Cum(Level)
	Need   int64 // Need(Level)
	// Rank is the member's place by stored XP among the members in the server with XP; 0 when
	// not ranked (no stored XP, or left).
	Rank     int
	Messages int64
}

// RankRenderer builds a rank answer; p is the printer of the answer's visibility (§13).
type RankRenderer interface {
	Render(ctx context.Context, p *i18n.Printer, v RankView) (discord.MessageCreate, error)
}

// EmbedRenderer renders a rank answer as an embed: the name and avatar, the level, the rank, the
// XP and messages, and the progress through the level as a text bar.
type EmbedRenderer struct{}

var _ RankRenderer = EmbedRenderer{}

// Render implements RankRenderer. The answer pings nobody.
func (EmbedRenderer) Render(_ context.Context, p *i18n.Printer, v RankView) (discord.MessageCreate, error) {
	place := msgRankUnranked()
	if v.Rank > 0 {
		place = msgRankPlace(v.Rank)
	}
	progress := msgRankProgress(bar(v.Into, v.Need), int(v.Into), int(v.Need), v.Level+1)
	if v.Level >= MaxLevel { // the cap lies inside the top level: no next level to show
		progress = msgRankMaxLevel(bar(1, 1))
	}
	e := discord.NewEmbed().
		WithTitle(discordfmt.Truncate(discordfmt.Inline(v.Name), 256)).
		WithColor(discordfmt.ColorBlue).
		WithDescription(p.Text(progress)).
		AddField(p.Text(msgRankLevel()), p.Text(msgRankNumber(v.Level)), true).
		AddField(p.Text(msgRankRank()), p.Text(place), true).
		AddField(p.Text(msgRankXp()), p.Text(msgRankNumber(int(v.XP))), true).
		AddField(p.Text(msgRankMessages()), p.Text(msgRankNumber(int(v.Messages))), true)
	if v.Avatar != "" {
		e = e.WithThumbnail(v.Avatar)
	}
	return discord.MessageCreate{Embeds: []discord.Embed{e}, AllowedMentions: &discord.AllowedMentions{}}, nil
}

// bar is the progress into / need as barCells cells, filled ones first, rounded down so a full
// bar means the level is reached.
func bar(into, need int64) string {
	filled := 0
	if need > 0 {
		filled = int(min(max(into, 0)*barCells/need, barCells))
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", barCells-filled)
}

// rankDB reads a member's stored XP and rank.
type rankDB interface {
	// rank is user's stored row: ok false without one.
	rank(ctx context.Context, user snowflake.ID) (row storedRank, ok bool, err error)
}

// storedRank is a member's xp row as /rank reads it.
type storedRank struct {
	xp, messages int64
	inServer     bool
	rank         int64 // 0: not ranked (left, or no XP)
}

// pgRank is rankDB over the pool, for guild: one statement in one db.Read.
type pgRank struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

func (p pgRank) rank(ctx context.Context, user snowflake.ID) (storedRank, bool, error) {
	var r queries.MemberRankRow
	err := db.Read(ctx, p.pool, func(q db.DBTX) error {
		var err error
		r, err = queries.New().MemberRank(ctx, q, queries.MemberRankParams{GuildID: db.ID64(p.guild), UserID: db.ID64(user)})
		return err //nolint:wrapcheck // wrapped below
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return storedRank{}, false, nil
	}
	if err != nil {
		return storedRank{}, false, fmt.Errorf("read rank: %w", err)
	}
	return storedRank{xp: r.Xp, messages: r.Messages, inServer: r.InServer, rank: r.Rank}, true, nil
}

// answerLocales pick the printer of each output (i18n.Locales): the member's for what only they
// read, the server's for what everyone reads, and a command's descriptions.
type answerLocales interface {
	serverLocale
	ForInteraction(i discord.Interaction) *i18n.Printer
	Descriptions(m core.Msg) map[discord.Locale]string
}

// Commands implements core.Commander: /rank and /leaderboard, for everyone.
func (m *Module) Commands() []core.Command {
	desc := func(msg core.Msg) (string, map[discord.Locale]string) {
		return msg.English(), m.locales.Descriptions(msg)
	}
	cmdDesc, cmdLoc := desc(msgCmdRank())
	memberDesc, memberLoc := desc(msgOptMember())
	publicDesc, publicLoc := desc(msgOptPublic())
	return []core.Command{{
		Create: discord.SlashCommandCreate{
			Name: cmdRank, Description: cmdDesc, DescriptionLocalizations: cmdLoc,
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
			Options: []discord.ApplicationCommandOption{
				discord.ApplicationCommandOptionUser{Name: optMember, Description: memberDesc, DescriptionLocalizations: memberLoc},
				discord.ApplicationCommandOptionBool{Name: optPublic, Description: publicDesc, DescriptionLocalizations: publicLoc},
			},
		},
		Caps:  map[string]core.CapID{"/" + cmdRank: core.Public},
		Mount: func(r handler.Router) { r.SlashCommand("/"+cmdRank, m.slashRank) },
	}, m.leaderboardCommand()}
}

// rankTarget is whom /rank shows: the member option's user and member (nil when not in the
// server), else the invoker.
func rankTarget(data discord.SlashCommandInteractionData, e *handler.CommandEvent) (discord.User, *discord.Member) {
	if u, ok := data.OptUser(optMember); ok {
		if rm, ok := data.OptMember(optMember); ok {
			return u, &rm.Member
		}
		return u, nil
	}
	if rm := e.Member(); rm != nil {
		return e.User(), &rm.Member
	}
	return e.User(), nil
}

// slashRank answers /rank [member] [public] (ADR 0015 §8): one read, no defer. Ephemeral in the
// member's locale, unless public is set, the member may send messages in the channel and the
// channel is under its limit (§9): then in the channel, in the server's locale. A refused public
// answer comes ephemerally under a line saying why.
func (m *Module) slashRank(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	private := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	if !m.settings.Current().Enabled {
		return answer(e, ephemeralText(private.Text(msgOff())), "refuse /rank")
	}
	user, mem := rankTarget(data, e)
	if user.Bot || user.System {
		return answer(e, ephemeralText(private.Text(msgBot())), "refuse /rank")
	}
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	stored, _, err := m.rankDB.rank(ctx, user.ID)
	if err != nil {
		return fmt.Errorf("/rank: %w", err)
	}
	v := m.rankView(user, mem, stored)
	if v.XP == 0 {
		return answer(e, ephemeralText(private.Text(msgNoXp())), "answer /rank")
	}
	public, refusal, at := false, core.Msg{}, time.Time{}
	if data.Bool(optPublic) {
		public, refusal, at = m.mayPost(e)
	}
	p := private
	if public {
		p = m.locales.ForServer()
	}
	mc, err := m.renderer.Render(ctx, p, v)
	if err != nil {
		if public {
			m.public.release(e.Channel().ID(), at)
		}
		return fmt.Errorf("/rank: render: %w", err)
	}
	mc.AllowedMentions = &discord.AllowedMentions{}
	if !public {
		mc.Flags |= discord.MessageFlagEphemeral
		if refusal.ID != "" {
			mc.Content = p.Text(refusal)
		}
	}
	if err := e.CreateMessage(mc); err != nil {
		if public { // nothing was posted: the channel's slot is given back
			m.public.release(e.Channel().ID(), at)
		}
		return fmt.Errorf("answer /rank: %w", err)
	}
	return nil
}

// rankView is the view of user (mem nil when not in the server) from their stored row (zero
// without one) and the buffer's unsaved counts.
func (m *Module) rankView(user discord.User, mem *discord.Member, stored storedRank) RankView {
	xp, msgs := m.buf.unsavedCounts(user.ID)
	total := min(stored.xp+int64(xp), MaxXP)
	level := Level(total)
	v := RankView{
		Member: user.ID, Name: user.EffectiveName(), Level: level, XP: total, Into: total - Cum(level),
		Need: Need(level), Rank: int(stored.rank), Messages: stored.messages + int64(msgs),
	}
	if a := user.AvatarURL(); a != nil {
		v.Avatar = *a
	}
	if mem != nil {
		own := *mem // a copy: mem may be the interaction's own member
		own.User, own.GuildID = user, m.guild
		v.Name = own.EffectiveName()
		if a := own.AvatarURL(); a != nil {
			v.Avatar = *a
		}
	}
	return v
}

// mayPost reports whether /rank or /leaderboard may answer in the interaction's channel: the member may send
// messages there and the channel is under its limit, which this answer then counts against
// (from at) until its post fails. Otherwise it returns the line saying why.
func (m *Module) mayPost(e *handler.CommandEvent) (ok bool, refusal core.Msg, at time.Time) {
	ch := e.Channel()
	if !canSend(ch, e.Member()) {
		return false, msgPublicDenied(), time.Time{}
	}
	now := m.mono()
	if wait, ok := m.public.allow(ch.ID(), now); !ok {
		return false, msgPublicCooldown(discordfmt.Relative(m.now().Add(wait))), time.Time{}
	}
	return true, core.Msg{}, now
}

// canSend reports whether the member may post in the interaction's channel: Send Messages, or
// Send Messages in Threads in a thread, as Discord resolved their permissions there.
func canSend(ch discord.InteractionChannel, mem *discord.ResolvedMember) bool {
	if mem == nil || ch.MessageChannel == nil {
		return false
	}
	need := discord.PermissionSendMessages
	if gc, ok := ch.MessageChannel.(discord.GuildChannel); ok && isThread(gc.Type()) {
		need = discord.PermissionSendMessagesInThreads
	}
	return mem.Permissions.Has(need) || mem.Permissions.Has(discord.PermissionAdministrator)
}

// isThread reports whether t is a thread.
func isThread(t discord.ChannelType) bool {
	return t == discord.ChannelTypeGuildPublicThread || t == discord.ChannelTypeGuildPrivateThread ||
		t == discord.ChannelTypeGuildNewsThread
}

// ephemeralText is an ephemeral answer of text, pinging nobody.
func ephemeralText(text string) discord.MessageCreate {
	return discord.MessageCreate{Content: text, Flags: discord.MessageFlagEphemeral, AllowedMentions: &discord.AllowedMentions{}}
}

// answer sends mc as the interaction's response, the error named by what.
func answer(e *handler.CommandEvent, mc discord.MessageCreate, what string) error {
	if err := e.CreateMessage(mc); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// publicLimit is the channel limit of public answers: one per channel per publicEvery, at most
// maxLimited channels held (the oldest evicted). A thread is its own channel. In memory: a
// restart forgets it.
type publicLimit struct {
	mu   sync.Mutex
	last map[snowflake.ID]time.Time // each channel's last public answer (mono)
}

func newPublicLimit() *publicLimit { return &publicLimit{last: map[snowflake.ID]time.Time{}} }

// allow reports whether ch may get a public answer at now, and if so counts it; if not, how long
// until it may.
func (l *publicLimit) allow(ch snowflake.ID, now time.Time) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.last[ch]; ok && now.Sub(t) < publicEvery {
		return publicEvery - now.Sub(t), false
	}
	if _, ok := l.last[ch]; !ok && len(l.last) >= maxLimited {
		evict(l.last, func(t time.Time) bool { return now.Sub(t) >= publicEvery })
	}
	l.last[ch] = now
	return 0, true
}

// release gives back the answer counted for ch at at, unless a later one took its place: the
// answer it allowed wasn't posted.
func (l *publicLimit) release(ch snowflake.ID, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.last[ch]; ok && t.Equal(at) {
		delete(l.last, ch)
	}
}
