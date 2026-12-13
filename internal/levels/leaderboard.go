package levels

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/levels/internal/queries"
)

const (
	// cmdLeaderboard is /leaderboard's name and interaction path.
	cmdLeaderboard = "leaderboard"
	// lbPath is the page buttons' path under the module's "/levels": the custom ID is
	// "/levels/lb/<n|p>/<invoker>/<xp>/<user>/<rank>/<ordinal>", base 36 (lbID).
	lbPath = "/lb"
	// lbPageSize is a page's rows (ADR 0015 §9).
	lbPageSize = 10
	// lbNext and lbPrev are the custom ID's directions.
	lbNext, lbPrev = "n", "p"
)

// LeaderboardView is one page of the leaderboard: its rows in order and the page buttons' custom
// IDs, each with whether there is a page that way.
type LeaderboardView struct {
	Rows             []LeaderboardRow
	PrevID, NextID   string
	HasPrev, HasNext bool
}

// LeaderboardRow is a member's line.
type LeaderboardRow struct {
	Rank   int // equal XP, equal rank (1, 2, 2, 4)
	Member snowflake.ID
	Level  int
	XP     int64 // stored
}

// LeaderboardRenderer builds a leaderboard page; p is the printer of the page's visibility (§13).
type LeaderboardRenderer interface {
	RenderLeaderboard(ctx context.Context, p *i18n.Printer, v LeaderboardView) (discord.MessageCreate, error)
}

// TextLeaderboard renders a page as the message's text: a heading and a line per member with
// their mention, then the Previous and Next buttons. The mentions are in the text rather than an
// embed, so Discord resolves every member's name from the message itself, whatever the reader's
// client has loaded and whether or not the member is still in the server; they ping nobody.
type TextLeaderboard struct{}

var _ LeaderboardRenderer = TextLeaderboard{}

// RenderLeaderboard implements LeaderboardRenderer. Ten lines of at most ~90 characters stay far
// inside Discord's 2,000.
func (TextLeaderboard) RenderLeaderboard(_ context.Context, p *i18n.Printer, v LeaderboardView) (discord.MessageCreate, error) {
	lines := make([]string, 0, 1+len(v.Rows))
	lines = append(lines, p.Text(msgLbTitle()))
	for _, r := range v.Rows {
		lines = append(lines, p.Text(msgLbLine(r.Rank, discord.UserMention(r.Member), r.Level, int(r.XP))))
	}
	return discord.MessageCreate{
		Content: strings.Join(lines, "\n"),
		Components: []discord.LayoutComponent{discord.NewActionRow(
			discord.NewSecondaryButton(p.Text(msgLbPrevious()), v.PrevID).WithDisabled(!v.HasPrev),
			discord.NewSecondaryButton(p.Text(msgLbNext()), v.NextID).WithDisabled(!v.HasNext),
		)},
		AllowedMentions: &discord.AllowedMentions{},
	}, nil
}

// lbRow is a leaderboard row as stored.
type lbRow struct {
	user snowflake.ID
	xp   int64
}

// lbReader reads the leaderboard: the members in the server with XP, in the order (xp DESC,
// user), inside one read.
type lbReader interface {
	// top is the first n rows.
	top(ctx context.Context, n int) ([]lbRow, error)
	// after is the n rows after (xp, user), in order.
	after(ctx context.Context, xp int64, user snowflake.ID, n int) ([]lbRow, error)
	// before is the n rows before (xp, user), nearest first.
	before(ctx context.Context, xp int64, user snowflake.ID, n int) ([]lbRow, error)
	// bottom is the last n rows, last first.
	bottom(ctx context.Context, n int) ([]lbRow, error)
	// position is the rows with more XP than xp, and those with xp and a lower ID than user.
	position(ctx context.Context, xp int64, user snowflake.ID) (above, tiedBefore int64, err error)
}

// leaderboardDB runs fn in one read of the leaderboard.
type leaderboardDB interface {
	readBoard(ctx context.Context, fn func(r lbReader) error) error
}

// pgBoard is leaderboardDB over the pool, for guild: one db.Read.
type pgBoard struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

func (p pgBoard) readBoard(ctx context.Context, fn func(r lbReader) error) error {
	err := db.Read(ctx, p.pool, func(q db.DBTX) error { return fn(pgBoardTx{q: q, guild: p.guild}) })
	if err != nil {
		return fmt.Errorf("read leaderboard: %w", err)
	}
	return nil
}

// pgBoardTx is lbReader in one read.
type pgBoardTx struct {
	q     db.DBTX
	guild snowflake.ID
}

// boardRows converts any of the generated row types, all {UserID, Xp}.
func boardRows[R ~struct {
	UserID int64
	Xp     int64
}](in []R, err error,
) ([]lbRow, error) {
	if err != nil {
		return nil, err
	}
	out := make([]lbRow, len(in))
	for i, r := range in {
		s := struct {
			UserID int64
			Xp     int64
		}(r)
		out[i] = lbRow{user: snowflake.ID(s.UserID), xp: s.Xp} //nolint:gosec // a snowflake stored as bigint
	}
	return out, nil
}

func (t pgBoardTx) top(ctx context.Context, n int) ([]lbRow, error) {
	return boardRows(queries.New().LeaderboardTop(ctx, t.q, queries.LeaderboardTopParams{
		GuildID: db.ID64(t.guild), N: int32(n), //nolint:gosec // a page, ≤ 11
	}))
}

func (t pgBoardTx) after(ctx context.Context, xp int64, user snowflake.ID, n int) ([]lbRow, error) {
	return boardRows(queries.New().LeaderboardAfter(ctx, t.q, queries.LeaderboardAfterParams{
		GuildID: db.ID64(t.guild), Xp: xp, UserID: db.ID64(user), N: int32(n), //nolint:gosec // a page, ≤ 11
	}))
}

func (t pgBoardTx) before(ctx context.Context, xp int64, user snowflake.ID, n int) ([]lbRow, error) {
	return boardRows(queries.New().LeaderboardBefore(ctx, t.q, queries.LeaderboardBeforeParams{
		GuildID: db.ID64(t.guild), Xp: xp, UserID: db.ID64(user), N: int32(n), //nolint:gosec // a page, ≤ 11
	}))
}

func (t pgBoardTx) bottom(ctx context.Context, n int) ([]lbRow, error) {
	return boardRows(queries.New().LeaderboardBottom(ctx, t.q, queries.LeaderboardBottomParams{
		GuildID: db.ID64(t.guild), N: int32(n), //nolint:gosec // a page, ≤ 11
	}))
}

func (t pgBoardTx) position(ctx context.Context, xp int64, user snowflake.ID) (above, tiedBefore int64, err error) {
	r, err := queries.New().LeaderboardPosition(ctx, t.q, queries.LeaderboardPositionParams{
		GuildID: db.ID64(t.guild), Xp: xp, UserID: db.ID64(user),
	})
	if err != nil {
		return 0, 0, err //nolint:wrapcheck // wrapped by readBoard
	}
	return r.Above, r.TiedBefore, nil
}

// lbCursor is a page button's position (ADR 0015 §9): Next carries the page's last row, Previous
// its first, each with its rank and ordinal (its place counting ties apart, from 1).
type lbCursor struct {
	next          bool
	invoker       snowflake.ID
	xp            int64
	user          snowflake.ID
	rank, ordinal int64
}

// lbEntry is a row with its place.
type lbEntry struct {
	lbRow
	rank, ordinal int64
}

// lbPage is a page read: its rows and whether rows follow its last.
type lbPage struct {
	rows []lbEntry
	more bool
}

// readPage reads the page c leads to, nil the first (ADR 0015 §9). Next continues after its row,
// placing the rows from its rank and ordinal without counting; Previous reads the ten before its
// row and places the first by two counts. Previous with fewer than ten rows before it shows the
// first page; Next with none after it (rows left or lost XP since) shows the last.
func readPage(ctx context.Context, r lbReader, c *lbCursor) (lbPage, error) {
	switch {
	case c == nil:
		return firstPage(ctx, r)
	case c.next:
		rows, err := r.after(ctx, c.xp, c.user, lbPageSize+1)
		if err != nil {
			return lbPage{}, err
		}
		if len(rows) == 0 {
			return lastPage(ctx, r)
		}
		return lbPage{rows: placeRows(rows[:min(len(rows), lbPageSize)], lbEntry{lbRow: c.lbRow(), rank: c.rank, ordinal: c.ordinal}), more: len(rows) > lbPageSize}, nil
	default:
		rows, err := r.before(ctx, c.xp, c.user, lbPageSize)
		if err != nil {
			return lbPage{}, err
		}
		if len(rows) < lbPageSize {
			return firstPage(ctx, r)
		}
		slices.Reverse(rows)
		return placeFrom(ctx, r, rows, true)
	}
}

func (c *lbCursor) lbRow() lbRow { return lbRow{user: c.user, xp: c.xp} }

// firstPage reads the top page.
func firstPage(ctx context.Context, r lbReader) (lbPage, error) {
	rows, err := r.top(ctx, lbPageSize+1)
	if err != nil {
		return lbPage{}, err
	}
	return lbPage{rows: placeRows(rows[:min(len(rows), lbPageSize)], lbEntry{lbRow: lbRow{xp: -1}}), more: len(rows) > lbPageSize}, nil
}

// lastPage reads the bottom page; empty when no member has XP.
func lastPage(ctx context.Context, r lbReader) (lbPage, error) {
	rows, err := r.bottom(ctx, lbPageSize)
	if err != nil || len(rows) == 0 {
		return lbPage{}, err
	}
	slices.Reverse(rows)
	return placeFrom(ctx, r, rows, false)
}

// placeFrom places rows (in order, at least one) from the first's counted position.
func placeFrom(ctx context.Context, r lbReader, rows []lbRow, more bool) (lbPage, error) {
	above, tied, err := r.position(ctx, rows[0].xp, rows[0].user)
	if err != nil {
		return lbPage{}, err
	}
	first := lbEntry{lbRow: rows[0], rank: above + 1, ordinal: above + tied + 1}
	return lbPage{rows: append([]lbEntry{first}, placeRows(rows[1:], first)...), more: more}, nil
}

// placeRows gives rows (in order) the places after prev: each ordinal one more than the one before,
// each rank the one before's when the XP ties, else its ordinal.
func placeRows(rows []lbRow, prev lbEntry) []lbEntry {
	out := make([]lbEntry, len(rows))
	for i, row := range rows {
		e := lbEntry{lbRow: row, ordinal: prev.ordinal + 1, rank: prev.rank}
		if row.xp != prev.xp {
			e.rank = e.ordinal
		}
		out[i], prev = e, e
	}
	return out
}

// lbID is the custom ID of a page button: dir, the invoker and the position of e, base 36. At the
// largest values (two snowflakes of 2^64 − 1, MaxXP, ranks of 2^63 − 1) it is 75 characters,
// inside Discord's 100.
func lbID(dir string, invoker snowflake.ID, e lbEntry) string {
	b36 := func(v uint64) string { return strconv.FormatUint(v, 36) }
	return "/levels" + lbPath + "/" + dir + "/" + b36(uint64(invoker)) + "/" + b36(uint64(e.xp)) + "/" + //nolint:gosec // xp ≥ 0
		b36(uint64(e.user)) + "/" + b36(uint64(e.rank)) + "/" + b36(uint64(e.ordinal)) //nolint:gosec // ranks ≥ 1
}

// parseCursor reads a page button's custom ID variables: the direction, two non-zero
// snowflakes, XP in 1..MaxXP and a rank and ordinal from 1, rank ≤ ordinal.
func parseCursor(vars map[string]string) (lbCursor, error) {
	var c lbCursor
	switch vars["dir"] {
	case lbNext:
		c.next = true
	case lbPrev:
	default:
		return c, fmt.Errorf("direction %q", vars["dir"])
	}
	num := func(name string, lo, hi uint64) (uint64, error) {
		v, err := strconv.ParseUint(vars[name], 36, 64)
		if err != nil || v < lo || v > hi {
			return 0, fmt.Errorf("%s %q out of range", name, vars[name])
		}
		return v, nil
	}
	var vals [5]uint64
	for i, f := range []struct {
		name   string
		lo, hi uint64
	}{
		{"invoker", 1, 1<<64 - 1}, {"xp", 1, uint64(MaxXP)}, {"user", 1, 1<<64 - 1}, {"rank", 1, 1<<63 - 1}, {"ord", 1, 1<<63 - 1},
	} {
		v, err := num(f.name, f.lo, f.hi)
		if err != nil {
			return c, err
		}
		vals[i] = v
	}
	c.invoker, c.xp, c.user = snowflake.ID(vals[0]), int64(vals[1]), snowflake.ID(vals[2]) //nolint:gosec // xp ≤ MaxXP
	c.rank, c.ordinal = int64(vals[3]), int64(vals[4])                                     //nolint:gosec // < 2^63
	if c.rank > c.ordinal {
		return c, fmt.Errorf("rank %d past ordinal %d", c.rank, c.ordinal)
	}
	return c, nil
}

// errBoardEmpty is a page read with no member on the leaderboard.
var errBoardEmpty = errors.New("leaderboard empty")

// boardView reads the page c leads to (nil: the first) in one read and builds its view, its
// buttons carrying invoker; errBoardEmpty when no member has XP.
func (m *Module) boardView(ctx context.Context, invoker snowflake.ID, c *lbCursor) (LeaderboardView, error) {
	var page lbPage
	err := m.board.readBoard(ctx, func(r lbReader) error {
		var err error
		page, err = readPage(ctx, r, c)
		return err
	})
	if err != nil {
		return LeaderboardView{}, err
	}
	if len(page.rows) == 0 {
		return LeaderboardView{}, errBoardEmpty
	}
	first, last := page.rows[0], page.rows[len(page.rows)-1]
	v := LeaderboardView{
		Rows:   make([]LeaderboardRow, len(page.rows)),
		PrevID: lbID(lbPrev, invoker, first), NextID: lbID(lbNext, invoker, last),
		HasPrev: first.ordinal > 1, HasNext: page.more,
	}
	for i, e := range page.rows {
		v.Rows[i] = LeaderboardRow{Rank: int(e.rank), Member: e.user, Level: Level(e.xp), XP: e.xp}
	}
	return v, nil
}

// leaderboardCommand is /leaderboard [public], for everyone.
func (m *Module) leaderboardCommand() core.Command {
	desc, loc := msgCmdLeaderboard().English(), m.locales.Descriptions(msgCmdLeaderboard())
	publicDesc, publicLoc := msgOptPublic().English(), m.locales.Descriptions(msgOptPublic())
	return core.Command{
		Create: discord.SlashCommandCreate{
			Name: cmdLeaderboard, Description: desc, DescriptionLocalizations: loc,
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
			Options: []discord.ApplicationCommandOption{
				discord.ApplicationCommandOptionBool{Name: optPublic, Description: publicDesc, DescriptionLocalizations: publicLoc},
			},
		},
		Caps:  map[string]core.CapID{"/" + cmdLeaderboard: core.Public},
		Mount: func(r handler.Router) { r.SlashCommand("/"+cmdLeaderboard, m.slashLeaderboard) },
	}
}

// lbPattern is the page buttons' pattern under the module's mount.
const lbPattern = lbPath + "/{dir}/{invoker}/{xp}/{user}/{rank}/{ord}"

// Components implements core.Interactive: the leaderboard's page buttons (lbID).
func (m *Module) Components(r handler.Router) {
	r.ButtonComponent(lbPattern, m.leaderboardPage)
}

// ComponentCaps implements core.Interactive: the page buttons are public at the gate; the
// handler answers only the member who ran the command.
func (*Module) ComponentCaps() map[string]core.CapID {
	return map[string]core.CapID{lbPattern: core.Public}
}

// slashLeaderboard answers /leaderboard [public] (ADR 0015 §9) with the first page: one read, no
// defer. Ephemeral in the member's locale, unless public is set and mayPost allows it (the
// channel limit shared with /rank): then in the channel, in the server's locale.
func (m *Module) slashLeaderboard(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	private := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	if !m.settings.Current().Enabled {
		return answer(e, ephemeralText(private.Text(msgOff())), "refuse /leaderboard")
	}
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	v, err := m.boardView(ctx, e.User().ID, nil)
	if errors.Is(err, errBoardEmpty) {
		return answer(e, ephemeralText(private.Text(msgLbEmpty())), "answer /leaderboard")
	}
	if err != nil {
		return fmt.Errorf("/leaderboard: %w", err)
	}
	public, refusal, at := false, core.Msg{}, time.Time{}
	if data.Bool(optPublic) {
		public, refusal, at = m.mayPost(e)
	}
	p := private
	if public {
		p = m.locales.ForServer()
	}
	mc, err := m.boardRenderer.RenderLeaderboard(ctx, p, v)
	if err != nil {
		if public {
			m.public.release(e.Channel().ID(), at)
		}
		return fmt.Errorf("/leaderboard: render: %w", err)
	}
	mc.AllowedMentions = &discord.AllowedMentions{}
	if !public {
		mc.Flags |= discord.MessageFlagEphemeral
		if refusal.ID != "" {
			mc.Content = p.Text(refusal) + "\n" + mc.Content
		}
	}
	if err := e.CreateMessage(mc); err != nil {
		if public { // nothing was posted: the channel's slot is given back
			m.public.release(e.Channel().ID(), at)
		}
		return fmt.Errorf("answer /leaderboard: %w", err)
	}
	return nil
}

// leaderboardPage turns a leaderboard message to the page its button leads to (ADR 0015 §9). It
// needs nothing kept in memory, so a message's buttons work across restarts. Only the member who
// ran the command may press (anyone else: Not allowed., ephemeral); then one read and
// UpdateMessage, in the server's locale for a public page and the member's for an ephemeral one. A
// cursor gone stale finds the nearest page: past the end the last, above the top the first; with
// no member left on the leaderboard the message says so and loses its buttons.
func (m *Module) leaderboardPage(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	c, err := parseCursor(e.Vars)
	if err != nil {
		return fmt.Errorf("/leaderboard page: %w", err)
	}
	private := m.locales.ForInteraction(e.ComponentInteraction)
	if e.User().ID != c.invoker {
		return answerComponent(e, ephemeralText(private.Text(msgNotAllowed())), "refuse /leaderboard page")
	}
	if !m.settings.Current().Enabled {
		return answerComponent(e, ephemeralText(private.Text(msgOff())), "refuse /leaderboard page")
	}
	p := private
	if !e.Message.Flags.Has(discord.MessageFlagEphemeral) {
		p = m.locales.ForServer()
	}
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	v, err := m.boardView(ctx, c.invoker, &c)
	var mc discord.MessageCreate
	switch {
	case errors.Is(err, errBoardEmpty):
		mc = discord.MessageCreate{Content: p.Text(msgLbEmpty()), Components: []discord.LayoutComponent{}}
	case err != nil:
		return fmt.Errorf("/leaderboard page: %w", err)
	default:
		if mc, err = m.boardRenderer.RenderLeaderboard(ctx, p, v); err != nil {
			return fmt.Errorf("/leaderboard page: render: %w", err)
		}
	}
	if err := e.UpdateMessage(discord.MessageUpdate{
		Content: &mc.Content, Components: &mc.Components, AllowedMentions: &discord.AllowedMentions{},
	}); err != nil {
		return fmt.Errorf("answer /leaderboard page: %w", err)
	}
	return nil
}

// answerComponent answers a component interaction with mc.
func answerComponent(e *handler.ComponentEvent, mc discord.MessageCreate, what string) error {
	if err := e.CreateMessage(mc); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}
