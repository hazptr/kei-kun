package filing

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// What a member sees. Every message is one view, and each step replaces the last whole.

const (
	// maxShown is how much of the answers the message before sending shows; the whole is attached when they are longer.
	// With a title and the embed after it at their longest (maxDescription) it stays within Discord's 6000 characters
	// for a message's embeds.
	maxShown      = 1000
	maxEmbedTitle = 256
	// rowButtons is Discord's buttons in a row.
	rowButtons = 5
	bodyFile   = "issue.md"
	// maxDescription is an embed's description at most, in UTF-16 units: Discord's limit.
	maxDescription = 4096
	// maxShownTitle cuts a title in a list, maxShownTyped what the member typed for the extension.
	maxShownTitle = 100
	maxShownTyped = 100
	// maxButton is a button's text, maxCustomID a component's ID at most: Discord's limits.
	maxButton   = 80
	maxCustomID = 100
)

type view struct {
	text   string
	embeds []discord.Embed
	rows   []discord.LayoutComponent
	files  []*discord.File
}

func text(pr *i18n.Printer, msg core.Msg) view { return view{text: pr.Text(msg)} }

// create is v as a new message only the member sees.
func (v *view) create() discord.MessageCreate {
	return discord.MessageCreate{
		Content: v.text, Embeds: v.embeds, Components: v.rows, Files: v.files, Flags: discord.MessageFlagEphemeral,
		AllowedMentions: &discord.AllowedMentions{},
	}
}

// update is v in place of the message before, nothing of which stays.
func (v *view) update() discord.MessageUpdate {
	rows, embeds := v.rows, v.embeds
	if rows == nil {
		rows = []discord.LayoutComponent{}
	}
	if embeds == nil {
		embeds = []discord.Embed{}
	}
	return discord.MessageUpdate{
		Content: &v.text, Embeds: &embeds, Components: &rows, Attachments: &[]discord.AttachmentUpdate{}, Files: v.files,
		AllowedMentions: &discord.AllowedMentions{},
	}
}

// The custom IDs, below the module's own prefix. Those of a draft are on messages only their member sees, for 48 hours
// at most.
const (
	idPrefix     = "/github"
	pathStart    = "/filing/start" // on public messages: it stays
	pathPick     = "/filing/pick"
	pathPicked   = "/filing/choose/"
	pathPage     = "/filing/page/"
	pathOpen     = "/filing/open/"
	pathCard     = "/filing/card/"
	pathThis     = "/filing/this/"
	pathNext     = "/filing/next/"
	pathPass     = "/filing/pass/" // no longer shown
	pathDrop     = "/filing/drop/" // no longer shown
	pathSend     = "/filing/send/"
	pathAnew     = "/filing/anew/"
	noDraft      = "new"
	noForm       = "any"
	varDraft     = "draft"
	varRef       = "ref"
	varPage      = "page"
	varNumber    = "number"
	varHash      = "hash"
	varExtension = "extension"
)

// withExtension is the custom ID id with the command's extension ext behind it, where both fit.
func withExtension(id, ext string) string {
	if long := id + "/" + url.PathEscape(ext); ext != "" && len(long) <= maxCustomID {
		return long
	}
	return id
}

func pageID(id, ref string, n int) string {
	return idPrefix + pathPage + id + "/" + ref + "/" + strconv.Itoa(n)
}

// buttonRows lays buttons out in rows.
func buttonRows(buttons ...discord.ActionRowSubComponent) []discord.LayoutComponent {
	var rows []discord.LayoutComponent
	for row := range slices.Chunk(buttons, rowButtons) {
		rows = append(rows, discord.NewActionRow(row...))
	}
	return rows
}

func issueLink(repo string, number int) string {
	return "[" + discordfmt.Escape(repo) + "#" + strconv.Itoa(number) + "](" + ghhttp.IssueURL(repo, number) + ")"
}

// filingName is how the issue's text names the filing.
func filingName(number int64) string { return "F-" + strconv.FormatInt(number, 10) }

// pickView asks for the form. ext is the extension named with the command, "" none.
func pickView(pr *i18n.Printer, all []offer, ext string) view {
	v := text(pr, msgPickForm())
	for some := range slices.Chunk(all, 25) {
		options := make([]discord.StringSelectMenuOption, len(some))
		for i := range some {
			options[i] = discord.NewStringSelectMenuOption(discordfmt.Cut(discordfmt.Plain(some[i].name), maxHint, asIs), some[i].ref).
				WithDescription(discordfmt.Cut(some[i].target.name, maxHint, asIs))
		}
		id := withExtension(idPrefix+pathPick+"/"+strconv.Itoa(len(v.rows)+1), ext)
		v.rows = append(v.rows, discord.NewActionRow(discord.NewStringSelectMenu(id, pr.Text(msgPickOne()), options...)))
	}
	return v
}

// anewButton deletes the draft and starts what l says; none without.
func anewButton(pr *i18n.Printer, l lead) []discord.ActionRowSubComponent {
	if l.restart == "" {
		return nil
	}
	return []discord.ActionRowSubComponent{discord.NewSecondaryButton(pr.Text(msgButtonAnew()), l.restart)}
}

// unsentView is a draft that can't be sent as it is: what about it, after l's line on a draft that was left, and the
// button next that goes on.
func unsentView(pr *i18n.Printer, what core.Msg, l lead, next discord.ButtonComponent) view {
	v := text(pr, what)
	if l.restart != "" {
		v.text = pr.Text(l.line) + "\n" + v.text
	}
	v.rows = buttonRows(append([]discord.ActionRowSubComponent{next}, anewButton(pr, l)...)...)
	return v
}

// longView is a draft that is too long, as what says.
func longView(pr *i18n.Printer, d *draft, what core.Msg, l lead) view {
	return unsentView(pr, what, l, discord.NewSuccessButton(pr.Text(msgButtonChange()), idPrefix+pathCard+d.id))
}

// pagesView is a draft with pages left to fill in.
func pagesView(pr *i18n.Printer, sh *sheet, d *draft, steps []step, l lead) view {
	next, done := -1, []discord.ActionRowSubComponent(nil)
	for i, st := range steps {
		if st.done() {
			done = append(done, discord.NewSecondaryButton(pr.Text(msgButtonPage(i+1)), openID(d, i)))
		} else if next < 0 {
			next = i
		}
	}
	what, button := msgPagesLeft(len(done), len(steps)), msgButtonNext()
	if st := steps[next]; st.answered {
		what, button = msgPagesMissing(discordfmt.Inline(sh.asked(pr, &sh.pages[next][st.missing]))), msgButtonFill()
	}
	v := unsentView(pr, what, l, discord.NewSuccessButton(pr.Text(button), openID(d, next)))
	v.rows = append(v.rows, buttonRows(done...)...)
	return v
}

// partsView asks which page of a draft to change, each by its first question.
func partsView(pr *i18n.Printer, sh *sheet, d *draft) view {
	v := text(pr, msgPickPart())
	parts := make([]discord.ActionRowSubComponent, len(sh.pages))
	for i, page := range sh.pages {
		n := slices.IndexFunc(page, func(p issueform.Part) bool { return p.Kind != issueform.Show })
		label := pr.Text(msgButtonPart(i+1, discordfmt.Plain(sh.asked(pr, &page[n]))))
		parts[i] = discord.NewSecondaryButton(discordfmt.Cut(label, maxButton, asIs), openID(d, i))
	}
	v.rows = append(buttonRows(parts...), buttonRows(discord.NewSecondaryButton(pr.Text(msgButtonBack()), idPrefix+pathNext+d.id))...)
	return v
}

func openID(d *draft, page int) string { return idPrefix + pathOpen + d.id + "/" + strconv.Itoa(page) }

// sameView ends at issue number, which the member says is theirs.
func sameView(pr *i18n.Printer, sh *sheet, d *draft, number int) view {
	v := text(pr, msgSame(issueLink(sh.target.name, number)))
	v.rows = buttonRows(discord.NewSecondaryButton(pr.Text(msgButtonDifferent()), idPrefix+pathNext+d.id))
	return v
}

// review is what the message before sending shows.
type review struct {
	*rendered
	draft    *draft
	title    string // it is filed under, as it was before it was neutralised
	confirms string // the boxes Send confirms, a line each
	found    []Duplicate
	ask      question
}

// reviewView is the one message before sending: what will be sent, what to look at, what to press. In a message all
// buttons stand below all text, so the last line says which to press.
func reviewView(pr *i18n.Printer, r *review, l lead) view {
	line := l.line
	if line.ID == "" {
		line = msgReviewUnsent()
	}
	v := text(pr, line)
	shown, more := issueform.Excerpt(r.answered, maxShown)
	if more {
		shown += "\n" + pr.Text(msgReviewMore(bodyFile))
		v.files = []*discord.File{discord.NewFile(bodyFile, "", strings.NewReader(r.issue.Body))}
	}
	about := r.about(pr)
	for discordfmt.Units(about) > maxDescription && len(r.found) > 0 {
		r.found = r.found[:len(r.found)-1]
		about = r.about(pr)
	}
	v.embeds = []discord.Embed{
		discord.NewEmbed().WithTitle(discordfmt.Truncate(discordfmt.Escape(r.issue.Title), maxEmbedTitle)).
			WithColor(discordfmt.ColorBlue).WithDescription(shown),
		discord.NewEmbed().WithColor(discordfmt.ColorYellow).WithDescription(about),
	}
	if len(r.ask.options) > 0 {
		options := make([]discord.StringSelectMenuOption, len(r.ask.options))
		for i, o := range r.ask.options {
			options[i] = discord.NewStringSelectMenuOption(discordfmt.Cut(discordfmt.Plain(o.name), maxHint, asIs), extindex.ChoiceValue(o.id))
		}
		v.rows = append(v.rows, discord.NewActionRow(
			discord.NewStringSelectMenu(idPrefix+pathPicked+r.draft.id, pr.Text(msgPickExtension()), options...)))
	}
	var same []discord.ActionRowSubComponent
	for _, f := range r.found {
		if !f.Closed {
			n := strconv.Itoa(f.Number)
			same = append(same, discord.NewSecondaryButton(pr.Text(msgButtonSame("#"+n)), idPrefix+pathThis+r.draft.id+"/"+n))
		}
	}
	v.rows = append(v.rows, buttonRows(same...)...)
	v.rows = append(v.rows, buttonRows(append([]discord.ActionRowSubComponent{
		discord.NewSuccessButton(pr.Text(msgButtonSend()), idPrefix+pathSend+r.draft.id+"/"+r.hash),
		discord.NewSecondaryButton(pr.Text(msgButtonChange()), idPrefix+pathCard+r.draft.id),
	}, anewButton(pr, l)...)...)...)
	return v
}

// about is the text below the report: the questions, what Send confirms, who sees it, what to press.
func (r *review) about(pr *i18n.Printer) string {
	var parts []string
	if len(r.ask.options) > 0 {
		parts = append(parts, pr.Text(msgReviewExtension(discordfmt.Cut(r.ask.typed, maxShownTyped, discordfmt.Inline))))
	}
	if len(r.found) > 0 {
		lines := make([]string, len(r.found))
		for i, f := range r.found {
			link := "[#" + strconv.Itoa(f.Number) + "](" + ghhttp.IssueURL(r.target.name, f.Number) + ")"
			title := discordfmt.Cut(f.Title, maxShownTitle, discordfmt.Inline)
			lines[i] = pr.Text(msgDuplicate(link, title))
			if f.Closed {
				lines[i] = pr.Text(msgDuplicateClosed(link, title))
			}
		}
		ask := msgReviewSame(strings.Join(lines, "\n"))
		if r.found[0].Closed { // open ones come first: there is no button
			ask = msgReviewSameClosed(strings.Join(lines, "\n"))
		}
		parts = append(parts, pr.Text(ask))
	}
	if r.confirms != "" {
		parts = append(parts, pr.Text(msgReviewConfirm(r.confirms)))
	}
	named := msgReviewUnnamed()
	if m := &r.member; m.Username != "" {
		named = msgReviewNamed(discordfmt.Inline(m.Name), discordfmt.Inline(m.Username))
	}
	lines := []string{pr.Text(msgReviewPublic(discordfmt.Escape(r.login))) + " " + pr.Text(named)}
	if discordFile.MatchString(r.issue.Body) {
		lines = append(lines, pr.Text(msgReviewDiscordFiles()))
	}
	if r.title != r.draft.title {
		lines = append(lines, pr.Text(msgReviewTyped(discordfmt.Inline(r.draft.title))))
	}
	lines = append(lines, pr.Text(msgReviewReady()))
	return strings.Join(append(parts, strings.Join(lines, "\n")), "\n\n")
}

// setsLabels reports whether GitHub sets the labels an account of role asks for.
func setsLabels(role Role) bool {
	switch role {
	case RoleAdmin, RoleMaintain, RoleWrite, RoleTriage:
		return true
	case RoleRead, RoleNone:
	}
	return false
}

// outcomeFor is what became of f, for its member.
func outcomeFor(f *filing) core.Msg {
	switch f.status {
	case statusFiled:
		return msgToldFiled(issueLink(f.repo, f.issue))
	case statusFailed, statusRejected, statusExpired:
		return msgToldFailed(f.why())
	case statusUnclear:
		return msgToldWaiting()
	case statusQueued:
		if f.reason != "" {
			return msgToldWaiting()
		}
	case statusSending:
	}
	return msgToldSending()
}

// shortFor is outcomeFor in a list.
func shortFor(f *filing) core.Msg {
	switch {
	case f.status == statusFiled:
		return msgMineFiled(issueLink(f.repo, f.issue))
	case f.status.ended():
		return msgMineFailed(f.why())
	}
	return msgMineWaiting()
}

// why is why f wasn't sent, as its member reads it: what they can understand, and not that they were blocked.
func (f *filing) why() core.Msg {
	if f.status == statusExpired {
		return msgWhyExpired()
	}
	switch f.reason {
	case reasonLeft:
		return msgWhyLeft()
	case reasonBlocked, reasonNotAllowed:
		return msgWhyNotAllowed()
	case reasonFormOff:
		return msgWhyFormOff()
	default:
		return msgWhyGithub()
	}
}

// msg is r as staff read it.
func (r reason) msg() core.Msg {
	switch r {
	case reasonOff:
		return msgReasonOff()
	case reasonAccount:
		return msgReasonAccount()
	case reasonTarget:
		return msgReasonTarget()
	case reasonLimit:
		return msgReasonLimit()
	case reasonChecking:
		return msgReasonChecking()
	case reasonUnclear:
		return msgReasonUnclear()
	case reasonFormOff:
		return msgReasonFormOff()
	case reasonTargetGone:
		return msgReasonTargetGone()
	case reasonOtherAccount:
		return msgReasonOtherAccount()
	case reasonRefused:
		return msgReasonRefused()
	case reasonDiscord:
		return msgReasonDiscord()
	case reasonBlocked, reasonLeft, reasonNotAllowed:
		return r.rejection()
	default:
		return msgReasonGithub()
	}
}

// rejection is why a member may not file, as staff read it.
func (r reason) rejection() core.Msg {
	switch r {
	case reasonBlocked:
		return msgReasonBlocked()
	case reasonLeft:
		return msgReasonLeft()
	default:
		return msgReasonNotAllowed()
	}
}

// resultEmbed is what became of f, for its member.
func resultEmbed(pr *i18n.Printer, f *filing) discord.Embed {
	color := discordfmt.ColorOrange
	if f.status == statusFiled {
		color = discordfmt.ColorGreen
	}
	return discord.NewEmbed().WithTitle(discordfmt.Truncate(discordfmt.Inline(f.title), maxEmbedTitle)).WithColor(color).
		WithDescription(pr.Text(outcomeFor(f)))
}

func resultView(pr *i18n.Printer, f *filing) view {
	return view{embeds: []discord.Embed{resultEmbed(pr, f)}}
}

// mineView lists a member's filings, the newest that fit.
func mineView(pr *i18n.Printer, fs []filing) view {
	if len(fs) == 0 {
		return text(pr, msgMineNone())
	}
	var lines strings.Builder
	for i := range fs {
		f := &fs[i]
		line := pr.Text(msgMineRow(discordfmt.Inline(discordfmt.Cut(f.title, maxShownTitle, asIs)), shortFor(f), discordfmt.Relative(f.submitted))) + "\n"
		if discordfmt.Units(lines.String())+discordfmt.Units(line) > maxDescription {
			break
		}
		lines.WriteString(line)
	}
	e := discord.NewEmbed().WithTitle(pr.Text(msgMineTitle())).WithColor(discordfmt.ColorBlue).WithDescription(strings.TrimSuffix(lines.String(), "\n"))
	return view{embeds: []discord.Embed{e}}
}

// when is t for a member.
func when(t time.Time) string { return discordfmt.Relative(t) }
