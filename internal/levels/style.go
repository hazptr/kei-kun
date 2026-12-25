package levels

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/semaphore"

	"github.com/hazptr/kei-kun/internal/card"
	"github.com/hazptr/kei-kun/internal/cardlook"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/levels/internal/queries"
)

// The look members pick for their own rank card (ADR 0015 §19): a background and a color, each the
// server's until they pick another, more of them with their level. Checked when picked and again when
// drawn, so one above the member's level is kept and comes back with it.

const (
	// stylePath is the button's path under every rank card, backgroundPath and colorPath the menus'
	// under the card it opens.
	stylePath      = "/style"
	backgroundPath = stylePath + "/background"
	colorPath      = stylePath + "/color"
	// optServer is a menu's entry for the server's look, stored as none.
	optServer = "server"
)

// style is the look a member picked, by name: "" is the server's.
type style struct{ background, color string }

// styleOption is a background or a color on offer from level on.
type styleOption struct {
	name  string // as stored and drawn, "" the server's
	level int
	label core.Msg
	color int // a color's, 0xRRGGBB
}

// styleBackgrounds and styleColors are what there is to pick, in the menus' order: by level. No color
// is near gold, silver or bronze, so nobody looks like the first three.
func styleBackgrounds() []styleOption {
	return []styleOption{
		{label: msgStyleBackgroundServer()},
		{name: string(card.BackgroundPlain), label: msgStyleBackgroundPlain()},
		{name: string(card.BackgroundGlow), label: msgStyleBackgroundGlow()},
		{name: string(card.BackgroundWaves), level: 1, label: msgStyleBackgroundWaves()},
		{name: string(card.BackgroundRings), level: 3, label: msgStyleBackgroundRings()},
		{name: string(card.BackgroundAurora), level: 5, label: msgStyleBackgroundAurora()},
		{name: string(card.BackgroundDots), level: 10, label: msgStyleBackgroundDots()},
		{name: string(card.BackgroundLines), level: 20, label: msgStyleBackgroundLines()},
	}
}

func styleColors() []styleOption {
	return []styleOption{
		{label: msgStyleColorServer()},
		{name: "blue", label: msgStyleColorBlue(), color: 0x3fa2ff},
		{name: "green", label: msgStyleColorGreen(), color: 0x35c46a},
		{name: "red", label: msgStyleColorRed(), color: 0xff5a67},
		{name: "teal", level: 1, label: msgStyleColorTeal(), color: 0x14b8a6},
		{name: "pink", level: 2, label: msgStyleColorPink(), color: 0xff6fb5},
		{name: "violet", level: 3, label: msgStyleColorViolet(), color: 0xa66bff},
		{name: "lime", level: 5, label: msgStyleColorLime(), color: 0xb5e33b},
		{name: "blossom", level: 15, label: msgStyleColorBlossom(), color: 0xffc2dc},
	}
}

// unlocked are the options a member at level has.
func unlocked(options []styleOption, level int) []styleOption {
	return slices.DeleteFunc(options, func(o styleOption) bool { return o.level > level })
}

// optionAt is the option called name if a member at level has it, else false: the name may be of a
// higher level, or of another version of the bot.
func optionAt(options []styleOption, name string, level int) (styleOption, bool) {
	options = unlocked(options, level)
	i := slices.IndexFunc(options, func(o styleOption) bool { return o.name == name })
	if i < 0 {
		return styleOption{}, false
	}
	return options[i], true
}

// at is s as a member at level has it: the server's in place of what they don't have.
func (s style) at(level int) style {
	if _, ok := optionAt(styleBackgrounds(), s.background, level); !ok {
		s.background = ""
	}
	if _, ok := optionAt(styleColors(), s.color, level); !ok {
		s.color = ""
	}
	return s
}

// over is the server's look with what a member at level picked in its place. A color of their own
// leaves the server's background, an uploaded image too.
func (s style) over(look cardlook.Look, level int) cardlook.Look {
	if o, ok := optionAt(styleBackgrounds(), s.background, level); ok && o.name != "" {
		look.Background = card.Background(o.name)
	}
	if o, ok := optionAt(styleColors(), s.color, level); ok && o.name != "" {
		look.Accent = o.color
	}
	return look
}

// nextStyles are the options that come next to a member at level, all at the same level; none when
// they have them all.
func nextStyles(level int) []styleOption {
	var next []styleOption
	for _, o := range slices.Concat(styleBackgrounds(), styleColors()) {
		switch {
		case o.level <= level || len(next) > 0 && o.level > next[0].level:
		case len(next) > 0 && o.level == next[0].level:
			next = append(next, o)
		default:
			next = []styleOption{o}
		}
	}
	return next
}

// nextLine says what comes next to a member at level, "" when nothing does.
func nextLine(p *i18n.Printer, level int) string {
	next := nextStyles(level)
	if len(next) == 0 {
		return ""
	}
	names := next[len(next)-1].label
	for i := len(next) - 2; i >= 0; i-- {
		names = msgStyleList(next[i].label, names)
	}
	return p.Text(msgStyleNext(names, next[0].level))
}

// styleButton opens the presser's own card with the menus.
func styleButton(p *i18n.Printer) discord.LayoutComponent {
	return discord.NewActionRow(discord.NewSecondaryButton(p.Text(msgStyleButton()), "/levels"+stylePath))
}

// styleMenus are the two menus of a member at level, their look s selected.
func styleMenus(p *i18n.Printer, s style, level int) []discord.LayoutComponent {
	s = s.at(level)
	menu := func(path string, name core.Msg, options []styleOption, current string) discord.LayoutComponent {
		options = unlocked(options, level)
		entries := make([]discord.StringSelectMenuOption, len(options))
		for i, o := range options {
			value := o.name
			if value == "" {
				value = optServer
			}
			entries[i] = discord.NewStringSelectMenuOption(p.Text(o.label), value).WithDefault(o.name == current)
		}
		return discord.NewActionRow(discord.NewStringSelectMenu("/levels"+path, p.Text(name), entries...))
	}
	return []discord.LayoutComponent{
		menu(backgroundPath, msgStyleBackground(), styleBackgrounds(), s.background),
		menu(colorPath, msgStyleColor(), styleColors(), s.color),
	}
}

// styleDB is where picks are kept. Each method saves one ("" is the server's) and returns the
// member's look after it.
type styleDB interface {
	pickBackground(ctx context.Context, user snowflake.ID, name string) (style, error)
	pickColor(ctx context.Context, user snowflake.ID, name string) (style, error)
}

// pgStyles is styleDB over the pool, for guild. A pick writes the member's row by its key, apart from
// the flush's columns: their XP is the same whichever comes first.
type pgStyles struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

func (p pgStyles) pickBackground(ctx context.Context, user snowflake.ID, name string) (style, error) {
	r, err := queries.New().PickBackground(ctx, p.pool, queries.PickBackgroundParams{GuildID: db.ID64(p.guild), UserID: db.ID64(user), Background: name})
	if err != nil {
		return style{}, fmt.Errorf("save card background: %w", err)
	}
	return style{background: r.Background, color: r.Color}, nil
}

func (p pgStyles) pickColor(ctx context.Context, user snowflake.ID, name string) (style, error) {
	r, err := queries.New().PickColor(ctx, p.pool, queries.PickColorParams{GuildID: db.ID64(p.guild), UserID: db.ID64(user), Color: name})
	if err != nil {
		return style{}, fmt.Errorf("save card color: %w", err)
	}
	return style{background: r.Background, color: r.Color}, nil
}

// styleTurns lets one pick of a member at a time be drawn and sent, so the card sent last shows the last
// one stored. Members may share a turn, which keeps their number fixed.
type styleTurns [64]*semaphore.Weighted

func newStyleTurns() styleTurns {
	var t styleTurns
	for i := range t {
		t[i] = semaphore.NewWeighted(1)
	}
	return t
}

// of is user's turn, by when their account was made: an ID's low bits are nearly always 0.
func (t *styleTurns) of(user snowflake.ID) *semaphore.Weighted {
	return t[uint64(user)>>22%uint64(len(t))]
}

// presser is who pressed, as a card shows them.
func (m *Module) presser(e *handler.ComponentEvent) rankMember {
	if rm := e.Member(); rm != nil {
		return m.memberOf(e.User(), &rm.Member)
	}
	return m.memberOf(e.User(), nil)
}

// styleOpen answers the Style button under any rank card with the presser's own card and the menus,
// ephemeral.
func (m *Module) styleOpen(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	p, who := m.locales.ForInteraction(e.ComponentInteraction), m.presser(e)
	v, err := m.readRank(e.Ctx, &who)
	if err != nil {
		return fmt.Errorf("card style: %w", err)
	}
	if v.XP == 0 {
		return answerComponent(e, ephemeralText(p.Text(msgNoXp())), "answer card style")
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer card style: %w", err)
	}
	return m.showStyle(e.Ctx, e, p, v, &who)
}

// stylePick is the handler of a menu: save keeps what was picked out of options for the presser, whose
// card is then drawn again in place of the last. The pick is saved before the press is answered: what the
// member sees done is kept. One they don't have (any more) isn't saved, and the menus come back without
// it. The card is drawn from the row read again in the member's turn: of two quick picks, whichever is
// drawn last shows both.
func (m *Module) stylePick(options func() []styleOption, save func(ctx context.Context, user snowflake.ID, name string) (style, error),
) handler.SelectMenuComponentHandler {
	return func(data discord.SelectMenuInteractionData, e *handler.ComponentEvent) error {
		name, err := pickedStyle(data)
		if err != nil {
			return fmt.Errorf("card style: %w", err)
		}
		who := m.presser(e)
		qctx, cancel := db.Bound(e.Ctx) // both statements come before the answer
		defer cancel()
		v, err := m.readRank(qctx, &who)
		if err != nil {
			return fmt.Errorf("card style: %w", err)
		}
		if _, ok := optionAt(options(), name, v.Level); ok && v.XP > 0 {
			if _, err = save(qctx, e.User().ID, name); err != nil {
				return err
			}
		}
		if err = e.DeferUpdateMessage(); err != nil {
			return fmt.Errorf("defer card style: %w", err)
		}
		ctx, cancel := context.WithTimeout(e.Ctx, m.cardTimeout) // the wait included
		defer cancel()
		turn := m.styleTurns.of(e.User().ID)
		if err = turn.Acquire(ctx, 1); err != nil {
			return fmt.Errorf("wait to draw card style: %w", err)
		}
		defer turn.Release(1)
		if v, err = m.readRank(ctx, &who); err != nil {
			return fmt.Errorf("card style: %w", err)
		}
		return m.showStyle(ctx, e, m.locales.ForInteraction(e.ComponentInteraction), v, &who)
	}
}

// pickedStyle is the one name a menu's data has, "" for the server's.
func pickedStyle(data discord.SelectMenuInteractionData) (string, error) {
	d, ok := data.(discord.StringSelectMenuInteractionData)
	if !ok || len(d.Values) != 1 {
		return "", errors.New("not one look picked")
	}
	if d.Values[0] == optServer {
		return "", nil
	}
	return d.Values[0], nil
}

// showStyle puts v's card, the menus and what comes next in e's deferred answer.
func (m *Module) showStyle(ctx context.Context, e *handler.ComponentEvent, p *i18n.Printer, v RankView, who *rankMember) error {
	if err := m.editCard(ctx, e.UpdateInteractionResponse, nextLine(p, v.Level), func(ctx context.Context) (discord.MessageUpdate, error) {
		if v.XP == 0 { // taken since the menus were shown
			text := p.Text(msgNoXp())
			return discord.MessageUpdate{Content: &text, Components: &[]discord.LayoutComponent{}}, nil
		}
		f, err := m.rankFile(ctx, p, v, who)
		if err != nil {
			return discord.MessageUpdate{}, err
		}
		menus := styleMenus(p, v.Style, v.Level)
		return discord.MessageUpdate{Files: []*discord.File{f}, Components: &menus}, nil
	}); err != nil {
		return fmt.Errorf("answer card style: %w", err)
	}
	return nil
}
