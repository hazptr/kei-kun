package levels

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/card"
	"github.com/hazptr/kei-kun/internal/cardlook"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/people"
)

// The rank and leaderboard cards (ADR 0015 §17): the views of rank.go and
// leaderboard.go in words, drawn by internal/card in the server's look (cardlook), with the
// same facts as the image's alt text.

// maxAlt is Discord's limit on an attachment's description, in characters.
const maxAlt = 1024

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

// avatarSource fetches the members' avatars (avatars.Fetcher).
type avatarSource interface {
	Get(ctx context.Context, paths []string, px int) []*image.RGBA
}

// lookStore keeps the server's look (cardlook.Store).
type lookStore interface {
	Look(ctx context.Context) (cardlook.Look, error)
	Image(ctx context.Context) ([]byte, error)
	Save(ctx context.Context, base int64, accent int, bg card.Background) error
	SaveImage(ctx context.Context, b []byte) error
	RemoveImage(ctx context.Context) (bool, error)
}

// cards turns the views into images.
type cards struct {
	draw    cardDrawer
	look    lookStore
	avatars avatarSource
}

// rank draws v in the look the member picked, over the server's.
func (c *cards) rank(ctx context.Context, p *i18n.Printer, v *RankView) (*discord.File, error) {
	b, err := cardlook.Draw(ctx, c.look.Look, func(l cardlook.Look) ([]byte, error) {
		return c.rankImage(ctx, p, v.Style.over(l, v.Level), v)
	})
	if err != nil {
		return nil, err
	}
	return cardFile("rank.png", rankAlt(p, v), b), nil
}

// board draws v in the server's look.
func (c *cards) board(ctx context.Context, p *i18n.Printer, v *LeaderboardView) (*discord.File, error) {
	b, err := cardlook.Draw(ctx, c.look.Look, func(l cardlook.Look) ([]byte, error) { return c.boardImage(ctx, p, l, v) })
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
	if v.Fixed > 0 {
		out = append(out, badge{icon: card.IconBug, words: msgCardFixed(v.Fixed), number: msgCardNumber(v.Fixed)})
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
func (c *cards) rankImage(ctx context.Context, p *i18n.Printer, look cardlook.Look, v *RankView) ([]byte, error) {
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
	r.Avatar = c.avatars.Get(ctx, []string{v.Avatar}, card.AvatarPx)[0]
	b, err := c.draw.Rank(ctx, look.Theme(c.look.Image), r)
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
func (c *cards) boardImage(ctx context.Context, p *i18n.Printer, look cardlook.Look, v *LeaderboardView) ([]byte, error) {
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
	for i, img := range c.avatars.Get(ctx, paths, card.BoardAvatarPx) {
		b.Rows[i].Avatar = img
	}
	out, err := c.draw.Board(ctx, look.Theme(c.look.Image), b)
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
