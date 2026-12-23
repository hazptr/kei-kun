package levels

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/levels/internal/queries"
	"github.com/hazptr/kei-kun/internal/people"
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
	// cardTimeout bounds making and sending one card: the reads, the names, the avatars
	// (avatarWait), waiting for a free drawer, drawing and the upload.
	cardTimeout = 15 * time.Second
)

// RankView is what a rank card shows (ADR 0015 §8).
type RankView struct {
	Member snowflake.ID
	// Name is the display name; Username stands in where no font can draw it.
	Name, Username string
	Avatar         string // people.Person's: a path on the CDN, "" for the default
	Level          int
	XP             int64 // total, stored plus unsaved
	Into           int64 // XP - Cum(Level)
	Need           int64 // Need(Level)
	// Rank is the member's place by stored XP among the members in the server with XP; 0 when
	// not ranked (no stored XP, or left).
	Rank     int
	Messages int64
	// Imported: an import set the XP, so Messages, counted only since, isn't shown.
	Imported bool
	// Role is the highest reward role the member holds, "" for none, and RoleColor its colour
	// (0xRRGGBB, 0 for none).
	Role      string
	RoleColor int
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
	imported     bool  // an import set their XP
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
	return storedRank{xp: r.Xp, messages: r.Messages, inServer: r.InServer, imported: r.Imported, rank: r.Rank}, true, nil
}

// answerLocales pick the printer of each output (i18n.Locales): the member's for what only they
// read, the server's for what everyone reads, a dashboard request's, and a command's descriptions.
type answerLocales interface {
	serverLocale
	ForInteraction(i discord.Interaction) *i18n.Printer
	ForRequest(r *http.Request) *i18n.Printer
	Descriptions(m core.Msg) map[discord.Locale]string
}

// Commands implements core.Commander: /rank and /leaderboard, for everyone, and /xp under levels.xp.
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
	}, m.leaderboardCommand(), m.xpCommand()}
}

// rankMember is whom a rank card is of.
type rankMember struct {
	person   people.Person
	username string
	roles    []snowflake.ID
}

// memberOf is user as a card shows them, mem nil when not in the server.
func (m *Module) memberOf(user discord.User, mem *discord.Member) rankMember {
	if mem == nil {
		return rankMember{person: people.FromUser(user), username: user.Username}
	}
	own := *mem // a copy: mem may be the interaction's own member
	own.User = user
	return rankMember{person: people.FromMember(m.guild, own), username: user.Username, roles: own.RoleIDs}
}

// rankTarget is whom /rank shows: the member option's user, else the invoker.
func (m *Module) rankTarget(data discord.SlashCommandInteractionData, e *handler.CommandEvent) (discord.User, rankMember) {
	if u, ok := data.OptUser(optMember); ok {
		if rm, ok := data.OptMember(optMember); ok {
			return u, m.memberOf(u, &rm.Member)
		}
		return u, m.memberOf(u, nil)
	}
	if rm := e.Member(); rm != nil {
		return e.User(), m.memberOf(e.User(), &rm.Member)
	}
	return e.User(), m.memberOf(e.User(), nil)
}

// slashRank answers /rank [member] [public] (ADR 0015 §8): one read, then the card, deferred.
// Ephemeral in the member's locale, unless public is set, the member may send messages in the
// channel and the channel is under its limit (§9): then in the channel, in the server's locale. A
// refused public answer comes ephemerally under a line saying why.
func (m *Module) slashRank(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	private := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	user, who := m.rankTarget(data, e)
	if user.Bot || user.System {
		return answer(e, ephemeralText(private.Text(msgBot())), "refuse /rank")
	}
	v, err := m.readRank(e.Ctx, &who)
	if err != nil {
		return fmt.Errorf("/rank: %w", err)
	}
	if v.XP == 0 {
		return answer(e, ephemeralText(private.Text(msgNoXp())), "answer /rank")
	}
	return m.answerCard(data, e, "/rank", func(ctx context.Context, p *i18n.Printer) (discord.MessageUpdate, error) {
		return m.rankCard(ctx, p, v, &who)
	})
}

// readRank is who's view from their stored row and the buffer, their role left out; its XP is 0
// for a member with none.
func (m *Module) readRank(ctx context.Context, who *rankMember) (RankView, error) {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	stored, _, err := m.rankDB.rank(ctx, who.person.ID)
	if err != nil {
		return RankView{}, err
	}
	return m.rankView(who, stored), nil
}

// rankView is the view of who from their stored row (zero without one) and the buffer's unsaved
// counts.
func (m *Module) rankView(who *rankMember, stored storedRank) RankView {
	id := who.person.ID
	xp, msgs := m.buf.unsavedCounts(id)
	total := min(stored.xp+int64(xp), MaxXP)
	level := Level(total)
	return RankView{
		Member: id, Name: cmp.Or(who.person.Name, id.String()), Username: cmp.Or(who.username, id.String()), Avatar: who.person.Avatar,
		Level: level, XP: total, Into: total - Cum(level), Need: Need(level), Rank: int(stored.rank),
		Messages: stored.messages + int64(msgs), Imported: stored.imported,
	}
}

// rankCard is the message of v's card, with who's reward role.
func (m *Module) rankCard(ctx context.Context, p *i18n.Printer, v RankView, who *rankMember) (discord.MessageUpdate, error) {
	rewards, err := m.roles.rewards(ctx)
	if err != nil {
		return discord.MessageUpdate{}, err
	}
	if role, ok := m.rewardHeld(rewards, who.roles); ok {
		v.Role, v.RoleColor = role.Name, role.Color
	}
	f, err := m.cards.rank(ctx, p, &v)
	if err != nil {
		return discord.MessageUpdate{}, err
	}
	return discord.MessageUpdate{Files: []*discord.File{f}}, nil
}

// rewardHeld is the reward role of the highest level among held, the higher role where a level has
// two; false when the member holds none.
func (m *Module) rewardHeld(rewards []reward, held []snowflake.ID) (discord.Role, bool) {
	var best discord.Role
	level := 0
	for _, rw := range rewards {
		if rw.level < level || !slices.Contains(held, rw.role) {
			continue
		}
		role, ok := m.roleCache.Role(m.guild, rw.role)
		if ok && (rw.level > level || role.Position > best.Position) {
			best, level = role, rw.level
		}
	}
	return best, level > 0
}

// answerCard answers a command with the card build makes: in the channel in the server's locale
// when its public option is set and mayPost allows it, else ephemerally in the member's, under a
// refusal's line. It defers first: names, avatars and drawing may take a while.
func (m *Module) answerCard(data discord.SlashCommandInteractionData, e *handler.CommandEvent, what string,
	build func(ctx context.Context, p *i18n.Printer) (discord.MessageUpdate, error),
) error {
	public, refusal, at := false, core.Msg{}, time.Time{}
	if data.Bool(optPublic) {
		public, refusal, at = m.mayPost(e)
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	if public {
		p = m.locales.ForServer()
	}
	content := ""
	if refusal.ID != "" {
		content = p.Text(refusal)
	}
	if err := e.DeferCreateMessage(!public); err != nil {
		if public { // nothing was posted: the channel's slot is given back
			m.public.release(e.Channel().ID(), at)
		}
		return fmt.Errorf("defer %s: %w", what, err)
	}
	// Past here a failure is in the channel too, as the host's error in place of the card.
	if err := editCard(e.Ctx, e.UpdateInteractionResponse, content, func(ctx context.Context) (discord.MessageUpdate, error) {
		return build(ctx, p)
	}); err != nil {
		return fmt.Errorf("answer %s: %w", what, err)
	}
	return nil
}

// updater edits an interaction's deferred answer (an event's UpdateInteractionResponse).
type updater func(mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error)

// editCard makes the card within cardTimeout and puts it, under content, in the deferred answer in
// place of what it showed. It pings nobody unless build allows a mention.
func editCard(ctx context.Context, update updater, content string,
	build func(ctx context.Context) (discord.MessageUpdate, error),
) error {
	ctx, cancel := context.WithTimeout(ctx, cardTimeout)
	defer cancel()
	mu, err := build(ctx)
	if err != nil {
		return err
	}
	if mu.Content == nil {
		mu.Content = &content
	}
	mu.Attachments = &[]discord.AttachmentUpdate{} // the page before's image goes
	if mu.AllowedMentions == nil {
		mu.AllowedMentions = &discord.AllowedMentions{}
	}
	_, err = update(mu, rest.WithCtx(ctx))
	return err
}

// mayPost reports whether /rank or /leaderboard may answer in the interaction's channel: the member may send
// messages there and the channel is under its limit, which this answer then counts against
// (from at) unless its deferral fails. Otherwise it returns the line saying why.
func (m *Module) mayPost(e *handler.CommandEvent) (ok bool, refusal core.Msg, at time.Time) {
	ch := e.Channel()
	if mem := e.Member(); mem == nil || !core.CanPostIn(ch, mem.Permissions) {
		return false, msgPublicDenied(), time.Time{}
	}
	now := m.mono()
	if wait, ok := m.public.allow(ch.ID(), now); !ok {
		return false, msgPublicCooldown(discordfmt.Relative(m.now().Add(wait))), time.Time{}
	}
	return true, core.Msg{}, now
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
