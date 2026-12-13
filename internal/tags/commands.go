package tags

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// Command, subcommand and option names: also the interaction paths and data keys.
const (
	cmdTag    = "tag"
	cmdTags   = "tags"
	subCreate = "create"
	subEdit   = "edit"
	subDelete = "delete"
	subAlias  = "alias"
	subInfo   = "info"
	subList   = "list"
	subExport = "export"
	optName   = "name"
	optAlias  = "alias"

	// Modal input custom IDs.
	inputName = "name"
	inputBody = "body"
)

// Discord's limits that /tags list, the info embed and /tags export keep to.
const (
	maxChoices     = 25
	maxDescription = 4096
	// maxAttachment is the size of a file a bot may attach in any server (more in boosted
	// ones). At most 1,000 tags of 2,000 units, an export is far below it but for bodies of
	// mostly escaped control characters.
	maxAttachment = 10 << 20
)

// Commands implements core.Commander: /tag for everyone, and /tags, whose create, edit,
// delete, alias and export are for managers (the cores check) and info and list for everyone.
// A command with subcommands takes no option of its own, so posting and managing are two.
func (m *Module) Commands() []core.Command {
	guildOnly := []discord.InteractionContextType{discord.InteractionContextTypeGuild}
	nameLen := MaxName
	name := func(desc core.Msg, autocomplete, required bool) discord.ApplicationCommandOptionString {
		return discord.ApplicationCommandOptionString{
			Name: optName, Description: desc.English(), DescriptionLocalizations: m.locales.Descriptions(desc),
			Required: required, Autocomplete: autocomplete, MaxLength: &nameLen,
		}
	}
	sub := func(n string, desc core.Msg, opts ...discord.ApplicationCommandOption) discord.ApplicationCommandOptionSubCommand {
		return discord.ApplicationCommandOptionSubCommand{
			Name: n, Description: desc.English(), DescriptionLocalizations: m.locales.Descriptions(desc), Options: opts,
		}
	}
	tagged := name(msgOptName(), true, true)
	return []core.Command{
		{
			Create: discord.SlashCommandCreate{
				Name: cmdTag, Description: msgCmdTag().English(), DescriptionLocalizations: m.locales.Descriptions(msgCmdTag()),
				Contexts: guildOnly, Options: []discord.ApplicationCommandOption{tagged},
			},
			Mount: func(r handler.Router) {
				r.SlashCommand("/"+cmdTag, m.slashTag)
				r.Autocomplete("/"+cmdTag, m.autocomplete)
			},
		},
		{
			Create: discord.SlashCommandCreate{
				Name: cmdTags, Description: msgCmdTags().English(), DescriptionLocalizations: m.locales.Descriptions(msgCmdTags()),
				Contexts: guildOnly,
				Options: []discord.ApplicationCommandOption{
					sub(subCreate, msgSubCreate(), name(msgOptNewName(), false, false)),
					sub(subEdit, msgSubEdit(), tagged),
					sub(subDelete, msgSubDelete(), tagged),
					sub(subAlias, msgSubAlias(), tagged, discord.ApplicationCommandOptionString{
						Name: optAlias, Description: msgOptAlias().English(), DescriptionLocalizations: m.locales.Descriptions(msgOptAlias()),
						Required: true, MaxLength: &nameLen,
					}),
					sub(subInfo, msgSubInfo(), tagged),
					sub(subList, msgSubList()),
					sub(subExport, msgSubExport()),
				},
			},
			Mount: func(r handler.Router) {
				r.SlashCommand("/tags/"+subCreate, m.slashCreate)
				r.SlashCommand("/tags/"+subEdit, m.slashEdit)
				r.SlashCommand("/tags/"+subDelete, m.slashDelete)
				r.SlashCommand("/tags/"+subAlias, m.slashAlias)
				r.SlashCommand("/tags/"+subInfo, m.slashInfo)
				r.SlashCommand("/tags/"+subList, m.slashList)
				r.SlashCommand("/tags/"+subExport, m.slashExport)
				for _, s := range []string{subEdit, subDelete, subAlias, subInfo} {
					r.Autocomplete("/tags/"+s, m.autocomplete)
				}
			},
		},
	}
}

// Components implements core.Interactive: the create and edit modals, custom IDs
// "/tags/create" and "/tags/edit/<tag id>/<version>" (editModalID).
func (m *Module) Components(r handler.Router) {
	r.Modal("/"+subCreate, m.modalCreate)
	r.Modal("/"+subEdit+"/{id}/{since}", m.modalEdit)
}

// autocomplete offers up to 25 names (primary and aliases) starting with, then containing, the
// typed text, from the index; none before it loads.
func (m *Module) autocomplete(e *handler.AutocompleteEvent) error {
	choices := []discord.AutocompleteChoice{}
	if e.Data.Focused().Name == optName {
		for _, n := range m.index.get().match(e.Data.String(optName), maxChoices) {
			choices = append(choices, discord.AutocompleteChoiceString{Name: n, Value: n})
		}
	}
	if err := e.AutocompleteResult(choices); err != nil {
		return fmt.Errorf("tag autocomplete: %w", err)
	}
	return nil
}

// slashTag answers /tag <name>: the tag in the channel when the member may send messages there
// and the channel isn't cooling down (which this answer then starts), else ephemerally under
// "Posted privately.". Either way the use is counted. The index answers, so it doesn't defer.
func (m *Module) slashTag(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	snap, err := m.snapshot()
	if err != nil {
		return fmt.Errorf("/tag: %w", err)
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	t, ok := snap.lookup(cleanName(data.String(optName)))
	if !ok {
		return reply(e.CreateMessage, ephemeral(p.Text(msgNotFound(core.Quoted(cleanName(data.String(optName)))))), "answer /tag")
	}
	who := caller{userID: e.User().ID, name: e.User().Username, channelID: e.Channel().ID()}
	if mem := e.Member(); mem != nil {
		who.name = shownName(mem.User, &mem.Member)
	}
	r := render(t.content, who)
	s, now := m.settings.Current(), m.now()
	public := canSend(e.Channel(), e.Member()) && m.cool.allow(who.channelID, now, s.Cooldown)
	mc := discord.MessageCreate{Content: r.text, AllowedMentions: allowedMentions(r, who)}
	if !public {
		mc = ephemeral(privately(p, r.text))
		mc.AllowedMentions = allowedMentions(r, who)
	}
	mc.Flags = r.flags(mc.Flags)
	if err := e.CreateMessage(mc); err != nil {
		if public {
			m.cool.release(who.channelID, now, s.Cooldown)
		}
		return fmt.Errorf("answer /tag: %w", err)
	}
	if err := m.countUse(e.Ctx, t.id); err != nil {
		m.log.ErrorContext(e.Ctx, "count tag use", slog.String("tag", t.name), slog.Any("err", err))
	}
	return nil
}

// privately is text under the "Posted privately." line, cut so the whole fits a message.
func privately(p *i18n.Printer, text string) string {
	room := maxMessage - discordfmt.Units(p.Text(msgPostedPrivately(""))) - 1
	return p.Text(msgPostedPrivately(discordfmt.Cut(text, room, func(s string) string { return s })))
}

// canSend reports whether the member may post in the interaction's channel: Send Messages, or
// Send Messages in Threads in a thread, as Discord resolved their permissions there.
func canSend(ch discord.InteractionChannel, mem *discord.ResolvedMember) bool {
	if mem == nil || ch.MessageChannel == nil {
		return false
	}
	need := discord.PermissionSendMessages
	if gc, ok := ch.MessageChannel.(discord.GuildChannel); ok && isThread(gc.Type()) {
		need = discord.PermissionSendMessagesInThreads
	}
	return mem.Permissions.Has(need) || mem.Permissions.Has(discord.PermissionAdministrator)
}

// isThread reports whether t is a thread.
func isThread(t discord.ChannelType) bool {
	return t == discord.ChannelTypeGuildPublicThread || t == discord.ChannelTypeGuildPrivateThread ||
		t == discord.ChannelTypeGuildNewsThread
}

// actor is the member who used an interaction, as the cores take them: their roles and
// server-wide permissions from the caches. Outside a guild it is the zero Actor, which no rule
// lets manage; a member the cache can't answer for is an error (the host answers it).
func (m *Module) actor(guildID *snowflake.ID, member *discord.ResolvedMember) (Actor, error) {
	if guildID == nil || member == nil {
		return Actor{Via: ViaCommand}, nil
	}
	mem, err := core.MemberFromCache(m.caches, *guildID, member.User.ID, &member.Member)
	if err != nil {
		return Actor{}, fmt.Errorf("manager check: %w", err)
	}
	return Actor{ID: member.User.ID, Member: mem, Via: ViaCommand}, nil
}

// slashCreate answers /tags create [name]: managers get the modal, the name filled in.
func (m *Module) slashCreate(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	a, err := m.actor(e.GuildID(), e.Member())
	if err != nil {
		return fmt.Errorf("/tags create: %w", err)
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	if !m.mayManage(&a) {
		return reply(e.CreateMessage, ephemeral(p.Text(msgNotManager())), "refuse /tags create")
	}
	nameIn := discord.NewShortTextInput(inputName).WithRequired(true).WithMaxLength(MaxName).
		WithValue(strings.TrimSpace(data.String(optName)))
	bodyIn := discord.NewParagraphTextInput(inputBody).WithRequired(true).WithMaxLength(MaxContent)
	modal := discord.NewModalCreate("/tags/"+subCreate, p.Text(msgModalCreate()),
		discord.NewLabel(p.Text(msgFieldName()), nameIn), discord.NewLabel(p.Text(msgFieldBody()), bodyIn))
	if err := e.Modal(modal); err != nil {
		return fmt.Errorf("/tags create: modal: %w", err)
	}
	return nil
}

// modalCreate creates the tag the create modal names.
func (m *Module) modalCreate(e *handler.ModalEvent) error {
	a, err := m.actor(e.GuildID(), e.Member())
	if err != nil {
		return fmt.Errorf("create tag: %w", err)
	}
	p := m.locales.ForInteraction(e.ModalSubmitInteraction)
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	prep, refusal, err := m.PrepareCreate(ctx, a, e.Data.Text(inputName), e.Data.Text(inputBody))
	return m.finish(ctx, e.CreateMessage, p, prep, refusal, err, "create tag", func(o Outcome) core.Msg {
		return msgCreated(core.Quoted(o.Name))
	})
}

// slashEdit answers /tags edit <name>: managers get the modal with the current body.
func (m *Module) slashEdit(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	a, err := m.actor(e.GuildID(), e.Member())
	if err != nil {
		return fmt.Errorf("/tags edit: %w", err)
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	if !m.mayManage(&a) {
		return reply(e.CreateMessage, ephemeral(p.Text(msgNotManager())), "refuse /tags edit")
	}
	t, ok, err := m.find(data.String(optName))
	if err != nil {
		return fmt.Errorf("/tags edit: %w", err)
	}
	if !ok {
		return reply(e.CreateMessage, ephemeral(p.Text(msgNotFound(core.Quoted(cleanName(data.String(optName)))))), "answer /tags edit")
	}
	bodyIn := discord.NewParagraphTextInput(inputBody).WithRequired(true).WithMaxLength(MaxContent).WithValue(t.content)
	title := discordfmt.Truncate(p.Text(msgModalEdit(t.name)), 45)
	modal := discord.NewModalCreate(editModalID(t), title,
		discord.NewLabel(p.Text(msgFieldBody()), bodyIn))
	if err := e.Modal(modal); err != nil {
		return fmt.Errorf("/tags edit: modal: %w", err)
	}
	return nil
}

// editModalID is the edit modal's custom ID for t: "/tags/edit/<tag id>/<the body's last
// change, Unix microseconds>", so a save over someone else's newer one is refused.
func editModalID(t *entry) string {
	return "/tags/" + subEdit + "/" + strconv.FormatInt(t.id, 10) + "/" + strconv.FormatInt(t.updated.UnixMicro(), 10)
}

// modalEdit sets the body of the tag the edit modal names, unless it changed since the modal
// opened.
func (m *Module) modalEdit(e *handler.ModalEvent) error {
	id, err := strconv.ParseInt(e.Vars["id"], 10, 64)
	if err != nil {
		return fmt.Errorf("edit tag: id %q: %w", e.Vars["id"], err)
	}
	us, err := strconv.ParseInt(e.Vars["since"], 10, 64)
	if err != nil {
		return fmt.Errorf("edit tag: version %q: %w", e.Vars["since"], err)
	}
	a, err := m.actor(e.GuildID(), e.Member())
	if err != nil {
		return fmt.Errorf("edit tag: %w", err)
	}
	p := m.locales.ForInteraction(e.ModalSubmitInteraction)
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	prep, refusal, err := m.PrepareEdit(ctx, a, id, e.Data.Text(inputBody), time.UnixMicro(us))
	return m.finish(ctx, e.CreateMessage, p, prep, refusal, err, "edit tag", func(o Outcome) core.Msg {
		return msgUpdated(core.Quoted(o.Name))
	})
}

// slashDelete answers /tags delete <name>: an alias's name removes the alias, a primary name
// deletes the tag with its aliases.
func (m *Module) slashDelete(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	a, err := m.actor(e.GuildID(), e.Member())
	if err != nil {
		return fmt.Errorf("/tags delete: %w", err)
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	typed := cleanName(data.String(optName))
	t, ok, err := m.find(typed)
	if err != nil {
		return fmt.Errorf("/tags delete: %w", err)
	}
	if !ok {
		if !m.mayManage(&a) {
			return reply(e.CreateMessage, ephemeral(p.Text(msgNotManager())), "refuse /tags delete")
		}
		return reply(e.CreateMessage, ephemeral(p.Text(msgNotFound(core.Quoted(typed)))), "answer /tags delete")
	}
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	if foldKey(typed) != foldKey(t.name) {
		prep, refusal, prepErr := m.PrepareUnalias(ctx, a, t.id, typed)
		return m.finish(ctx, e.CreateMessage, p, prep, refusal, prepErr, "/tags delete", func(o Outcome) core.Msg {
			return msgAliasRemoved(core.Quoted(o.Alias))
		})
	}
	prep, refusal, err := m.PrepareDelete(ctx, a, t.id)
	return m.finish(ctx, e.CreateMessage, p, prep, refusal, err, "/tags delete", func(o Outcome) core.Msg {
		return msgDeleted(core.Quoted(o.Name))
	})
}

// slashAlias answers /tags alias <name> <alias>.
func (m *Module) slashAlias(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	a, err := m.actor(e.GuildID(), e.Member())
	if err != nil {
		return fmt.Errorf("/tags alias: %w", err)
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	t, ok, err := m.find(data.String(optName))
	if err != nil {
		return fmt.Errorf("/tags alias: %w", err)
	}
	if !ok {
		if !m.mayManage(&a) {
			return reply(e.CreateMessage, ephemeral(p.Text(msgNotManager())), "refuse /tags alias")
		}
		return reply(e.CreateMessage, ephemeral(p.Text(msgNotFound(core.Quoted(cleanName(data.String(optName)))))), "answer /tags alias")
	}
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	prep, refusal, err := m.PrepareAlias(ctx, a, t.id, data.String(optAlias))
	return m.finish(ctx, e.CreateMessage, p, prep, refusal, err, "/tags alias", func(o Outcome) core.Msg {
		return msgAliasAdded(core.Quoted(o.Alias), core.Quoted(o.Name))
	})
}

// finish answers a change ephemerally: the refusal, or Run's outcome as done gives it, and
// then reloads the index. Run writes on ctx, bounded with the Prepare's read; the reload has
// its own bound.
func (m *Module) finish(ctx context.Context, send func(discord.MessageCreate, ...rest.RequestOpt) error,
	p *i18n.Printer, prep Prepared, refusal core.Msg, err error, what string, done func(Outcome) core.Msg,
) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if refused(refusal) {
		return reply(send, ephemeral(p.Text(refusal)), what)
	}
	out, refusal, err := prep.Run(ctx)
	switch {
	case err != nil:
		return fmt.Errorf("%s: %w", what, err)
	case refused(refusal):
		return reply(send, ephemeral(p.Text(refusal)), what)
	}
	err = reply(send, ephemeral(p.Text(done(out))), what)
	m.Reload(context.WithoutCancel(ctx))
	return err
}

// find is the tag a typed name belongs to, from the index.
func (m *Module) find(name string) (*entry, bool, error) {
	snap, err := m.snapshot()
	if err != nil {
		return nil, false, err
	}
	t, ok := snap.lookup(cleanName(name))
	return t, ok, nil
}

// slashInfo answers /tags info <name>: its names, owner, uses and dates, from one bounded read.
func (m *Module) slashInfo(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	t, ok, err := m.find(data.String(optName))
	if err != nil {
		return fmt.Errorf("/tags info: %w", err)
	}
	var full stored
	if ok {
		ctx, cancel := db.Bound(e.Ctx)
		defer cancel()
		err = m.read(ctx, func(q db.DBTX) error {
			var readErr error
			full, ok, readErr = getTag(ctx, q, m.guild, t.id)
			return readErr
		})
		if err != nil {
			return fmt.Errorf("/tags info: %w", err)
		}
	}
	if !ok {
		return reply(e.CreateMessage, ephemeral(p.Text(msgNotFound(core.Quoted(cleanName(data.String(optName)))))), "answer /tags info")
	}
	mc := discord.NewMessageCreate().WithEmbeds(infoEmbed(p, &full)).WithEphemeral(true).
		WithAllowedMentions(&discord.AllowedMentions{})
	return reply(e.CreateMessage, mc, "answer /tags info")
}

// infoEmbed is /tags info's embed for t.
func infoEmbed(p *i18n.Printer, t *stored) discord.Embed {
	aliases := p.Text(msgInfoNone())
	if len(t.Aliases) > 0 {
		names := make([]string, len(t.Aliases))
		for i, a := range t.Aliases {
			names[i] = p.Text(msgListName(a))
		}
		aliases = discordfmt.Truncate(strings.Join(names, p.Text(msgListSep())), 1024)
	}
	updated := t.UpdatedAt
	e := discord.NewEmbed().WithTitle(discordfmt.Truncate(t.Name, 256)).WithColor(discordfmt.ColorBlue).
		AddField(p.Text(msgInfoAliases()), aliases, false).
		AddField(p.Text(msgInfoOwner()), "<@"+t.OwnerID.String()+">", true).
		AddField(p.Text(msgInfoUses()), p.Text(msgInfoCount(int(t.Uses))), true).
		AddField(p.Text(msgInfoCreated()), discordfmt.Full(t.CreatedAt), true).
		AddField(p.Text(msgInfoUpdated()), discordfmt.Full(updated), true)
	if t.Review {
		e = e.WithDescription(p.Text(msgInfoReview()))
	}
	return e
}

// slashList answers /tags list: the primary names in order, as many as an embed holds.
func (m *Module) slashList(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	snap, err := m.snapshot()
	if err != nil {
		return fmt.Errorf("/tags list: %w", err)
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	embed := discord.NewEmbed().WithTitle(p.Text(msgListTitle())).WithColor(discordfmt.ColorBlue).
		WithDescription(listText(p, snap.primaries))
	return reply(e.CreateMessage, discord.NewMessageCreate().WithEmbeds(embed).WithEphemeral(true), "answer /tags list")
}

// listText joins names for an embed's description, closing with "and N more" when the rest
// don't fit.
func listText(p *i18n.Printer, names []string) string {
	if len(names) == 0 {
		return p.Text(msgListEmpty())
	}
	sep := p.Text(msgListSep())
	var b strings.Builder
	for i, n := range names {
		item := p.Text(msgListName(n))
		if i > 0 {
			item = sep + item
		}
		more := ""
		if i < len(names)-1 {
			more = sep + p.Text(msgListMore(len(names)-i-1))
		}
		if discordfmt.Units(b.String()+item+more) > maxDescription {
			return b.String() + sep + p.Text(msgListMore(len(names)-i))
		}
		b.WriteString(item)
	}
	return b.String()
}

// slashExport answers /tags export, for managers: every tag as a JSON file of the import shape
// (docs/tags.md), ephemeral; a file over Discord's attachment limit isn't sent, the answer
// says so. It defers: the file may be a few MiB.
func (m *Module) slashExport(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	a, err := m.actor(e.GuildID(), e.Member())
	if err != nil {
		return fmt.Errorf("/tags export: %w", err)
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	if !m.mayManage(&a) {
		return reply(e.CreateMessage, ephemeral(p.Text(msgNotManager())), "refuse /tags export")
	}
	if err = e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /tags export: %w", err)
	}
	var rows []stored
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	if err = m.read(ctx, func(q db.DBTX) error {
		var readErr error
		rows, readErr = allTags(ctx, q, m.guild)
		return readErr
	}); err != nil {
		return fmt.Errorf("/tags export: %w", err)
	}
	body, err := exportJSON(rows)
	if err != nil {
		return fmt.Errorf("/tags export: %w", err)
	}
	content := p.Text(msgExported(len(rows)))
	mu := discord.MessageUpdate{Content: &content, Files: []*discord.File{discord.NewFile("tags.json", "", bytes.NewReader(body))}}
	if len(body) > maxAttachment {
		content = p.Text(msgExportTooBig(core.Size(len(body)), core.Size(maxAttachment)))
		mu.Files = nil
	}
	if _, err := e.UpdateInteractionResponse(mu); err != nil {
		return fmt.Errorf("answer /tags export: %w", err)
	}
	return nil
}

func ephemeral(content string) discord.MessageCreate {
	return discord.NewMessageCreate().WithContent(content).WithEphemeral(true).
		WithAllowedMentions(&discord.AllowedMentions{})
}

// reply sends mc with send (the event's CreateMessage), wrapping a failure with what.
func reply(send func(discord.MessageCreate, ...rest.RequestOpt) error, mc discord.MessageCreate, what string) error {
	if err := send(mc); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}
