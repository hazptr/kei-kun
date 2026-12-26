package starboard

import (
	"net/http"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Page is the starboard's dashboard section: what its settings page says of the channels left out. It reads
// the gateway caches only and is there in every mode of the module, Off included: a starboard is set up
// before it is switched on.
type Page struct{ d PageDeps }

// PageDeps is what the section reads through.
type PageDeps struct {
	GuildID snowflake.ID
	Caches  pageCache
	Self    identity
}

// pageCache is what the section reads from the gateway caches (the client's Caches).
type pageCache interface {
	core.RoleCache
	channelCache
	pickers.ChannelCache
}

var _ webapi.Provider = (*Page)(nil)

// NewPage returns the section.
func NewPage(d PageDeps) *Page { return &Page{d: d} }

// Name implements webapi.Provider: the module's name.
func (*Page) Name() string { return Name }

// Title implements webapi.Provider.
func (*Page) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider: dashboard.use, as what is answered are channels the viewer sees.
func (*Page) Cap() core.CapID { return webapi.CapUse }

// API implements webapi.Provider.
func (p *Page) API(r *webapi.Router) {
	webapi.Get(r.Need(webapi.CapUse), PathLeftOut, p.leftOut)
}

// leftOut answers GET /left-out.
func (p *Page) leftOut(r *http.Request) (pickers.Channels, error) {
	const param = "channel"
	if err := webapi.Params(r, param); err != nil {
		return pickers.Channels{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	id, err := webapi.ID(r, param)
	if err != nil {
		return pickers.Channels{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	c, sees := p.d.Caches, pickers.Sees(p.d.Caches, p.d.GuildID, webapi.ViewerOf(r))
	board, ok := c.Channel(id)
	if !ok || board.GuildID() != p.d.GuildID || !sees(board) {
		return pickers.Channels{Channels: []pickers.Channel{}}, nil
	}
	types := sourceTypes()
	return pickers.ChannelList(c.ChannelsForGuild(p.d.GuildID), func(ch discord.GuildChannel) bool {
		return slices.Contains(types, ch.Type()) && ch.ID() != id && !hidden(ch) && sees(ch) && (refused(c, board, ch) != "" || !p.reads(ch))
	}), nil
}

// reads reports whether the bot can read ch, and true while the caches can't tell.
func (p *Page) reads(ch discord.GuildChannel) bool {
	me, err := core.CachedMember(p.d.Caches, p.d.GuildID, p.d.Self.ID())
	return err != nil || p.d.Caches.MemberPermissionsInChannel(ch, me).Has(pickers.ToRead(ch.Type()))
}
