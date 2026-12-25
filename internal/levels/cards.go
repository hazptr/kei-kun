package levels

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/levels/internal/card"
	"github.com/hazptr/kei-kun/internal/levels/internal/queries"
	"github.com/hazptr/kei-kun/internal/people"
)

// The rank and leaderboard cards (ADR 0015 §17): the views of rank.go and
// leaderboard.go in words, drawn by internal/card in the server's look (level_cards), with the
// same facts as the image's alt text.

const (
	// defaultAccent and defaultBackground are the look of a server that hasn't chosen one.
	defaultAccent     = 0x6d7cff
	defaultBackground = card.BackgroundGlow
	// maxAlt is Discord's limit on an attachment's description, in characters.
	maxAlt = 1024
)

// cardDrawer draws the cards (card.Renderer).
type cardDrawer interface {
	Rank(ctx context.Context, t card.Theme, v *card.Rank) ([]byte, error)
	Board(ctx context.Context, t card.Theme, v *card.Board) ([]byte, error)
}

// namer names members and people who left (people.Resolver).
type namer interface {
	Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person
	// MatchIDs are the members in the server whose names contain q.
	MatchIDs(q string) []snowflake.ID
}

// cardLook is how the server's cards look, as stored.
type cardLook struct {
	accent     int // 0xRRGGBB
	background card.Background
	// hasImage: an image was uploaded; imageRev counts its changes.
	hasImage bool
	imageRev int64
	// version counts the saves of accent and background, 0 before the first.
	version int64
}

func defaultLook() cardLook { return cardLook{accent: defaultAccent, background: defaultBackground} }

// errNoCardImage is the uploaded background asked for when there is none.
var errNoCardImage = errors.New("no card image")

// errStaleLook is a save on a look that isn't the stored one any more.
var errStaleLook = errors.New("card look saved since")

// cardsDB is where the cards' look is kept.
type cardsDB interface {
	// look is the server's look, defaultLook when it never chose.
	look(ctx context.Context) (cardLook, error)
	// image is the uploaded background's JPEG; errNoCardImage without one.
	image(ctx context.Context) ([]byte, error)
	// saveLook sets the accent and the background, base being the look's version they were chosen
	// on: errStaleLook when it was saved since, errNoCardImage for custom without an image.
	saveLook(ctx context.Context, base int64, accent int, bg card.Background) error
	// saveImage keeps b as the uploaded background.
	saveImage(ctx context.Context, b []byte) error
	// removeImage drops it, cards using it going to the default background; false without one.
	removeImage(ctx context.Context) (bool, error)
}

// pgCards is cardsDB over the pool, for guild.
type pgCards struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

func (p pgCards) look(ctx context.Context) (cardLook, error) {
	var r queries.CardLookRow
	err := db.Read(ctx, p.pool, func(q db.DBTX) error {
		var err error
		r, err = queries.New().CardLook(ctx, q, db.ID64(p.guild))
		return err //nolint:wrapcheck // wrapped below
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultLook(), nil
	}
	if err != nil {
		return cardLook{}, fmt.Errorf("read card look: %w", err)
	}
	return cardLook{
		accent: int(r.Accent), background: card.Background(r.Background), hasImage: r.HasImage, imageRev: r.ImageRev, version: r.Version,
	}, nil
}

func (p pgCards) image(ctx context.Context) ([]byte, error) {
	var b []byte
	err := db.Read(ctx, p.pool, func(q db.DBTX) error {
		var err error
		b, err = queries.New().CardImage(ctx, q, db.ID64(p.guild))
		return err //nolint:wrapcheck // wrapped below
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoCardImage
	}
	if err != nil {
		return nil, fmt.Errorf("read card image: %w", err)
	}
	return b, nil
}

func (p pgCards) saveLook(ctx context.Context, base int64, accent int, bg card.Background) error {
	var n int64
	var err error
	if bg == card.BackgroundCustom {
		n, err = queries.New().SaveCustomCardLook(ctx, p.pool, queries.SaveCustomCardLookParams{
			GuildID: db.ID64(p.guild), Accent: int32(accent), Base: base, //nolint:gosec // 0 to 0xffffff
		})
	} else {
		n, err = queries.New().SaveCardLook(ctx, p.pool, queries.SaveCardLookParams{
			GuildID: db.ID64(p.guild), Accent: int32(accent), Background: string(bg), Base: base, //nolint:gosec // 0 to 0xffffff
		})
	}
	if err != nil {
		return fmt.Errorf("save card look: %w", err)
	}
	if n > 0 {
		return nil
	}
	now, err := p.look(ctx)
	if err != nil {
		return err
	}
	if now.version == base { // so it was the image that was missing
		return errNoCardImage
	}
	return errStaleLook
}

func (p pgCards) saveImage(ctx context.Context, b []byte) error {
	if err := queries.New().SaveCardImage(ctx, p.pool, queries.SaveCardImageParams{
		GuildID: db.ID64(p.guild), Accent: defaultAccent, Background: string(defaultBackground), Image: b,
	}); err != nil {
		return fmt.Errorf("save card image: %w", err)
	}
	return nil
}

func (p pgCards) removeImage(ctx context.Context) (bool, error) {
	n, err := queries.New().RemoveCardImage(ctx, p.pool, queries.RemoveCardImageParams{
		GuildID: db.ID64(p.guild), Builtin: string(defaultBackground),
	})
	if err != nil {
		return false, fmt.Errorf("remove card image: %w", err)
	}
	return n > 0, nil
}

// cards turns the views into images.
type cards struct {
	draw    cardDrawer
	db      cardsDB
	avatars *avatars
}

// theme is look as the drawer takes it.
func (c *cards) theme(look *cardLook) card.Theme {
	return card.Theme{
		Accent: rgbOf(look.accent), Background: look.background, CustomID: look.imageRev,
		Custom: func(ctx context.Context) (image.Image, error) {
			b, err := c.db.image(ctx)
			if err != nil {
				return nil, err
			}
			return card.DecodeBackground(ctx, b)
		},
	}
}

func rgbOf(v int) color.RGBA {
	return color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff} //nolint:gosec // the colour's bytes
}

// inLook draws in the server's look: once more in the one stored then when the background was
// removed between reading the look and drawing.
func (c *cards) inLook(ctx context.Context, draw func(look *cardLook) ([]byte, error)) ([]byte, error) {
	look, err := c.db.look(ctx)
	if err != nil {
		return nil, err
	}
	b, err := draw(&look)
	if !errors.Is(err, errNoCardImage) {
		return b, err
	}
	if look, err = c.db.look(ctx); err != nil {
		return nil, err
	}
	return draw(&look)
}

// rank draws v in the look the member picked, over the server's.
func (c *cards) rank(ctx context.Context, p *i18n.Printer, v *RankView) (*discord.File, error) {
	b, err := c.inLook(ctx, func(look *cardLook) ([]byte, error) {
		own := v.Style.over(*look, v.Level)
		return c.rankImage(ctx, p, &own, v)
	})
	if err != nil {
		return nil, err
	}
	return cardFile("rank.png", rankAlt(p, v), b), nil
}

// board draws v in the server's look.
func (c *cards) board(ctx context.Context, p *i18n.Printer, v *LeaderboardView) (*discord.File, error) {
	b, err := c.inLook(ctx, func(look *cardLook) ([]byte, error) { return c.boardImage(ctx, p, look, v) })
	if err != nil {
		return nil, err
	}
	return cardFile("leaderboard.png", boardAlt(p, v), b), nil
}

// cardFile is a card as an attachment described by alt.
func cardFile(name, alt string, b []byte) *discord.File {
	return discord.NewFile(name, discordfmt.Truncate(alt, maxAlt), bytes.NewReader(b))
}

// rankTexts are a rank card's numbers in words, for the image and its alt text.
type rankTexts struct{ level, place, into, total, week core.Msg }

func textsOf(v *RankView) rankTexts {
	t := rankTexts{
		level: msgCardLevel(v.Level), place: msgRankUnranked(), into: msgCardInto(int(v.Into), int(v.Need)),
		total: msgCardTotal(int(v.XP)), week: msgCardWeek(int(v.Week)),
	}
	if v.Rank > 0 {
		t.place = msgRankPlace(v.Rank)
	}
	if v.Level >= MaxLevel { // the cap lies inside the top level: no next level to show
		t.into = msgCardMaxLevel()
	}
	return t
}

// badge is one of a rank card's badges: in words, and the number alone.
type badge struct {
	icon          card.Icon
	words, number core.Msg
}

// badgesOf are v's badges. They are worked out for each card and never awarded or stored.
func badgesOf(v *RankView) []badge {
	var out []badge
	if v.Years > 0 {
		out = append(out, badge{icon: card.IconClock, words: msgCardYears(v.Years), number: msgCardNumber(v.Years)})
	}
	return out
}

// progress is how far into is through a level of need XP, 0 to 1; 1 at the last level.
func progress(level int, into, need int64) float64 {
	if level >= MaxLevel || need <= 0 {
		return 1
	}
	return min(max(float64(into)/float64(need), 0), 1)
}

// medal is the place on the podium, 0 below it.
func medal(rank int) int {
	if rank >= 1 && rank <= 3 {
		return rank
	}
	return 0
}

// rankImage draws v in look.
func (c *cards) rankImage(ctx context.Context, p *i18n.Printer, look *cardLook, v *RankView) ([]byte, error) {
	t := textsOf(v)
	r := &card.Rank{
		Person: person(v.Name, v.Username, v.Member), Medal: medal(v.Rank), Level: p.Text(t.level),
		Progress: progress(v.Level, v.Into, v.Need), Into: p.Text(t.into), Total: p.Text(t.total),
		Role: v.Role, RoleColor: v.RoleColor,
	}
	if v.Rank > 0 {
		r.Place = p.Text(t.place)
	}
	if v.Week > 0 {
		r.Week = p.Text(t.week)
	}
	for _, bd := range badgesOf(v) {
		r.Badges = append(r.Badges, card.Badge{Icon: bd.icon, Words: p.Text(bd.words), Number: p.Text(bd.number)})
	}
	r.Avatar = c.avatars.get(ctx, []string{v.Avatar}, card.AvatarPx)[0]
	b, err := c.draw.Rank(ctx, c.theme(look), r)
	if err != nil {
		return nil, fmt.Errorf("rank card: %w", err)
	}
	return b, nil
}

// person is a member as the drawer takes them, their ID the colour of their initial.
func person(name, username string, id snowflake.ID) card.Person {
	return card.Person{Name: name, Username: username, Seed: uint64(id)}
}

// rankAlt describes v's card: every fact on it.
func rankAlt(p *i18n.Printer, v *RankView) string {
	t := textsOf(v)
	alt := msgCardAlt(oneLine(v.Name), t.level, t.place, t.into, t.total)
	if v.Week > 0 {
		alt = msgCardAltWeek(alt, t.week)
	}
	for _, bd := range badgesOf(v) {
		alt = msgCardAltBadge(alt, bd.words)
	}
	if v.Role != "" {
		alt = msgCardAltRole(alt, oneLine(v.Role))
	}
	return p.Text(alt)
}

// oneLine is s with its line breaks as spaces.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// boardTitle is v's heading.
func boardTitle(v *LeaderboardView) core.Msg {
	if v.Week {
		return msgLbWeekTitle()
	}
	return msgLbTitle()
}

// boardImage draws v in look.
func (c *cards) boardImage(ctx context.Context, p *i18n.Printer, look *cardLook, v *LeaderboardView) ([]byte, error) {
	b := &card.Board{
		Title: p.Text(boardTitle(v)), LevelHead: p.Text(msgLbLevel()), XPHead: p.Text(msgLbXp()),
		Rows: make([]card.Row, len(v.Rows)),
	}
	paths := make([]string, len(v.Rows))
	for i := range v.Rows {
		r := &v.Rows[i]
		paths[i] = r.Avatar
		b.Rows[i] = card.Row{
			Person: person(r.Name, r.Username, r.Member), Place: p.Text(msgCardNumber(r.Rank)), Medal: medal(r.Rank),
			Level: p.Text(msgCardNumber(r.Level)), XP: p.Text(msgCardNumber(int(r.XP))),
			Progress: progress(r.Level, r.Total-Cum(r.Level), Need(r.Level)), Self: r.Member == v.Invoker,
		}
	}
	for i, img := range c.avatars.get(ctx, paths, card.BoardAvatarPx) {
		b.Rows[i].Avatar = img
	}
	out, err := c.draw.Board(ctx, c.theme(look), b)
	if err != nil {
		return nil, fmt.Errorf("leaderboard card: %w", err)
	}
	return out, nil
}

// boardAlt describes v's card: the heading and a line per member.
func boardAlt(p *i18n.Printer, v *LeaderboardView) string {
	lines := make([]string, 0, 1+len(v.Rows))
	lines = append(lines, p.Text(boardTitle(v)))
	for i := range v.Rows {
		r := &v.Rows[i]
		lines = append(lines, p.Text(msgLbAltLine(msgRankPlace(r.Rank), oneLine(r.Name), msgCardLevel(r.Level), msgCardTotal(int(r.XP)))))
	}
	return strings.Join(lines, "\n")
}
