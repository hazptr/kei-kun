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
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/reply"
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
	inputName   = "name"
	inputBody   = "body"
	inputRoles  = "roles"
	inputDelete = "delete"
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
// delete, alias and export are under tags.manage (their name autocomplete too) and info and list
// for everyone. /tag, /tags info and /tags list leave out the tags a member may not use.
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
			Caps: map[string]core.CapID{"/" + cmdTag: core.Public},
			Mount: func(r handler.Router) {
				r.SlashCommand("/"+cmdTag, m.slashTag)
				r.Autocomplete("/"+cmdTag, m.autocompleteUsable)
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
			Caps: map[string]core.CapID{
				"/tags/" + subInfo: core.Public, "/tags/" + subList: core.Public,
				"/tags/" + subCreate: CapManage, "/tags/" + subEdit: CapManage, "/tags/" + subDelete: CapManage,
				"/tags/" + subAlias: CapManage, "/tags/" + subExport: CapManage,
			},
			Mount: func(r handler.Router) {
				r.SlashCommand("/tags/"+subCreate, m.slashCreate)
				r.SlashCommand("/tags/"+subEdit, m.slashEdit)
				r.SlashCommand("/tags/"+subDelete, m.slashDelete)
				r.SlashCommand("/tags/"+subAlias, m.slashAlias)
				r.SlashCommand("/tags/"+subInfo, m.slashInfo)
				r.SlashCommand("/tags/"+subList, m.slashList)
				r.SlashCommand("/tags/"+subExport, m.slashExport)
				for _, s := range []string{subEdit, subDelete, subAlias} {
					r.Autocomplete("/tags/"+s, m.autocomplete)
				}
				r.Autocomplete("/tags/"+subInfo, m.autocompleteUsable)
			},
		},
	}
}

// Components implements core.Interactive: the create and edit modals, custom IDs
// "/tags/create" and "/tags/edit/<tag id>/<version>" (editModalID), and the Post here buttons.
func (m *Module) Components(r handler.Router) {
	for _, p := range []*posthere.Poster{m.infoPost, m.tagPost, m.listPost} {
		p.Mount(r)
	}
	r.Modal("/"+subCreate, m.modalCreate)
	r.Modal("/"+subEdit+"/{id}/{since}", m.modalEdit)
}

// ComponentCaps implements core.Interactive: both modals are tags.manage, checked again on
// submit; the Post here buttons are public and check their member.
func (m *Module) ComponentCaps() map[string]core.CapID {
	caps := map[string]core.CapID{"/" + subCreate: CapManage, "/" + subEdit + "/{id}/{since}": CapManage}
	for _, p := range []*posthere.Poster{m.infoPost, m.tagPost, m.listPost} {
		p.Caps(caps)
	}
	return caps
}

// autocomplete offers up to 25 names (primary and aliases) starting with, then containing, the
// typed text, from the index; none before it loads. The management subcommands' (their gate
// checked tags.manage, so every tag).
func (m *Module) autocomplete(e *handler.AutocompleteEvent) error {
	return m.offer(e, nil)
}

// autocompleteUsable is autocomplete over the tags the member may use: /tag's and /tags info's.
func (m *Module) autocompleteUsable(e *handler.AutocompleteEvent) error {
	return m.offer(e, m.interactionUser(e.Member(), e.User()).may)
}

// offer answers an autocomplete with the names of the tags keep accepts (nil: every tag).
func (m *Module) offer(e *handler.AutocompleteEvent, keep func(*entry) bool) error {
	choices := []discord.AutocompleteChoice{}
	if e.Data.Focused().Name == optName {
		for _, n := range m.index.get().match(e.Data.String(optName), maxChoices, keep) {
			choices = append(choices, discord.AutocompleteChoiceString{Name: n, Value: n})
		}
	}
	if err := e.AutocompleteResult(choices); err != nil {
		return fmt.Errorf("tag autocomplete: %w", err)
	}
	return nil
}

// interactionUser is an interaction's member as a tags user: their roles from the interaction
// (rm nil, outside a server: none).
func (m *Module) interactionUser(rm *discord.ResolvedMember, u discord.User) *user {
	if rm == nil {
		return m.userOf(u.ID, nil)
	}
	return m.userOf(rm.User.ID, &rm.Member)
}

// slashTag answers /tag <name>: the tag in the channel when the member may send messages there
// and the channel isn't cooling down (which this answer then starts), else ephemerally with
// Post here, or for a tag with allowed roles under "Posted privately." without it. Either way the
// use is counted. A tag the member may not use answers as an
// unknown name does, and starts no cooldown; one with nothing to send says so privately. The index answers, so it doesn't defer.
func (m *Module) slashTag(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	snap, err := m.snapshot()
	if err != nil {
		return fmt.Errorf("/tag: %w", err)
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	typed := cleanName(data.String(optName))
	t, ok := snap.lookup(typed)
	if !ok || !m.interactionUser(e.Member(), e.User()).may(t) {
		return answer(e.CreateMessage, ephemeral(p.Text(msgNotFound(core.Quoted(typed)))), "answer /tag")
	}
	who := caller{userID: e.User().ID, name: e.User().Username, channelID: e.Channel().ID(), avatar: reply.AvatarURL(e.User(), nil, m.guild)}
	if mem := e.Member(); mem != nil {
		who.name = reply.ShownName(mem.User, &mem.Member)
		who.avatar = reply.AvatarURL(mem.User, &mem.Member, m.guild)
	}
	r := m.renderer.call(t, who)
	if r.empty() {
		return answer(e.CreateMessage, ephemeral(p.Text(msgNothing())), "answer /tag")
	}
	s, now := m.settings.Current(), m.now()
	public := e.Member() != nil && core.CanPostIn(e.Channel(), e.Member().Permissions) && m.cool.Allow(who.channelID, who.channelID, now, s.Cooldown)
	mc := discord.MessageCreate{Content: r.text, Embeds: r.embeds(), AllowedMentions: allowedMentions(r, who)}
	if !public {
		mc = ephemeral(r.text)
		mc.Embeds = r.embeds()
		if len(t.roles) > 0 {
			mc.Content = privately(p, r.text)
		} else {
			mc.Components = m.tagPost.About(t.id).AddTo(nil, e.ApplicationCommandInteraction, len(mc.Embeds))
		}
		mc.AllowedMentions = allowedMentions(r, who)
	}
	mc.Flags = r.flags(mc.Flags)
	if err := e.CreateMessage(mc); err != nil {
		if public {
			m.cool.Release(who.channelID, now, s.Cooldown)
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

// actor is the member who used an interaction, as the cores take them. The host's gate already
// checked tags.manage for the paths that change tags.
func actor(user discord.User) Actor {
	return Actor{ID: user.ID, Via: ViaCommand}
}

// slashCreate answers /tags create [name]: the modal, the name filled in.
func (m *Module) slashCreate(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	nameIn := discord.NewShortTextInput(inputName).WithRequired(true).WithMaxLength(MaxName).
		WithValue(strings.TrimSpace(data.String(optName)))
	bodyIn := discord.NewParagraphTextInput(inputBody).WithRequired(true).WithMaxLength(MaxContent)
	modal := discord.NewModalCreate("/tags/"+subCreate, p.Text(msgModalCreate()),
		append([]discord.LayoutComponent{
			discord.NewLabel(p.Text(msgFieldName()), nameIn), discord.NewLabel(p.Text(msgFieldBody()), bodyIn),
		}, optionInputs(p, Options{})...)...)
	if err := e.Modal(modal); err != nil {
		return fmt.Errorf("/tags create: modal: %w", err)
	}
	return nil
}

// modalCreate creates the tag the create modal names.
func (m *Module) modalCreate(e *handler.ModalEvent) error {
	a := actor(e.User())
	p := m.locales.ForInteraction(e.ModalSubmitInteraction)
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	prep, refusal, err := m.PrepareCreate(ctx, a, e.Data.Text(inputName), Body{Content: e.Data.Text(inputBody)}, modalOptions(e.Data))
	return m.finish(ctx, e.CreateMessage, p, prep, refusal, err, "create tag", func(o Outcome) core.Msg {
		return msgCreated(core.Quoted(o.Name))
	})
}

// slashEdit answers /tags edit <name>: the modal with the current body and options. Without the
// server's roles in the cache it opens none (Roles not loaded): the role select would drop every
// allowed role it can't show. A tag's embed isn't in the modal: a save keeps it, and with one the
// body may be left empty (an embed-only tag).
func (m *Module) slashEdit(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	t, ok, err := m.find(data.String(optName))
	if err != nil {
		return fmt.Errorf("/tags edit: %w", err)
	}
	if !ok {
		return answer(e.CreateMessage, ephemeral(p.Text(msgNotFound(core.Quoted(cleanName(data.String(optName)))))), "answer /tags edit")
	}
	roles, ok := m.cachedRoles(t.roles)
	if !ok {
		return answer(e.CreateMessage, ephemeral(p.Text(msgRolesUnloaded())), "answer /tags edit")
	}
	bodyIn := discord.NewParagraphTextInput(inputBody).WithRequired(t.embed == nil).WithMaxLength(MaxContent).
		WithValue(t.content)
	title := discordfmt.Truncate(p.Text(msgModalEdit(t.name)), 45)
	modal := discord.NewModalCreate(editModalID(t), title,
		append([]discord.LayoutComponent{discord.NewLabel(p.Text(msgFieldBody()), bodyIn)},
			optionInputs(p, Options{AllowedRoles: roles, DeleteCall: t.deleteCall})...)...)
	if err := e.Modal(modal); err != nil {
		return fmt.Errorf("/tags edit: modal: %w", err)
	}
	return nil
}

// optionInputs are a modal's inputs for the options, showing o: the allowed roles (a role
// select, empty reading Everyone) and Delete the call (a checkbox).
func optionInputs(p *i18n.Printer, o Options) []discord.LayoutComponent {
	none := 0
	roles := discord.NewRoleSelectMenu(inputRoles, p.Text(msgFieldRolesEmpty())).SetDefaultValues(o.AllowedRoles...)
	roles.MinValues, roles.MaxValues = &none, MaxAllowedRoles
	return []discord.LayoutComponent{
		discord.NewLabel(p.Text(msgFieldRoles()), roles),
		discord.NewLabel(p.Text(msgFieldDelete()), discord.CheckboxComponent{CustomID: inputDelete, Default: o.DeleteCall}),
	}
}

// cachedRoles are the roles of ids the cache holds: a role select's defaults may name no deleted
// role, so a role deleted in Discord drops out of a tag saved through the edit modal. Only a
// loaded server (the guild and its @everyone role cached) shows a role gone; before that, false.
func (m *Module) cachedRoles(ids []snowflake.ID) ([]snowflake.ID, bool) {
	if len(ids) == 0 {
		return nil, true
	}
	if _, ok := m.caches.Guild(m.guild); !ok {
		return nil, false
	}
	if _, ok := m.caches.Role(m.guild, m.guild); !ok {
		return nil, false
	}
	out := make([]snowflake.ID, 0, len(ids))
	for _, id := range ids {
		if _, ok := m.caches.Role(m.guild, id); ok {
			out = append(out, id)
		}
	}
	return out, true
}

// modalOptions are the options a create or edit modal submitted: no roles and no deletion for
// inputs it lacks.
func modalOptions(d discord.ModalSubmitInteractionData) Options {
	var o Options
	if roles, ok := d.RoleSelectMenu(inputRoles); ok {
		o.AllowedRoles = roles.Values
	}
	if c, ok := d.Component(inputDelete); ok {
		if box, ok := c.(discord.CheckboxComponent); ok {
			o.DeleteCall = box.Value
		}
	}
	return o
}

// editModalID is the edit modal's custom ID for t: "/tags/edit/<tag id>/<the tag's last
// change, Unix microseconds>", so a save over someone else's newer one is refused.
func editModalID(t *entry) string {
	return "/tags/" + subEdit + "/" + strconv.FormatInt(t.id, 10) + "/" + strconv.FormatInt(t.updated.UnixMicro(), 10)
}

// modalEdit sets the body and options of the tag the edit modal names, unless it changed since
// the modal opened; its embed stays.
func (m *Module) modalEdit(e *handler.ModalEvent) error {
	id, err := strconv.ParseInt(e.Vars["id"], 10, 64)
	if err != nil {
		return fmt.Errorf("edit tag: id %q: %w", e.Vars["id"], err)
	}
	us, err := strconv.ParseInt(e.Vars["since"], 10, 64)
	if err != nil {
		return fmt.Errorf("edit tag: version %q: %w", e.Vars["since"], err)
	}
	a := actor(e.User())
	p := m.locales.ForInteraction(e.ModalSubmitInteraction)
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	// The modal has no embed: the save keeps the stored one, which is the one the modal opened
	// with unless the tag changed since, which PrepareEdit refuses.
	cur, refusal, err := m.existing(ctx, id)
	if err != nil || refused(refusal) {
		return m.finish(ctx, e.CreateMessage, p, Prepared{}, refusal, err, "edit tag", nil)
	}
	body := Body{Content: e.Data.Text(inputBody), Embed: cur.Embed}
	prep, refusal, err := m.PrepareEdit(ctx, a, id, body, modalOptions(e.Data), time.UnixMicro(us))
	return m.finish(ctx, e.CreateMessage, p, prep, refusal, err, "edit tag", func(o Outcome) core.Msg {
		return msgUpdated(core.Quoted(o.Name))
	})
}

// slashDelete answers /tags delete <name>: an alias's name removes the alias, a primary name
// deletes the tag with its aliases.
func (m *Module) slashDelete(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	a := actor(e.User())
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	typed := cleanName(data.String(optName))
	t, ok, err := m.find(typed)
	if err != nil {
		return fmt.Errorf("/tags delete: %w", err)
	}
	if !ok {
		return answer(e.CreateMessage, ephemeral(p.Text(msgNotFound(core.Quoted(typed)))), "answer /tags delete")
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
	a := actor(e.User())
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	t, ok, err := m.find(data.String(optName))
	if err != nil {
		return fmt.Errorf("/tags alias: %w", err)
	}
	if !ok {
		return answer(e.CreateMessage, ephemeral(p.Text(msgNotFound(core.Quoted(cleanName(data.String(optName)))))), "answer /tags alias")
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
		return answer(send, ephemeral(p.Text(refusal)), what)
	}
	out, refusal, err := prep.Run(ctx)
	switch {
	case err != nil:
		return fmt.Errorf("%s: %w", what, err)
	case refused(refusal):
		return answer(send, ephemeral(p.Text(refusal)), what)
	}
	err = answer(send, ephemeral(p.Text(done(out))), what)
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

// slashInfo answers /tags info <name>: its names, owner, uses and dates, from one bounded read;
// its options too, but a restricted tag's (its roles) only for holders of tags.manage: only that
// case asks the access check, so an open tag's info never counts a cache miss. A tag the member
// may not use answers as an unknown name does. An open tag's has Post here.
func (m *Module) slashInfo(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	t, ok, err := m.find(data.String(optName))
	if err != nil {
		return fmt.Errorf("/tags info: %w", err)
	}
	u := m.interactionUser(e.Member(), e.User())
	ok = ok && u.may(t)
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
		return answer(e.CreateMessage, ephemeral(p.Text(msgNotFound(core.Quoted(cleanName(data.String(optName)))))), "answer /tags info")
	}
	options := len(full.AllowedRoles) == 0 || u.manager()
	mc := discord.NewMessageCreate().WithEmbeds(infoEmbed(p, &full, options)).WithEphemeral(true).
		WithAllowedMentions(&discord.AllowedMentions{})
	if len(full.AllowedRoles) == 0 {
		mc.Components = m.infoPost.About(t.id).AddTo(nil, e.ApplicationCommandInteraction, len(mc.Embeds))
	}
	return answer(e.CreateMessage, mc, "answer /tags info")
}

// infoEmbed is /tags info's embed for t, with its options when options.
func infoEmbed(p *i18n.Printer, t *stored, options bool) discord.Embed {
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
	if options {
		roles := p.Text(msgInfoEveryone())
		if len(t.AllowedRoles) > 0 {
			mentions := make([]string, len(t.AllowedRoles))
			for i, r := range t.AllowedRoles {
				mentions[i] = "<@&" + r.String() + ">"
			}
			roles = discordfmt.Truncate(strings.Join(mentions, p.Text(msgListSep())), 1024)
		}
		deletes := p.Text(msgInfoOff())
		if t.DeleteCall {
			deletes = p.Text(msgInfoOn())
		}
		e = e.AddField(p.Text(msgInfoRoles()), roles, false).AddField(p.Text(msgInfoDelete()), deletes, true)
	}
	if t.Review {
		e = e.WithDescription(p.Text(msgInfoReview()))
	}
	return e
}

// slashList answers /tags list: the primary names in order, as many as an embed holds, of the
// tags the member may use; holders of tags.manage get every tag, the restricted ones marked. Post
// here is there when a tag is everyone's, and posts only those (openList).
func (m *Module) slashList(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	snap, err := m.snapshot()
	if err != nil {
		return fmt.Errorf("/tags list: %w", err)
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	u := m.interactionUser(e.Member(), e.User())
	items := make([]string, 0, len(snap.primaries))
	for _, t := range snap.primaries {
		switch {
		case len(t.roles) > 0 && u.manager():
			items = append(items, p.Text(msgListRestricted(t.name)))
		case u.may(t):
			items = append(items, p.Text(msgListName(t.name)))
		}
	}
	mc := discord.NewMessageCreate().WithEmbeds(listEmbed(p, items)).WithEphemeral(true)
	if len(openNames(p, snap)) > 0 {
		mc.Components = m.listPost.AddTo(nil, e.ApplicationCommandInteraction, len(mc.Embeds))
	}
	return answer(e.CreateMessage, mc, "answer /tags list")
}

// checkPost is posthere's Check of an answer about the tag id: posted only while the tag is there and
// everyone may use it.
func (m *Module) checkPost(id int64) error {
	snap, err := m.snapshot()
	if err != nil {
		return err
	}
	switch t, ok := snap.tag(id); {
	case !ok:
		return posthere.ErrExpired
	case len(t.roles) > 0:
		return posthere.ErrNotAllowed
	}
	return nil
}

// openList is the list /tags list's Post here posts: the tags everyone may use as they are now,
// whoever presses, in the server's language.
func (m *Module) openList(context.Context) (discord.MessageCreate, error) {
	snap, err := m.snapshot()
	if err != nil {
		return discord.MessageCreate{}, err
	}
	p := m.locales.ForServer()
	return discord.NewMessageCreate().WithEmbeds(listEmbed(p, openNames(p, snap))), nil
}

// openNames are snap's tags without allowed roles, as the list prints them.
func openNames(p *i18n.Printer, snap *snapshot) []string {
	var items []string
	for _, t := range snap.primaries {
		if len(t.roles) == 0 {
			items = append(items, p.Text(msgListName(t.name)))
		}
	}
	return items
}

// listEmbed is /tags list's embed over items.
func listEmbed(p *i18n.Printer, items []string) discord.Embed {
	return discord.NewEmbed().WithTitle(p.Text(msgListTitle())).WithColor(discordfmt.ColorBlue).
		WithDescription(listText(p, items))
}

// postCooldown puts posted tags under the tags' cooldown, by channel (posthere.Cooldown).
type postCooldown struct{ m *Module }

// Take implements posthere.Cooldown.
func (c postCooldown) Take(ch snowflake.ID, now time.Time) (release func(), until time.Time) {
	d := c.m.settings.Current().Cooldown
	if !c.m.cool.Allow(ch, ch, now, d) {
		if until = c.m.cool.Until(ch, ch); !until.After(now) {
			until = now.Add(d) // full of other channels' cooldowns
		}
		return nil, until
	}
	return func() { c.m.cool.Release(ch, now, d) }, now.Add(d)
}

// listText joins items (each a name as printed) for an embed's description, closing with "and N
// more" when the rest don't fit.
func listText(p *i18n.Printer, items []string) string {
	if len(items) == 0 {
		return p.Text(msgListEmpty())
	}
	sep := p.Text(msgListSep())
	var b strings.Builder
	for i, item := range items {
		if i > 0 {
			item = sep + item
		}
		more := ""
		if i < len(items)-1 {
			more = sep + p.Text(msgListMore(len(items)-i-1))
		}
		if discordfmt.Units(b.String()+item+more) > maxDescription {
			return b.String() + sep + p.Text(msgListMore(len(items)-i))
		}
		b.WriteString(item)
	}
	return b.String()
}

// slashExport answers /tags export: every tag as a JSON file of the import shape
// (docs/tags.md), ephemeral; a file over Discord's attachment limit isn't sent, the answer
// says so. It defers: the file may be a few MiB.
func (m *Module) slashExport(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /tags export: %w", err)
	}
	body, n, err := m.export(e.Ctx)
	if err != nil {
		return fmt.Errorf("/tags export: %w", err)
	}
	content := p.Text(msgExported(n))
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

// answer sends mc with send (the event's CreateMessage), wrapping a failure with what.
func answer(send func(discord.MessageCreate, ...rest.RequestOpt) error, mc discord.MessageCreate, what string) error {
	if err := send(mc); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}
