package emoji

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// /emoji-manage (ADR 0022 §12, managing the server's emoji): rename and delete, under emoji.manage.
// A root of its own, so that cmdsync can hide it behind Manage Expressions without hiding
// /emoji's adds.

const (
	cmdManage = "emoji-manage"
	subRename = "rename"
	subDelete = "delete"
	// deleteButtonPattern is the Delete button's pattern under the module: "/emoji/manage/delete/<id>".
	deleteButtonPattern = "/manage/delete/{id}"
)

// manageCommand is /emoji-manage.
func (m *Module) manageCommand() core.Command {
	desc := func(msg core.Msg) (string, map[discord.Locale]string) {
		return msg.English(), m.locales.Descriptions(msg)
	}
	maxLen := maxName
	emojiOpt := func() discord.ApplicationCommandOptionString {
		d, dl := desc(msgOptManageEmoji())
		return discord.ApplicationCommandOptionString{
			Name: optEmoji, Description: d, DescriptionLocalizations: dl, Required: true, MaxLength: &maxLen,
			Autocomplete: true,
		}
	}
	nd, ndl := desc(msgOptNewName())
	rd, rdl := desc(msgSubRename())
	dd, ddl := desc(msgSubDelete())
	cd, cdl := desc(msgCmdEmojiManage())
	return core.Command{
		Create: discord.SlashCommandCreate{
			Name: cmdManage, Description: cd, DescriptionLocalizations: cdl,
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
			Options: []discord.ApplicationCommandOption{
				discord.ApplicationCommandOptionSubCommand{
					Name: subRename, Description: rd, DescriptionLocalizations: rdl,
					Options: []discord.ApplicationCommandOption{emojiOpt(), discord.ApplicationCommandOptionString{
						Name: optName, Description: nd, DescriptionLocalizations: ndl, Required: true, MaxLength: &maxLen,
					}},
				},
				discord.ApplicationCommandOptionSubCommand{
					Name: subDelete, Description: dd, DescriptionLocalizations: ddl,
					Options: []discord.ApplicationCommandOption{emojiOpt()},
				},
			},
		},
		Timeout: timeout,
		Caps:    map[string]core.CapID{"/" + cmdManage + "/" + subRename: CapManage, "/" + cmdManage + "/" + subDelete: CapManage},
		Mount: func(r handler.Router) {
			r.SlashCommand("/"+cmdManage+"/"+subRename, m.slashRename)
			r.Autocomplete("/"+cmdManage+"/"+subRename, m.autocompleteEmoji)
			r.SlashCommand("/"+cmdManage+"/"+subDelete, m.slashDelete)
			r.Autocomplete("/"+cmdManage+"/"+subDelete, m.autocompleteEmoji)
		},
	}
}

// slashRename answers /emoji-manage rename: deferred, the emoji found by the value, then the
// rename through the core.
func (m *Module) slashRename(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	if err := m.guildOf(e.GuildID()); err != nil {
		return err
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /emoji-manage rename: %w", err)
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	var res core.Msg
	em, ref := m.resolveEmoji(e.Ctx, data.String(optEmoji))
	if ref.Kind == 0 {
		var out Managed
		out, ref = m.changeOne(e.Ctx, actorOf(e.User()), Change{Kind: ChangeRename, ID: em.ID, Name: data.String(optName)})
		switch {
		case ref.Kind != 0:
		case out.Unchanged:
			res = msgUnchanged()
		default:
			res = msgRenamed(mention(out.Emoji))
		}
	}
	if ref.Kind != 0 {
		res = ref.Msg
	}
	return editText(e.UpdateInteractionResponse, p.Text(res), "answer /emoji-manage rename")
}

// slashDelete answers /emoji-manage delete: deferred, the emoji found by the value, then the
// confirmation with the Delete button, which carries only the ID.
func (m *Module) slashDelete(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	if err := m.guildOf(e.GuildID()); err != nil {
		return err
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /emoji-manage delete: %w", err)
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	em, ref := m.resolveEmoji(e.Ctx, data.String(optEmoji))
	if ref.Kind != 0 {
		return editText(e.UpdateInteractionResponse, p.Text(ref.Msg), "answer /emoji-manage delete")
	}
	content := p.Text(msgDeleteConfirm(mention(em), discordfmt.EscapeInline(em.Name)))
	mu := discord.MessageUpdate{
		Content: &content, AllowedMentions: &discord.AllowedMentions{},
		Components: &[]discord.LayoutComponent{discord.NewActionRow(
			discord.NewDangerButton(p.Text(msgButtonDelete()), deleteButtonID(em.ID)),
		)},
	}
	if _, err := e.UpdateInteractionResponse(mu); err != nil {
		return fmt.Errorf("answer /emoji-manage delete: %w", err)
	}
	return nil
}

// deleteButtonID is the Delete button's custom ID.
func deleteButtonID(id snowflake.ID) string { return "/" + Name + "/manage/delete/" + id.String() }

// buttonDelete answers the Delete button: a deferred update before anything else, the delete
// through the core with the custom ID's ID parsed as untrusted input, and the message edited to
// the result, its button gone.
func (m *Module) buttonDelete(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	if err := m.guildOf(e.GuildID()); err != nil {
		return err
	}
	if err := e.DeferUpdateMessage(); err != nil {
		return fmt.Errorf("defer Delete: %w", err)
	}
	p := m.locales.ForInteraction(e.ComponentInteraction)
	var res core.Msg
	id, err := snowflake.Parse(e.Vars["id"])
	if err != nil {
		res = msgEmojiNotFound()
	} else {
		out, ref := m.changeOne(e.Ctx, actorOf(e.User()), Change{Kind: ChangeDelete, ID: id})
		res = ref.Msg
		if ref.Kind == 0 {
			res = msgDeleted(discordfmt.EscapeInline(out.Emoji.Name))
		}
	}
	content := p.Text(res)
	mu := discord.MessageUpdate{
		Content: &content, Components: &[]discord.LayoutComponent{}, AllowedMentions: &discord.AllowedMentions{},
	}
	if _, err := e.UpdateInteractionResponse(mu); err != nil {
		return fmt.Errorf("answer Delete: %w", err)
	}
	return nil
}

// editText edits the deferred answer to content, pinging nobody.
func editText(edit func(discord.MessageUpdate, ...rest.RequestOpt) (*discord.Message, error), content, what string) error {
	mu := discord.MessageUpdate{Content: &content, AllowedMentions: &discord.AllowedMentions{}}
	if _, err := edit(mu); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// resolveEmoji finds the emoji a command's value names, in the server's list (peekList): an ID
// (a choice) of one of its emoji, else a name matched case-insensitively. Refused: none (Emoji
// not found.), several differing only in case, a managed emoji, and no list at all.
func (m *Module) resolveEmoji(ctx context.Context, value string) (discord.Emoji, Refusal) {
	lctx, cancel := context.WithTimeout(ctx, listTimeout)
	list, ok := m.peekList(lctx)
	cancel()
	if !ok {
		if until := m.pausedUntil(); !until.IsZero() {
			return discord.Emoji{}, Refusal{Kind: Paused, Msg: msgPaused(discordTime(until)), Until: until}
		}
		return discord.Emoji{}, Refusal{Kind: Unavailable, Msg: msgDiscordUnavailable()}
	}
	value = strings.TrimSpace(value)
	found := func(e discord.Emoji) (discord.Emoji, Refusal) {
		if e.Managed {
			return discord.Emoji{}, refused(msgManaged())
		}
		return e, Refusal{}
	}
	if id, err := snowflake.Parse(value); err == nil {
		if i := slices.IndexFunc(list, func(e discord.Emoji) bool { return e.ID == id }); i >= 0 {
			return found(list[i])
		}
	}
	var named []discord.Emoji
	for _, e := range list {
		if strings.EqualFold(e.Name, value) {
			named = append(named, e)
		}
	}
	switch len(named) {
	case 0:
		return discord.Emoji{}, Refusal{Kind: NotFound, Msg: msgEmojiNotFound()}
	case 1:
		return found(named[0])
	}
	return discord.Emoji{}, refused(msgSeveralNamed(discordfmt.EscapeInline(value)))
}

// peekList is the server's emoji for the commands and their autocomplete, read as GET /emoji
// reads them, outside the lock: the slot cache when under a minute old or while the writes'
// pause runs, else one list read within ctx (a 429 setting the pause), the cache however old
// when it fails. False without any list.
func (m *Module) peekList(ctx context.Context) ([]discord.Emoji, bool) {
	list, at, ok := m.cachedList()
	if ok && m.now().Sub(at) < slotsFresh || !m.pausedUntil().IsZero() {
		return list, ok
	}
	gen := m.writeGen()
	got, err := m.rest.GetEmojis(m.guild, rest.WithCtx(ctx))
	if err != nil {
		if re, is := errors.AsType[*rest.Error](err); is && re.Response != nil && re.Response.StatusCode == http.StatusTooManyRequests {
			m.backoffFrom(ctx, err)
		}
		m.log.DebugContext(ctx, "list emoji for a command", slog.Any("err", err))
		return list, ok
	}
	m.setList(got, gen)
	return got, true
}

// autocompleteEmoji offers the server's non-managed emoji, from peekList within
// autocompleteBudget: names starting with the typed text first, then those holding it, each
// by name, case-insensitively; 25 choices "name · animated" valued by ID.
func (m *Module) autocompleteEmoji(e *handler.AutocompleteEvent) error {
	choices := []discord.AutocompleteChoice{}
	if m.guildOf(e.GuildID()) == nil && e.Data.Focused().Name == optEmoji {
		ctx, cancel := context.WithTimeout(e.Ctx, autocompleteBudget)
		list, _ := m.peekList(ctx)
		cancel()
		p := m.locales.ForInteraction(e.AutocompleteInteraction)
		for _, em := range emojiChoices(list, e.Data.String(optEmoji)) {
			choices = append(choices, emojiChoice(em, p))
		}
	}
	if err := e.AutocompleteResult(choices); err != nil {
		return fmt.Errorf("/emoji-manage autocomplete: answer: %w", err)
	}
	return nil
}

// emojiChoices are list's non-managed emoji matching typed: prefix matches, then substring
// ones, each by name, case-insensitively; at most maxChoices.
func emojiChoices(list []discord.Emoji, typed string) []discord.Emoji {
	q := strings.ToLower(strings.TrimSpace(typed))
	var prefix, inner []discord.Emoji
	for _, em := range list {
		n := strings.ToLower(em.Name)
		switch {
		case em.Managed:
		case strings.HasPrefix(n, q):
			prefix = append(prefix, em)
		case strings.Contains(n, q):
			inner = append(inner, em)
		}
	}
	byName := func(x, y discord.Emoji) int {
		return cmp.Or(cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)), cmp.Compare(x.ID, y.ID))
	}
	slices.SortFunc(prefix, byName)
	slices.SortFunc(inner, byName)
	prefix = append(prefix, inner...)
	return prefix[:min(len(prefix), maxChoices)]
}

// emojiChoice is an emoji as a choice: its name, "· animated" for an animated one; valued by ID.
func emojiChoice(em discord.Emoji, p *i18n.Printer) discord.AutocompleteChoice {
	name := em.Name
	if em.Animated {
		name = p.Text(msgChoiceAnimated(name))
	}
	if r := []rune(name); len(r) > maxChoiceName {
		name = string(r[:maxChoiceName-1]) + "…"
	}
	return discord.AutocompleteChoiceString{Name: name, Value: em.ID.String()}
}
