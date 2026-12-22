package extannounce

import (
	"context"
	"fmt"
	"strconv"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex"
)

// Component patterns under the module's mount (openID, pageID, langID).
const (
	patternOpen = pathOpen + "/{post}"
	patternPage = pathPage + "/{post}/{lang}/{nav}/{page}"
	patternLang = pathLang + "/{post}"
)

// Components implements core.Interactive: a post's All changes button, and its private list's
// page buttons and language menu (ADR 0010, ext-bulk §2).
func (m *Module) Components(r handler.Router) {
	r.ButtonComponent(patternOpen, m.openList)
	r.ButtonComponent(patternPage, m.turnPage)
	r.SelectMenuComponent(patternLang, m.chooseLang)
}

// ComponentCaps implements core.Interactive: all public. The list shows what the index
// publishes, through the display filters, whatever the custom ID.
func (*Module) ComponentCaps() map[string]core.CapID {
	return map[string]core.CapID{patternOpen: core.Public, patternPage: core.Public, patternLang: core.Public}
}

// openList answers a post's All changes button with its list's first page, ephemeral.
func (m *Module) openList(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	id, err := parsePost(e.Vars["post"])
	if err != nil {
		return fmt.Errorf("open list: %w", err)
	}
	mc, err := m.listMessage(e, listAsk{post: id, lang: langAll, page: 1})
	if err != nil {
		return fmt.Errorf("open list: %w", err)
	}
	if err := e.CreateMessage(mc); err != nil {
		return fmt.Errorf("answer open list: %w", err)
	}
	return nil
}

// turnPage turns a list to the page its button leads to.
func (m *Module) turnPage(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	id, err := parsePost(e.Vars["post"])
	if err != nil {
		return fmt.Errorf("list page: %w", err)
	}
	page, err := strconv.Atoi(e.Vars["page"])
	if err != nil {
		return fmt.Errorf("list page: page %q is not a number", e.Vars["page"])
	}
	return m.updateList(e, listAsk{post: id, lang: e.Vars["lang"], page: page})
}

// chooseLang turns a list to the first page of the language chosen in its menu.
func (m *Module) chooseLang(data discord.SelectMenuInteractionData, e *handler.ComponentEvent) error {
	id, err := parsePost(e.Vars["post"])
	if err != nil {
		return fmt.Errorf("list language: %w", err)
	}
	choice, ok := data.(discord.StringSelectMenuInteractionData)
	if !ok || len(choice.Values) != 1 {
		return fmt.Errorf("list language: not one string option: %T", data)
	}
	return m.updateList(e, listAsk{post: id, lang: choice.Values[0], page: 1})
}

// updateList turns the pressed list to the page ask names. Only a private list has these
// components; a press on any other message is refused rather than rewriting what others see.
func (m *Module) updateList(e *handler.ComponentEvent, ask listAsk) error {
	if !e.Message.Flags.Has(discord.MessageFlagEphemeral) {
		return fmt.Errorf("list of post %d: message %d isn't private", ask.post, e.Message.ID)
	}
	mc, err := m.listMessage(e, ask)
	if err != nil {
		return fmt.Errorf("list of post %d: %w", ask.post, err)
	}
	if err := e.UpdateMessage(discord.MessageUpdate{
		Content: &mc.Content, Embeds: &mc.Embeds, Components: &mc.Components, AllowedMentions: mc.AllowedMentions,
	}); err != nil {
		return fmt.Errorf("answer list of post %d: %w", ask.post, err)
	}
	return nil
}

// listMessage is the ephemeral message ask is answered with, in the presser's locale: a page of
// the list, or a text when the post isn't kept any more or the filters hide it all. The index's
// settings apply as they are now. Its embeds and components are never nil, so an update clears
// what it doesn't show.
func (m *Module) listMessage(e *handler.ComponentEvent, ask listAsk) (discord.MessageCreate, error) {
	p := m.locales.ForInteraction(e.ComponentInteraction)
	mc := discord.MessageCreate{
		Embeds: []discord.Embed{}, Components: []discord.LayoutComponent{},
		AllowedMentions: &discord.AllowedMentions{}, Flags: discord.MessageFlagEphemeral,
	}
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	kept, repo, ok, err := m.listed(ctx, ask.post)
	if err != nil {
		return discord.MessageCreate{}, err
	}
	if !ok {
		mc.Content = p.Text(msgExpired())
		return mc, nil
	}
	r := &renderer{text: p.Text, repo: repo, filter: m.idx.Filter()}
	page, ok := r.list(kept.pub, ask)
	if !ok {
		mc.Content = p.Text(msgNothing())
		return mc, nil
	}
	mc.Embeds = append(mc.Embeds, page.embed)
	mc.Components = append(mc.Components, page.components...)
	return mc, nil
}

// listed is a post's changes and its repository as it is now: without links and named by its URL
// while the index can't tell. False when the post's changes aren't kept or its repository was
// removed.
func (m *Module) listed(ctx context.Context, id int64) (keptPost, extindex.Repo, bool, error) {
	kept, ok, err := m.kept.get(ctx, id, m.readKept)
	if err != nil || !ok {
		return keptPost{}, extindex.Repo{}, false, err
	}
	repo, _, state, err := m.idx.Repository(ctx, m.pool, kept.url)
	if err != nil {
		return keptPost{}, extindex.Repo{}, false, fmt.Errorf("read repository %s: %w", kept.url, err)
	}
	switch state {
	case extindex.RepoPresent:
		return kept, repo, true, nil
	case extindex.RepoRemoved:
		return keptPost{}, extindex.Repo{}, false, nil
	default:
		return kept, extindex.Repo{URL: kept.url, Link: extindex.LinkNone}, true, nil
	}
}

// readKept reads and decodes a post's changes; false when its row is gone or emptied.
func (m *Module) readKept(ctx context.Context, id int64) (keptPost, bool, error) {
	url, raw, found, err := readListed(ctx, m.pool, m.guild, id)
	if err != nil || !found {
		return keptPost{}, false, err
	}
	pub, err := decodeDiff(raw)
	if err != nil {
		return keptPost{}, false, fmt.Errorf("post %d: %w", id, err)
	}
	if pub.total() == 0 {
		return keptPost{}, false, nil
	}
	return keptPost{id: id, url: url, pub: pub, raw: len(raw)}, true, nil
}

// parsePost reads a custom ID's post: a positive row ID.
func parsePost(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("post %q is not an ID", s)
	}
	return id, nil
}
