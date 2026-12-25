package levels

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/levels/internal/queries"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/posthere"
)

// /rank's command and option names: also its interaction path and data keys.
const (
	cmdRank   = "rank"
	optMember = "member"
)

// cardTimeout bounds making and sending one card: the reads, the names, the avatars
// (avatarWait), waiting for a free drawer, drawing and the upload.
const cardTimeout = 15 * time.Second

// RankView is what a rank card shows (ADR 0015 §8).
type RankView struct {
	Member snowflake.ID
	// Name is the display name; Username stands in where no font can draw it.
	Name, Username string
	Avatar         string // people.Person's: a path on the CDN, "" for the default
	Level          int
	XP             int64 // total, stored plus unsaved
	Week           int64 // earned this week, stored plus unsaved
	Into           int64 // XP - Cum(Level)
	Need           int64 // Need(Level)
	// Rank is the member's place by stored XP among the members in the server with XP; 0 when
	// not ranked (no stored XP, or left).
	Rank int
	// Messages is for the member page, the card doesn't show it. Imported: an import set the XP, so
	// Messages, counted only since, isn't shown there either.
	Messages int64
	Imported bool
	// Role is the highest reward role the member holds, "" for none, and RoleColor its colour
	// (0xRRGGBB, 0 for none).
	Role      string
	RoleColor int
	// Years is how many full years the member has been in the server: 0 in the first, and when that isn't known.
	Years int
	// Fixed is how many issues the member filed were fixed; rankFile adds it, the member page doesn't show it.
	Fixed int
	// Style is the look the member picked, as stored: what they have of it at Level is drawn.
	Style style
}

// rankDB reads a member's stored XP and rank.
type rankDB interface {
	// rank is user's stored row, with their XP of week w: ok false without one.
	rank(ctx context.Context, user snowflake.ID, w week) (row storedRank, ok bool, err error)
}

// storedRank is a member's xp row as /rank reads it.
type storedRank struct {
	xp, messages int64
	week         int64 // XP of the week asked for
	left         bool  // marked as having left the server
	imported     bool  // an import set their XP
	rank         int64 // 0: not ranked (left, or no XP)
	style        style
}

// pgRank is rankDB over the pool, for guild: one statement in one db.Read.
type pgRank struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

func (p pgRank) rank(ctx context.Context, user snowflake.ID, w week) (storedRank, bool, error) {
	var r queries.MemberRankRow
	err := db.Read(ctx, p.pool, func(q db.DBTX) error {
		var err error
		r, err = queries.New().MemberRank(ctx, q, queries.MemberRankParams{GuildID: db.ID64(p.guild), UserID: db.ID64(user), Week: w.date()})
		return err //nolint:wrapcheck // wrapped below
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return storedRank{}, false, nil
	}
	if err != nil {
		return storedRank{}, false, fmt.Errorf("read rank: %w", err)
	}
	return storedRank{
		xp: r.Xp, messages: r.Messages, week: r.WeekXp, left: !r.InServer, imported: r.Imported, rank: r.Rank,
		style: style{background: r.Background, color: r.Color},
	}, true, nil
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
	return []core.Command{{
		Create: discord.SlashCommandCreate{
			Name: cmdRank, Description: cmdDesc, DescriptionLocalizations: cmdLoc,
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
			Options: []discord.ApplicationCommandOption{
				discord.ApplicationCommandOptionUser{Name: optMember, Description: memberDesc, DescriptionLocalizations: memberLoc},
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
	joined   *time.Time // when they last joined, nil when Discord didn't say or they aren't in the server
}

// memberOf is user as a card shows them, mem nil when not in the server.
func (m *Module) memberOf(user discord.User, mem *discord.Member) rankMember {
	if mem == nil {
		return rankMember{person: people.FromUser(user), username: user.Username}
	}
	own := *mem // a copy: mem may be the interaction's own member
	own.User = user
	return rankMember{person: people.FromMember(m.guild, own), username: user.Username, roles: own.RoleIDs, joined: own.JoinedAt}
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

// slashRank answers /rank [member] (ADR 0015 §8): one read, then the card, deferred. Private or
// public as rank_answers says (answerCard).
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
	return m.answerCard(e, m.settings.Current().RankAnswers, "/rank", func(ctx context.Context, p *i18n.Printer) (discord.MessageUpdate, error) {
		return m.rankCard(ctx, p, v, &who)
	})
}

// readRank is who's view from their stored row and the buffer, their role left out; its XP is 0
// for a member with none.
func (m *Module) readRank(ctx context.Context, who *rankMember) (RankView, error) {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	w := m.thisWeek()
	stored, _, err := m.rankDB.rank(ctx, who.person.ID, w)
	if err != nil {
		return RankView{}, err
	}
	return m.rankView(who, stored, w), nil
}

// rankView is the view of who in week w from their stored row (zero without one) and the buffer's
// unsaved counts.
func (m *Module) rankView(who *rankMember, stored storedRank, w week) RankView {
	id := who.person.ID
	e := m.buf.entryOf(id)
	total, inWeek := min(stored.xp+int64(e.xp), MaxXP), stored.week
	if _, skew := m.clocks(); e.week(skew) == w {
		inWeek = min(inWeek+int64(e.xp), MaxXP)
	}
	level, years := Level(total), 0
	if who.joined != nil && !stored.left {
		years = fullYears(*who.joined, m.now())
	}
	return RankView{
		Member: id, Name: cmp.Or(who.person.Name, id.String()), Username: cmp.Or(who.username, id.String()), Avatar: who.person.Avatar,
		Level: level, XP: total, Week: inWeek, Into: total - Cum(level), Need: Need(level), Rank: int(stored.rank),
		Messages: stored.messages + int64(e.msgs), Imported: stored.imported, Years: years, Style: stored.style,
	}
}

// fullYears is how many anniversaries of from have passed at now, in UTC; one of February 29 is on March 1
// in other years.
func fullYears(from, now time.Time) int {
	from, now = from.UTC(), now.UTC()
	n := now.Year() - from.Year()
	if from.AddDate(n, 0, 0).After(now) {
		n--
	}
	return max(n, 0)
}

// rankCard is the message of v's card, with the Style button.
func (m *Module) rankCard(ctx context.Context, p *i18n.Printer, v RankView, who *rankMember) (discord.MessageUpdate, error) {
	f, err := m.rankFile(ctx, p, v, who)
	if err != nil {
		return discord.MessageUpdate{}, err
	}
	return discord.MessageUpdate{Files: []*discord.File{f}, Components: &[]discord.LayoutComponent{styleButton(p)}}, nil
}

// rankFile is v's card, with who's reward role and fixed issues.
func (m *Module) rankFile(ctx context.Context, p *i18n.Printer, v RankView, who *rankMember) (*discord.File, error) {
	rewards, err := m.roles.rewards(ctx)
	if err != nil {
		return nil, err
	}
	if role, ok := m.rewardHeld(rewards, who.roles); ok {
		v.Role, v.RoleColor = role.Name, role.Color
	}
	v.Fixed = m.fixedOf(ctx, who.person.ID)
	return m.cards.rank(ctx, p, &v)
}

// fixedOf is how many issues member filed were fixed; 0 when that can't be read in time, as another feature's
// number is no reason to go without a card.
func (m *Module) fixedOf(ctx context.Context, member snowflake.ID) int {
	bound, cancel := db.Bound(ctx)
	defer cancel()
	n, err := m.fixed(bound, member)
	if err != nil {
		m.log.WarnContext(ctx, "count fixed issues", slog.Uint64("member", uint64(member)), slog.Any("err", err))
		return 0
	}
	return n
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
// when answers is Public and nothing is in the way (posthere.Poster.Take), else ephemerally in the
// member's, with the Post here button. It defers first: names, avatars and drawing may take a while.
func (m *Module) answerCard(e *handler.CommandEvent, answers posthere.Answers, what string,
	build func(ctx context.Context, p *i18n.Printer) (discord.MessageUpdate, error),
) error {
	slot, public := m.postHere.Take(e.ApplicationCommandInteraction, answers)
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	if public {
		p = m.locales.ForServer()
	}
	if err := e.DeferCreateMessage(!public); err != nil {
		slot.Release() // nothing was posted
		return fmt.Errorf("defer %s: %w", what, err)
	}
	// Past here a failure is in the channel too, as the host's error in place of the card.
	if err := m.editCard(e.Ctx, e.UpdateInteractionResponse, "", func(ctx context.Context) (discord.MessageUpdate, error) {
		mu, err := build(ctx, p)
		if err == nil && !public {
			m.addPostHere(&mu, e.ApplicationCommandInteraction)
		}
		return mu, err
	}); err != nil {
		return fmt.Errorf("answer %s: %w", what, err)
	}
	return nil
}

// updater edits an interaction's deferred answer (an event's UpdateInteractionResponse).
type updater func(mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error)

// editCard makes the card within m.cardTimeout and puts it, under content, in the deferred answer in
// place of what it showed. It pings nobody unless build allows a mention.
func (m *Module) editCard(ctx context.Context, update updater, content string,
	build func(ctx context.Context) (discord.MessageUpdate, error),
) error {
	ctx, cancel := context.WithTimeout(ctx, m.cardTimeout)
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

// addPostHere puts the Post here button under mu, the private answer to i.
func (m *Module) addPostHere(mu *discord.MessageUpdate, i discord.Interaction) {
	var rows []discord.LayoutComponent
	if mu.Components != nil {
		rows = *mu.Components
	}
	rows = m.postHere.AddTo(rows, i, 0)
	mu.Components = &rows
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
