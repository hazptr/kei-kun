package levels

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/levels/internal/queries"
)

const (
	// cmdLeaderboard is /leaderboard's name and interaction path.
	cmdLeaderboard = "leaderboard"
	// lbPath is the page buttons' path under the module's "/levels": the custom ID is
	// "/levels/lb/<n|p>/<invoker>/<xp>/<user>/<rank>/<ordinal>", base 36 (lbID); the weekly
	// leaderboard's is "/levels/week/<week>/<n|p>/…".
	lbPath, weekPath = "/lb", "/week"
	// weekOpenPath and lbOpenPath are the paths of the buttons that lead from one leaderboard to the
	// other's first page: "/levels/this-week/<invoker>" (openID).
	weekOpenPath, lbOpenPath = "/this-week", "/all-time"
	// lbPageSize is a page's rows (ADR 0015 §9).
	lbPageSize = 10
	// lbMemberPath is the path of the menu of a page's members.
	lbMemberPath = "/lb-member"
	// maxOption is Discord's limit on a menu entry's label.
	maxOption = 100
	// lbNext and lbPrev are the custom ID's directions.
	lbNext, lbPrev = "n", "p"
)

// LeaderboardView is one page of a leaderboard: its rows in order and the page buttons' custom
// IDs, each with whether there is a page that way.
type LeaderboardView struct {
	// Week: this week's leaderboard, not the one of all time.
	Week bool
	// Invoker ran the command; their row is marked.
	Invoker          snowflake.ID
	Rows             []LeaderboardRow
	PrevID, NextID   string
	HasPrev, HasNext bool
}

// LeaderboardRow is a member's line.
type LeaderboardRow struct {
	Rank   int // equal XP, equal rank (1, 2, 2, 4)
	Member snowflake.ID
	// Name, Username and Avatar are as in RankView.
	Name, Username, Avatar string
	Level                  int
	XP                     int64 // stored; this week's on the weekly leaderboard
	Total                  int64 // all their XP, stored: what Level goes by
}

// boardComponents are the controls under a page: a menu of its members, each entry opening that
// member's rank card for whoever picks it (the image can't be tapped), then the Previous and Next
// buttons and the one to the other leaderboard.
func boardComponents(p *i18n.Printer, v *LeaderboardView) []discord.LayoutComponent {
	options := make([]discord.StringSelectMenuOption, len(v.Rows))
	for i := range v.Rows {
		r := &v.Rows[i]
		label := discordfmt.Truncate(p.Text(msgLbOption(msgRankPlace(r.Rank), oneLine(r.Name))), maxOption)
		options[i] = discord.NewStringSelectMenuOption(label, r.Member.String())
	}
	return []discord.LayoutComponent{
		discord.NewActionRow(discord.NewStringSelectMenu("/levels"+lbMemberPath, p.Text(msgLbMember()), options...)),
		discord.NewActionRow(
			discord.NewSecondaryButton(p.Text(msgLbPrevious()), v.PrevID).WithDisabled(!v.HasPrev),
			discord.NewSecondaryButton(p.Text(msgLbNext()), v.NextID).WithDisabled(!v.HasNext),
			openButton(p, !v.Week, v.Invoker),
		),
	}
}

// openButton opens this week's leaderboard, or the one of all time, for invoker.
func openButton(p *i18n.Printer, week bool, invoker snowflake.ID) discord.ButtonComponent {
	path, label := lbOpenPath, msgLbAllTime()
	if week {
		path, label = weekOpenPath, msgLbThisWeek()
	}
	return discord.NewSecondaryButton(p.Text(label), "/levels"+path+"/"+strconv.FormatUint(uint64(invoker), 36))
}

// lbRow is a leaderboard row as stored: xp is what it is ranked by, total all the member's XP.
type lbRow struct {
	user      snowflake.ID
	xp, total int64
}

// pageReader reads a leaderboard's pages: the members in the server with XP, in the order (xp DESC,
// user), inside one read.
type pageReader interface {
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

// lbReader reads the leaderboard of all time, for the dashboard's too.
type lbReader interface {
	pageReader
	// of is the first n rows after (xp, user) of the members ids, in order, each at its place among
	// all.
	of(ctx context.Context, ids []snowflake.ID, xp int64, user snowflake.ID, n int) ([]lbEntry, error)
	// messages are the messages counted of the members ids; absent for one whose XP an import set.
	messages(ctx context.Context, ids []snowflake.ID) (map[snowflake.ID]int64, error)
}

// leaderboardDB runs fn in one read of a leaderboard: of all time, or of week w.
type leaderboardDB interface {
	readBoard(ctx context.Context, fn func(r lbReader) error) error
	readWeek(ctx context.Context, w week, fn func(r pageReader) error) error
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
		out[i] = lbRow{user: snowflake.ID(s.UserID), xp: s.Xp, total: s.Xp} //nolint:gosec // a snowflake stored as bigint
	}
	return out, nil
}

func (t pgBoardTx) top(ctx context.Context, n int) ([]lbRow, error) {
	return boardRows(queries.New().LeaderboardTop(ctx, t.q, queries.LeaderboardTopParams{
		GuildID: db.ID64(t.guild), N: int32(n), //nolint:gosec // a page, ≤ 101
	}))
}

func (t pgBoardTx) after(ctx context.Context, xp int64, user snowflake.ID, n int) ([]lbRow, error) {
	return boardRows(queries.New().LeaderboardAfter(ctx, t.q, queries.LeaderboardAfterParams{
		GuildID: db.ID64(t.guild), Xp: xp, UserID: db.ID64(user), N: int32(n), //nolint:gosec // a page, ≤ 101
	}))
}

func (t pgBoardTx) before(ctx context.Context, xp int64, user snowflake.ID, n int) ([]lbRow, error) {
	return boardRows(queries.New().LeaderboardBefore(ctx, t.q, queries.LeaderboardBeforeParams{
		GuildID: db.ID64(t.guild), Xp: xp, UserID: db.ID64(user), N: int32(n), //nolint:gosec // a page, ≤ 101
	}))
}

func (t pgBoardTx) bottom(ctx context.Context, n int) ([]lbRow, error) {
	return boardRows(queries.New().LeaderboardBottom(ctx, t.q, queries.LeaderboardBottomParams{
		GuildID: db.ID64(t.guild), N: int32(n), //nolint:gosec // a page, ≤ 101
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

func (t pgBoardTx) of(ctx context.Context, ids []snowflake.ID, xp int64, user snowflake.ID, n int) ([]lbEntry, error) {
	rows, err := queries.New().LeaderboardOf(ctx, t.q, queries.LeaderboardOfParams{
		GuildID: db.ID64(t.guild), UserIds: ids64(ids), Xp: xp, After: db.ID64(user), N: int32(n), //nolint:gosec // a page, ≤ 101
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // wrapped by readBoard
	}
	out := make([]lbEntry, len(rows))
	for i, r := range rows {
		out[i] = lbEntry{lbRow: lbRow{user: db.FromDB(r.UserID), xp: r.Xp, total: r.Xp}, rank: r.Rank, ordinal: r.Ordinal}
	}
	return out, nil
}

func (t pgBoardTx) messages(ctx context.Context, ids []snowflake.ID) (map[snowflake.ID]int64, error) {
	rows, err := queries.New().BoardExtras(ctx, t.q, queries.BoardExtrasParams{GuildID: db.ID64(t.guild), UserIds: ids64(ids)})
	if err != nil {
		return nil, err //nolint:wrapcheck // wrapped by readBoard
	}
	out := make(map[snowflake.ID]int64, len(rows))
	for _, r := range rows {
		if !r.Imported {
			out[db.FromDB(r.UserID)] = r.Messages
		}
	}
	return out, nil
}

// lbCursor is a page button's position (ADR 0015 §9): Next carries the page's last row, Previous
// its first, each with its rank and ordinal (its place counting ties apart, from 1).
type lbCursor struct {
	week          week // the weekly leaderboard's week, 0 on the one of all time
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
func readPage(ctx context.Context, r pageReader, c *lbCursor) (lbPage, error) {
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
func firstPage(ctx context.Context, r pageReader) (lbPage, error) {
	rows, err := r.top(ctx, lbPageSize+1)
	if err != nil {
		return lbPage{}, err
	}
	return lbPage{rows: placeRows(rows[:min(len(rows), lbPageSize)], lbEntry{lbRow: lbRow{xp: -1}}), more: len(rows) > lbPageSize}, nil
}

// lastPage reads the bottom page; empty when no member has XP.
func lastPage(ctx context.Context, r pageReader) (lbPage, error) {
	rows, err := r.bottom(ctx, lbPageSize)
	if err != nil || len(rows) == 0 {
		return lbPage{}, err
	}
	slices.Reverse(rows)
	return placeFrom(ctx, r, rows, false)
}

// placeFrom places rows (in order, at least one) from the first's counted position.
func placeFrom(ctx context.Context, r pageReader, rows []lbRow, more bool) (lbPage, error) {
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

// lbID is the custom ID of a page button: the week w (none when 0), dir, the invoker and the position
// of e, base 36. At the largest values (a week of 2^31 − 1, two snowflakes of 2^64 − 1, MaxXP, ranks of
// 2^63 − 1) it is 84 characters, inside Discord's 100.
func lbID(w week, dir string, invoker snowflake.ID, e lbEntry) string {
	b36 := func(v uint64) string { return strconv.FormatUint(v, 36) }
	path := lbPath
	if w != 0 {
		path = weekPath + "/" + b36(uint64(w)) //nolint:gosec // days since 1970
	}
	return "/levels" + path + "/" + dir + "/" + b36(uint64(invoker)) + "/" + b36(uint64(e.xp)) + "/" + //nolint:gosec // xp ≥ 0
		b36(uint64(e.user)) + "/" + b36(uint64(e.rank)) + "/" + b36(uint64(e.ordinal)) //nolint:gosec // ranks ≥ 1
}

// parseCursor reads a page button's custom ID variables: the direction, two non-zero
// snowflakes, XP in 1..MaxXP and a rank and ordinal from 1, rank ≤ ordinal; and the week, if any.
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
	if _, weekly := vars["week"]; weekly {
		v, err := num("week", 1, math.MaxInt32)
		if err != nil {
			return c, err
		}
		c.week = week(v) //nolint:gosec // ≤ MaxInt32
	}
	if c.rank > c.ordinal {
		return c, fmt.Errorf("rank %d past ordinal %d", c.rank, c.ordinal)
	}
	return c, nil
}

// errBoardEmpty is a page read with no member on the leaderboard.
var errBoardEmpty = errors.New("leaderboard empty")

// boardView reads the page c leads to (nil: the first) of the leaderboard, this week's if weekly, in
// one read and builds its view, its buttons carrying invoker; errBoardEmpty when no member has XP.
// A page of a week that is over leads to the first of this one.
func (m *Module) boardView(ctx context.Context, invoker snowflake.ID, weekly bool, c *lbCursor) (LeaderboardView, error) {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	var page lbPage
	read := func(r pageReader) error {
		var err error
		page, err = readPage(ctx, r, c)
		return err
	}
	var w week
	var err error
	if weekly {
		w = m.thisWeek()
		if c != nil && c.week != w {
			c = nil
		}
		err = m.board.readWeek(ctx, w, read)
	} else {
		err = m.board.readBoard(ctx, func(r lbReader) error { return read(r) })
	}
	if err != nil {
		return LeaderboardView{}, err
	}
	if len(page.rows) == 0 {
		return LeaderboardView{}, errBoardEmpty
	}
	first, last := page.rows[0], page.rows[len(page.rows)-1]
	v := LeaderboardView{
		Week: weekly, Invoker: invoker,
		Rows:   make([]LeaderboardRow, len(page.rows)),
		PrevID: lbID(w, lbPrev, invoker, first), NextID: lbID(w, lbNext, invoker, last),
		HasPrev: first.ordinal > 1, HasNext: page.more,
	}
	for i, e := range page.rows {
		v.Rows[i] = LeaderboardRow{Rank: int(e.rank), Member: e.user, Level: Level(e.total), XP: e.xp, Total: e.total}
	}
	return v, nil
}

// leaderboardCommand is /leaderboard, for everyone.
func (m *Module) leaderboardCommand() core.Command {
	desc, loc := msgCmdLeaderboard().English(), m.locales.Descriptions(msgCmdLeaderboard())
	return core.Command{
		Create: discord.SlashCommandCreate{
			Name: cmdLeaderboard, Description: desc, DescriptionLocalizations: loc,
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
		},
		Caps:  map[string]core.CapID{"/" + cmdLeaderboard: core.Public},
		Mount: func(r handler.Router) { r.SlashCommand("/"+cmdLeaderboard, m.slashLeaderboard) },
	}
}

// The buttons' patterns under the module's mount.
const (
	lbPattern       = lbPath + "/{dir}/{invoker}/{xp}/{user}/{rank}/{ord}"
	weekPattern     = weekPath + "/{week}/{dir}/{invoker}/{xp}/{user}/{rank}/{ord}"
	lbOpenPattern   = lbOpenPath + "/{invoker}"
	weekOpenPattern = weekOpenPath + "/{invoker}"
)

// Components implements core.Interactive: the leaderboards' page buttons (lbID), those from one to the
// other, the menu of members, the rank cards' Style with its menus, and the cards' Post here.
func (m *Module) Components(r handler.Router) {
	r.ButtonComponent(lbPattern, m.leaderboardPage)
	r.ButtonComponent(weekPattern, m.leaderboardPage)
	r.ButtonComponent(lbOpenPattern, m.leaderboardOpen(false))
	r.ButtonComponent(weekOpenPattern, m.leaderboardOpen(true))
	r.SelectMenuComponent(lbMemberPath, m.leaderboardMember)
	r.ButtonComponent(stylePath, m.styleOpen)
	r.SelectMenuComponent(backgroundPath, m.stylePick(styleBackgrounds, m.styles.pickBackground))
	r.SelectMenuComponent(colorPath, m.stylePick(styleColors, m.styles.pickColor))
	m.postHere.Mount(r)
}

// ComponentCaps implements core.Interactive: the leaderboards' buttons are public at the gate, their handler
// answering only the member who ran the command, as Post here does; the menu of members answers anyone,
// ephemerally, as Style does with the presser's own card.
func (m *Module) ComponentCaps() map[string]core.CapID {
	caps := map[string]core.CapID{
		lbPattern: core.Public, weekPattern: core.Public, lbOpenPattern: core.Public, weekOpenPattern: core.Public, lbMemberPath: core.Public,
		stylePath: core.Public, backgroundPath: core.Public, colorPath: core.Public,
	}
	m.postHere.Caps(caps)
	return caps
}

// slashLeaderboard answers /leaderboard (ADR 0015 §9) with the first page: one read, then the
// image, deferred. Private or public as leaderboard_answers says (answerCard).
func (m *Module) slashLeaderboard(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	v, err := m.boardView(e.Ctx, e.User().ID, false, nil)
	if errors.Is(err, errBoardEmpty) {
		p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
		return answer(e, ephemeralText(p.Text(msgLbEmpty())), "answer /leaderboard")
	}
	if err != nil {
		return fmt.Errorf("/leaderboard: %w", err)
	}
	return m.answerCard(e, m.settings.Current().LeaderboardAnswers, "/leaderboard", func(ctx context.Context, p *i18n.Printer) (discord.MessageUpdate, error) {
		return m.boardCard(ctx, p, &v)
	})
}

// boardCard is the message of v: its image, and the controls under it.
func (m *Module) boardCard(ctx context.Context, p *i18n.Printer, v *LeaderboardView) (discord.MessageUpdate, error) {
	m.nameRows(ctx, v.Rows)
	f, err := m.cards.board(ctx, p, v)
	if err != nil {
		return discord.MessageUpdate{}, err
	}
	comps := boardComponents(p, v)
	return discord.MessageUpdate{Files: []*discord.File{f}, Components: &comps}, nil
}

// nameRows fills in the rows' names and avatars: from the member cache, else as people.Resolver
// finds them; a member with no name found is their ID.
func (m *Module) nameRows(ctx context.Context, rows []LeaderboardRow) {
	ids := make([]snowflake.ID, len(rows))
	for i := range rows {
		ids[i] = rows[i].Member
	}
	found := m.people.Resolve(ctx, ids, nil)
	for i := range rows {
		r := &rows[i]
		who := found[r.Member]
		r.Name, r.Username, r.Avatar = cmp.Or(who.Name, r.Member.String()), r.Member.String(), who.Avatar
		if mem, ok := m.memberCache.Member(m.guild, r.Member); ok {
			r.Username = mem.User.Username
		}
	}
}

// leaderboardPage turns a leaderboard message to the page its button leads to (ADR 0015 §9). A cursor
// gone stale finds the nearest page: past the end the last, above the top the first.
func (m *Module) leaderboardPage(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	c, err := parseCursor(e.Vars)
	if err != nil {
		return fmt.Errorf("/leaderboard page: %w", err)
	}
	return m.turnBoard(e, c.invoker, c.week != 0, &c)
}

// leaderboardOpen turns a leaderboard message to the first page of this week's leaderboard, or of the
// one of all time.
func (m *Module) leaderboardOpen(weekly bool) handler.ButtonComponentHandler {
	return func(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
		id, err := strconv.ParseUint(e.Vars["invoker"], 36, 64)
		if err != nil || id == 0 {
			return fmt.Errorf("/leaderboard: invoker %q", e.Vars["invoker"])
		}
		return m.turnBoard(e, snowflake.ID(id), weekly, nil)
	}
}

// turnBoard turns e's message to the page c leads to (nil: the first) of the leaderboard, this week's if
// weekly. It needs nothing kept in memory, so a message's buttons work across restarts. Only the member
// who ran the command may press (anyone else: Not allowed., ephemeral); then one read, and the page's
// image in place of the last, in the server's locale for a public page and the member's for an
// ephemeral one, which keeps its Post here. A posted page keeps the line naming who asked. With no
// member on the leaderboard the message says so and loses its image and controls; in a week without XP
// the way to the leaderboard of all time stays.
func (m *Module) turnBoard(e *handler.ComponentEvent, invoker snowflake.ID, weekly bool, c *lbCursor) error {
	p := m.locales.ForInteraction(e.ComponentInteraction)
	if e.User().ID != invoker {
		return answerComponent(e, ephemeralText(p.Text(msgNotAllowed())), "refuse /leaderboard page")
	}
	private := e.Message.Flags.Has(discord.MessageFlagEphemeral)
	if !private {
		p = m.locales.ForServer()
	}
	if err := e.DeferUpdateMessage(); err != nil {
		return fmt.Errorf("defer /leaderboard page: %w", err)
	}
	line := askedLine(&e.Message)
	if err := m.editCard(e.Ctx, e.UpdateInteractionResponse, line, func(ctx context.Context) (discord.MessageUpdate, error) {
		v, err := m.boardView(ctx, invoker, weekly, c)
		if errors.Is(err, errBoardEmpty) {
			return emptyBoard(p, invoker, weekly, line), nil
		}
		if err != nil {
			return discord.MessageUpdate{}, err
		}
		mu, err := m.boardCard(ctx, p, &v)
		if err == nil && private {
			m.addPostHere(&mu, e.ComponentInteraction)
		}
		return mu, err
	}); err != nil {
		return fmt.Errorf("answer /leaderboard page: %w", err)
	}
	return nil
}

// emptyBoard is the message of a leaderboard without members, line naming who asked for it.
func emptyBoard(p *i18n.Printer, invoker snowflake.ID, weekly bool, line string) discord.MessageUpdate {
	text, comps := p.Text(msgLbEmpty()), []discord.LayoutComponent{}
	if weekly {
		text = p.Text(msgLbWeekEmpty())
		if line != "" {
			text = line + "\n" + text
		}
		comps = append(comps, discord.NewActionRow(openButton(p, false, invoker)))
	}
	return discord.MessageUpdate{Content: &text, Components: &comps}
}

// askedLine is the text above a leaderboard's image: who asked, on a posted one. A message without an
// image is an empty week's (emptyBoard), whose last line says so.
func askedLine(msg *discord.Message) string {
	if len(msg.Attachments) > 0 {
		return msg.Content
	}
	return msg.Content[:max(strings.LastIndexByte(msg.Content, '\n'), 0)]
}

// leaderboardMember answers a pick in a page's menu, by anyone, with that member's rank card under
// their mention, ephemeral: the way from a row to the member, their profile one tap away.
func (m *Module) leaderboardMember(data discord.SelectMenuInteractionData, e *handler.ComponentEvent) error {
	id, err := pickedMember(data)
	if err != nil {
		return fmt.Errorf("/leaderboard member: %w", err)
	}
	p := m.locales.ForInteraction(e.ComponentInteraction)
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /leaderboard member: %w", err)
	}
	if err := m.editCard(e.Ctx, e.UpdateInteractionResponse, discord.UserMention(id), func(ctx context.Context) (discord.MessageUpdate, error) {
		who := m.findMember(ctx, id)
		v, err := m.readRank(ctx, &who)
		if err != nil {
			return discord.MessageUpdate{}, err
		}
		if v.XP == 0 { // their XP was taken since
			text := p.Text(msgNoXp())
			return discord.MessageUpdate{Content: &text}, nil
		}
		mu, err := m.rankCard(ctx, p, v, &who)
		if err != nil {
			return mu, err
		}
		m.addPostHere(&mu, e.ComponentInteraction)
		// Discord sends the mentioned user along only when the mention is allowed, and an app that
		// hasn't loaded them can't name them without. An ephemeral edit pings nobody.
		mu.AllowedMentions = &discord.AllowedMentions{Users: []snowflake.ID{id}}
		return mu, nil
	}); err != nil {
		return fmt.Errorf("answer /leaderboard member: %w", err)
	}
	return nil
}

// pickedMember is the one member a menu's data names.
func pickedMember(data discord.SelectMenuInteractionData) (snowflake.ID, error) {
	d, ok := data.(discord.StringSelectMenuInteractionData)
	if !ok || len(d.Values) != 1 {
		return 0, errors.New("not one member picked")
	}
	id, err := snowflake.Parse(d.Values[0])
	if err != nil || id == 0 {
		return 0, fmt.Errorf("picked %q", d.Values[0])
	}
	return id, nil
}

// findMember is id as a card shows them: from the member cache, else as people.Resolver finds
// them.
func (m *Module) findMember(ctx context.Context, id snowflake.ID) rankMember {
	if mem, ok := m.memberCache.Member(m.guild, id); ok {
		return m.memberOf(mem.User, &mem)
	}
	return rankMember{person: m.people.Resolve(ctx, []snowflake.ID{id}, nil)[id]}
}

// answerComponent answers a component interaction with mc.
func answerComponent(e *handler.ComponentEvent, mc discord.MessageCreate, what string) error {
	if err := e.CreateMessage(mc); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}
