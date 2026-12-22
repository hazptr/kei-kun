package emoji

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// Command, option, message command and input names: also the interaction paths and data keys.
const (
	cmdEmoji  = "emoji"
	subAdd    = "add"
	subUpload = "upload"
	sub7TV    = "7tv"
	optEmote  = "emote"
	optEmoji  = "emoji"
	optName   = "name"
	optFile   = "file"
	// CmdAddEmoji is the message command's English name, its path ("/Add emoji") and gate key.
	CmdAddEmoji = "Add emoji"

	inputName = "name"
	inputPick = "pick"

	// maxChoices is how many choices an autocomplete offers (Discord's limit), and the 7TV
	// search page the command reads.
	maxChoices = 25
	// maxChoiceName is the longest choice name Discord takes.
	maxChoiceName = 100
)

// Commands implements core.Commander: /emoji (add, upload, 7tv) under emoji.add and
// /emoji-manage (rename, delete) under emoji.manage.
func (m *Module) Commands() []core.Command {
	desc := func(msg core.Msg) (string, map[discord.Locale]string) {
		return msg.English(), m.locales.Descriptions(msg)
	}
	str := func(name string, msg core.Msg, required bool, maxLen int) discord.ApplicationCommandOptionString {
		d, dl := desc(msg)
		return discord.ApplicationCommandOptionString{
			Name: name, Description: d, DescriptionLocalizations: dl, Required: required, MaxLength: &maxLen,
		}
	}
	sub := func(name string, msg core.Msg, opts ...discord.ApplicationCommandOption) discord.ApplicationCommandOptionSubCommand {
		d, dl := desc(msg)
		return discord.ApplicationCommandOptionSubCommand{Name: name, Description: d, DescriptionLocalizations: dl, Options: opts}
	}
	cd, cdl := desc(msgCmdEmoji())
	fd, fdl := desc(msgOptFile())
	emote := str(optEmote, msgOptEmote(), true, MaxQuery)
	emote.Autocomplete = true
	return []core.Command{{
		Create: discord.SlashCommandCreate{
			Name: cmdEmoji, Description: cd, DescriptionLocalizations: cdl,
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
			Options: []discord.ApplicationCommandOption{
				sub(subAdd, msgSubAdd(), str(optEmoji, msgOptEmoji(), true, MaxText), str(optName, msgOptName(), false, maxName)),
				sub(subUpload, msgSubUpload(),
					discord.ApplicationCommandOptionAttachment{Name: optFile, Description: fd, DescriptionLocalizations: fdl, Required: true},
					str(optName, msgOptUploadName(), true, maxName)),
				sub(sub7TV, msgSub7tv(), emote, str(optName, msgOpt7tvName(), false, maxName)),
			},
		},
		Timeout: timeout,
		Caps: map[string]core.CapID{
			"/emoji/" + subAdd: CapAdd, "/emoji/" + subUpload: CapAdd, "/emoji/" + sub7TV: CapAdd,
		},
		Mount: func(r handler.Router) {
			r.SlashCommand("/emoji/"+subAdd, m.slashAdd)
			r.SlashCommand("/emoji/"+subUpload, m.slashUpload)
			r.SlashCommand("/emoji/"+sub7TV, m.slash7TV)
			r.Autocomplete("/emoji/"+sub7TV, m.autocomplete7TV)
		},
	}, m.manageCommand()}
}

// MessageCommands implements core.MessageCommander: Add emoji, under emoji.add.
func (m *Module) MessageCommands() []core.MessageCommand {
	return []core.MessageCommand{{
		Create: discord.MessageCommandCreate{
			Name: CmdAddEmoji, NameLocalizations: m.locales.Descriptions(msgCmdAddEmoji()),
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
		},
		Timeout: timeout,
		Handle:  m.messageAdd,
		Cap:     CapAdd,
	}}
}

// Components implements core.Interactive: Add emoji's modals, one emoji
// ("/emoji/steal/<a|s>/<id>", its name editable) and several ("/emoji/pick", a multi-select),
// /emoji 7tv's Add button ("/emoji/add/7tv/<id>/<name>") and /emoji-manage delete's Delete
// button ("/emoji/manage/delete/<id>"). Everything rides in the custom IDs and values, so a
// modal or button survives a restart.
func (m *Module) Components(r handler.Router) {
	r.Modal("/steal/{kind}/{id}", m.modalOne)
	r.Modal("/pick", m.modalPick)
	r.ButtonComponent(addButtonPattern, m.button7TV)
	r.ButtonComponent(deleteButtonPattern, m.buttonDelete)
}

// addButtonPattern is the Add button's custom ID pattern under the module.
const addButtonPattern = "/add/7tv/{id}/{name}"

// ComponentCaps implements core.Interactive: the modals and the Add button are emoji.add, the
// Delete button emoji.manage, each checked again on submit and press.
func (*Module) ComponentCaps() map[string]core.CapID {
	return map[string]core.CapID{
		"/steal/{kind}/{id}": CapAdd, "/pick": CapAdd, addButtonPattern: CapAdd, deleteButtonPattern: CapManage,
	}
}

// item is one add of a batch: its input and the name given ("" for the default).
type item struct {
	in   Input
	name string
}

// actorOf is the interaction's user as an actor through a command.
func actorOf(u discord.User) Actor { return Actor{ID: u.ID, Name: u.Username, Via: ViaCommand} }

// slashAdd answers /emoji add: the text parsed before anything (a refusal answers at once),
// then deferred and added one by one.
func (m *Module) slashAdd(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	if err := m.guildOf(e.GuildID()); err != nil {
		return err
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	cands, refusal := Parse(data.String(optEmoji))
	name, named := data.OptString(optName)
	if refusal.ID == "" && named && len(cands) > 1 {
		refusal = msgNameWithMany()
	}
	if refusal.ID != "" {
		return answer(e.CreateMessage, ephemeral(p.Text(refusal)), "answer /emoji add")
	}
	items := make([]item, len(cands))
	for i, c := range cands {
		items[i] = item{in: Input{Candidate: c}, name: name}
	}
	return m.deferAndAdd(e.Ctx, e.DeferCreateMessage, e.UpdateInteractionResponse, actorOf(e.User()), items, p, "/emoji add")
}

// slashUpload answers /emoji upload: a file over 256 KiB by its resolved size is refused before
// the defer and any download.
func (m *Module) slashUpload(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	if err := m.guildOf(e.GuildID()); err != nil {
		return err
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	att := data.Attachment(optFile)
	if att.Size > maxImage {
		return answer(e.CreateMessage, ephemeral(p.Text(msgTooLarge())), "answer /emoji upload")
	}
	in := Input{
		Candidate: Candidate{Kind: KindAttachment},
		Upload:    Upload{URL: att.URL, Size: att.Size, Filename: att.Filename},
	}
	return m.deferAndAdd(e.Ctx, e.DeferCreateMessage, e.UpdateInteractionResponse, actorOf(e.User()),
		[]item{{in: in, name: data.String(optName)}}, p, "/emoji upload")
}

// messageAdd answers Add emoji: the custom emoji in the message and its forwarded snapshots,
// none (a refusal), one (a modal with its name) or several (a modal with a multi-select). The
// modal is the first response, so nothing before it may be slow.
func (m *Module) messageAdd(data discord.MessageCommandInteractionData, e *handler.CommandEvent) error {
	if err := m.guildOf(e.GuildID()); err != nil {
		return err
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	msg := data.TargetMessage()
	contents := []string{msg.Content}
	for i := range msg.MessageSnapshots {
		contents = append(contents, msg.MessageSnapshots[i].Message.Content)
	}
	cands := MessageEmoji(contents...)
	if len(cands) == 0 {
		return answer(e.CreateMessage, ephemeral(p.Text(msgNoCustomEmoji())), "answer Add emoji")
	}
	if err := e.Modal(pickModal(cands, p)); err != nil {
		return fmt.Errorf("open Add emoji modal: %w", err)
	}
	return nil
}

// pickModal is Add emoji's modal for cands: one emoji's name to edit, or a multi-select of up to
// maxAdd. Options carry no emoji object: Discord refuses emoji the bot can't use.
func pickModal(cands []Candidate, p *i18n.Printer) discord.ModalCreate {
	title := p.Text(msgModalTitle())
	if len(cands) == 1 {
		c := cands[0]
		in := discord.NewShortTextInput(inputName).WithRequired(true).WithMinLength(minName).WithMaxLength(maxName).
			WithValue(c.Name)
		return discord.NewModalCreate("/emoji/steal/"+animFlag(c.Animated)+"/"+c.ID.String(), title,
			discord.NewLabel(p.Text(msgFieldName()), in))
	}
	opts := make([]discord.StringSelectMenuOption, len(cands))
	for i, c := range cands {
		opts[i] = discord.NewStringSelectMenuOption(c.Name, PickValue(c))
		if c.Animated {
			opts[i] = opts[i].WithDescription(p.Text(msgPickAnimated()))
		}
	}
	one := 1
	sel := discord.StringSelectMenuComponent{
		CustomID: inputPick, MinValues: &one, MaxValues: min(len(cands), maxAdd), Options: opts, Required: true,
	}
	return discord.NewModalCreate("/emoji/pick", title, discord.NewLabel(p.Text(msgFieldPick()), sel))
}

// modalOne adds the one emoji of Add emoji's modal under the name typed. The custom ID is
// parsed as untrusted input; the a|s flag only picks renditions.
func (m *Module) modalOne(e *handler.ModalEvent) error {
	if err := m.guildOf(e.GuildID()); err != nil {
		return err
	}
	p := m.locales.ForInteraction(e.ModalSubmitInteraction)
	c, ok := discordCandidate(e.Vars["kind"], e.Vars["id"], "")
	if !ok {
		return answer(e.CreateMessage, ephemeral(p.Text(msgNoInput())), "answer Add emoji")
	}
	name := strings.TrimSpace(e.Data.Text(inputName))
	return m.deferAndAdd(e.Ctx, e.DeferCreateMessage, e.UpdateInteractionResponse, actorOf(e.User()),
		[]item{{in: Input{Candidate: c}, name: name}}, p, "Add emoji")
}

// modalPick adds the emoji picked in Add emoji's multi-select under their own names. Every value
// is parsed as untrusted input; more than maxAdd is refused.
func (m *Module) modalPick(e *handler.ModalEvent) error {
	if err := m.guildOf(e.GuildID()); err != nil {
		return err
	}
	p := m.locales.ForInteraction(e.ModalSubmitInteraction)
	values := e.Data.StringValues(inputPick)
	if len(values) > maxAdd {
		return answer(e.CreateMessage, ephemeral(p.Text(msgTooMany(maxAdd))), "answer Add emoji")
	}
	var items []item
	seen := map[snowflake.ID]bool{}
	for _, v := range values {
		c, ok := ParsePick(v)
		if !ok {
			return answer(e.CreateMessage, ephemeral(p.Text(msgNoInput())), "answer Add emoji")
		}
		if !seen[c.ID] {
			seen[c.ID] = true
			items = append(items, item{in: Input{Candidate: c}})
		}
	}
	if len(items) == 0 {
		return answer(e.CreateMessage, ephemeral(p.Text(msgNoInput())), "answer Add emoji")
	}
	return m.deferAndAdd(e.Ctx, e.DeferCreateMessage, e.UpdateInteractionResponse, actorOf(e.User()), items, p, "Add emoji")
}

// deferAndAdd defers the answer before any download, adds items one after another and edits
// the answer to one line each.
func (m *Module) deferAndAdd(ctx context.Context, deferCreate func(bool, ...rest.RequestOpt) error,
	edit func(discord.MessageUpdate, ...rest.RequestOpt) (*discord.Message, error),
	a Actor, items []item, p *i18n.Printer, what string,
) error {
	if err := deferCreate(true); err != nil {
		return fmt.Errorf("defer %s: %w", what, err)
	}
	content := m.addAll(ctx, a, items, p)
	mu := discord.MessageUpdate{Content: &content, AllowedMentions: &discord.AllowedMentions{}}
	if _, err := edit(mu); err != nil {
		return fmt.Errorf("answer %s: %w", what, err)
	}
	return nil
}

// addAll runs items one after another, each its own admission, Prepare and Run, and returns
// the answer: the one result, or one line per item. The next add starts only with at least
// addWorst of ctx left; a backoff stops the batch. Neither the rest of a cut batch nor an
// add that failed inside is retried.
func (m *Module) addAll(ctx context.Context, a Actor, items []item, p *i18n.Printer) string {
	lines := make([]string, len(items))
	stopped := core.Msg{}
	for i := range items {
		it := &items[i]
		var res core.Msg
		switch {
		case stopped.ID != "":
			res = stopped
		case !timeLeft(ctx, m.now()):
			res = msgOutOfTime()
		default:
			r, refusal := m.addOne(ctx, a, *it)
			res = r
			if refusal.Kind == Paused {
				stopped = msgNotAdded()
			}
		}
		if len(items) > 1 {
			res = msgLine(discordfmt.EscapeInline(lineName(*it)), res)
		}
		lines[i] = p.Text(res)
	}
	return strings.Join(lines, "\n")
}

// addOne is one add through the core: its result as a message, and the refusal for the batch.
func (m *Module) addOne(ctx context.Context, a Actor, it item) (core.Msg, Refusal) {
	prep, refusal, err := m.Prepare(ctx, a, it.in, it.name)
	if err == nil && refusal.Kind == 0 {
		var res Result
		res, refusal, err = prep.Run(ctx)
		if err == nil && refusal.Kind == 0 {
			return msgAdded(mention(res.Emoji)), refusal
		}
	}
	if err != nil {
		m.log.ErrorContext(ctx, "add emoji", slog.Any("err", err))
		return msgNotAdded(), Refusal{Kind: Unavailable}
	}
	return refusal.Msg, refusal
}

// lineName is an item's name in its answer line: the name given, else the default.
func lineName(it item) string {
	if it.name != "" {
		return it.name
	}
	if n := CleanName(it.in.Name); n != "" {
		return n
	}
	if it.in.Ref != "" {
		return it.in.Ref
	}
	return it.in.ID.String()
}

// timeLeft reports whether ctx has room for one more add at its worst.
func timeLeft(ctx context.Context, now time.Time) bool {
	deadline, ok := ctx.Deadline()
	return ctx.Err() == nil && (!ok || deadline.Sub(now) >= addWorst)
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

// slash7TV answers /emoji 7tv: Off. while 7TV is switched off and a bad name at once, else
// deferred, the emote read (a value that isn't a choice searched first, its first result
// taken) and answered with a preview and the Add button.
func (m *Module) slash7TV(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	if err := m.guildOf(e.GuildID()); err != nil {
		return err
	}
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	name := strings.TrimSpace(data.String(optName))
	switch set := m.set.Current(); {
	case !set.SevenTV:
		return answer(e.CreateMessage, ephemeral(p.Text(msgOff())), "answer /emoji 7tv")
	case name != "" && !ValidName(name):
		return answer(e.CreateMessage, ephemeral(p.Text(msgNameInvalid())), "answer /emoji 7tv")
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /emoji 7tv: %w", err)
	}
	mu := m.preview7TV(e.Ctx, data.String(optEmote), name, p)
	if _, err := e.UpdateInteractionResponse(mu); err != nil {
		return fmt.Errorf("answer /emoji 7tv: %w", err)
	}
	return nil
}

// offChoice is the value of autocomplete's Off. choice; never searched.
const offChoice = "7tv:off"

// preview7TV is /emoji 7tv's answer for value (a choice's 7tv:<id>, an ID, a 7TV link, else
// search text): the emote read as an add reads it, its name and the rendition an add would take
// (by the listed sizes; nothing is downloaded) with the Add button, or the refusal.
func (m *Module) preview7TV(ctx context.Context, value, name string, p *i18n.Printer) discord.MessageUpdate {
	text := func(msg core.Msg) discord.MessageUpdate {
		s := p.Text(msg)
		return discord.MessageUpdate{Content: &s, AllowedMentions: &discord.AllowedMentions{}}
	}
	if value == offChoice {
		// The Off. choice, picked while 7TV was off: nothing to search.
		return text(msgOff())
	}
	id, ok := ParseSevenTV(strings.TrimSpace(value))
	if c, link := linkCandidate(strings.TrimSpace(value)); !ok && link && c.Kind == Kind7TV {
		id, ok = c.Ref, true
	}
	if !ok {
		if foldQuery(value) == "" {
			// Whitespace only: nothing to search (an empty autocomplete offers the hot list, but a
			// submitted blank isn't a pick from it).
			return text(msgNoResults())
		}
		sctx, cancel := context.WithTimeout(ctx, apiTimeout)
		res, err := m.seven.search(sctx, value, sortTopAllTime, 1, maxChoices)
		cancel()
		switch {
		case err != nil:
			return text(searchRefusal(err))
		case len(res.Items) == 0:
			return text(msgNoResults())
		}
		id = res.Items[0].ID
	}
	em, ref := m.sevenTVEmote(ctx, id)
	if ref.Kind != 0 {
		return text(ref.Msg)
	}
	if name == "" {
		name = CleanName(em.DefaultName)
	}
	if !ValidName(name) {
		return text(msgNameInvalid())
	}
	r, ok := chosen(sevenTVRenditions(&em))
	if !ok {
		return text(msgTooLarge())
	}
	slot := msgSlotStatic()
	if em.Flags.Animated {
		slot = msgSlotAnimated()
	}
	embed := discord.Embed{
		Title: discordfmt.EscapeInline(name),
		URL:   "https://7tv.app/emotes/" + em.ID,
		Image: &discord.EmbedResource{URL: r.URL},
		Fields: []discord.EmbedField{
			{Name: p.Text(msgFieldSize()), Value: p.Text(msgSizeValue(r.Px, kib(r.Size)))},
			{Name: p.Text(msgFieldSlot()), Value: p.Text(slot)},
		},
	}
	empty := ""
	return discord.MessageUpdate{
		Content: &empty, Embeds: &[]discord.Embed{embed}, AllowedMentions: &discord.AllowedMentions{},
		Components: &[]discord.LayoutComponent{discord.NewActionRow(
			discord.NewPrimaryButton(p.Text(msgButtonAdd()), addButtonID(em.ID, name)),
		)},
	}
}

// addButtonID is the Add button's custom ID: "/emoji/add/7tv/<id>/<name>", at most 74
// characters (a 26-character ID, a 32-character name), within Discord's 100.
func addButtonID(id, name string) string { return "/emoji/add/7tv/" + id + "/" + name }

// chosen is the rendition an add takes first: the largest listed at most 256 KiB.
func chosen(rs []emoteFile) (emoteFile, bool) {
	for _, r := range rs {
		if r.Size <= maxImage {
			return r, true
		}
	}
	return emoteFile{}, false
}

// kib is n bytes in KiB, rounded up.
func kib(n int) int { return (n + 1023) / 1024 }

// searchRefusal is a failed search's answer: busy while the budget's reserve holds it, else
// 7TV unavailable.
func searchRefusal(err error) core.Msg {
	if errors.Is(err, errSearchPaused) {
		return msgSearchBusy()
	}
	return msgSeventvUnavailable()
}

// autocomplete7TV offers 7TV's results for the typed text within autocompleteBudget, from the
// search cache when it holds them, and with nothing typed the hot list of DefaultPeriod: up to
// 25 choices "name · animated" valued "7tv:<id>". None
// when the search fails, pauses or runs out of time; one choice Off. while 7TV is switched off.
func (m *Module) autocomplete7TV(e *handler.AutocompleteEvent) error {
	choices := []discord.AutocompleteChoice{}
	p := m.locales.ForInteraction(e.AutocompleteInteraction)
	switch set := m.set.Current(); {
	case m.guildOf(e.GuildID()) != nil, e.Data.Focused().Name != optEmote:
	case !set.SevenTV:
		choices = append(choices, discord.AutocompleteChoiceString{Name: p.Text(msgOff()), Value: offChoice})
	default:
		ctx, cancel := context.WithTimeout(e.Ctx, autocompleteBudget)
		typed := e.Data.String(optEmote)
		res, err := m.seven.search(ctx, typed, searchSort(typed, DefaultPeriod), 1, maxChoices)
		cancel()
		if err != nil {
			m.log.DebugContext(e.Ctx, "7tv autocomplete", slog.Any("err", err))
		}
		for _, it := range res.Items[:min(len(res.Items), maxChoices)] {
			choices = append(choices, choiceOf(it, p))
		}
	}
	if err := e.AutocompleteResult(choices); err != nil {
		return fmt.Errorf("/emoji 7tv autocomplete: answer: %w", err)
	}
	return nil
}

// choiceOf is a result as a choice: its name, "· animated" for an animated one, at most 100
// characters; valued "7tv:<id>".
func choiceOf(it searchItem, p *i18n.Printer) discord.AutocompleteChoice {
	name := discordfmt.Plain(it.Name)
	if it.Animated {
		name = p.Text(msgChoiceAnimated(name))
	}
	if r := []rune(name); len(r) > maxChoiceName {
		name = string(r[:maxChoiceName-1]) + "…"
	}
	if strings.TrimSpace(name) == "" {
		name = it.ID
	}
	return discord.AutocompleteChoiceString{Name: name, Value: SevenTVValue(it.ID)}
}

// button7TV answers /emoji 7tv's Add: a deferred update before anything else, then the add
// through the core with the custom ID's ID and name parsed as untrusted input (the emote read
// again, the slot from the bytes), and the message edited to the result.
func (m *Module) button7TV(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	if err := m.guildOf(e.GuildID()); err != nil {
		return err
	}
	if err := e.DeferUpdateMessage(); err != nil {
		return fmt.Errorf("defer Add: %w", err)
	}
	p := m.locales.ForInteraction(e.ComponentInteraction)
	id, ok := ParseSevenTV(e.Vars["id"])
	name := e.Vars["name"]
	var content string
	if !ok || !ValidName(name) {
		content = p.Text(msgNoInput())
	} else {
		it := item{in: Input{Candidate: Candidate{Kind: Kind7TV, Ref: id}}, name: name}
		content = m.addAll(e.Ctx, actorOf(e.User()), []item{it}, p)
	}
	mu := discord.MessageUpdate{
		Content: &content, Embeds: &[]discord.Embed{}, Components: &[]discord.LayoutComponent{},
		AllowedMentions: &discord.AllowedMentions{},
	}
	if _, err := e.UpdateInteractionResponse(mu); err != nil {
		return fmt.Errorf("answer Add: %w", err)
	}
	return nil
}
