package filing

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// What a member sees. Every message is one view, and each step replaces the last whole.

const (
	// maxShown is how much of the body the preview shows; the whole is attached when it is longer.
	maxShown      = 3000
	maxEmbedTitle = 256
	maxField      = 1024
	// rowButtons is Discord's buttons in a row.
	rowButtons = 5
	bodyFile   = "issue.md"
	// maxDescription is an embed's description at most, in UTF-16 units: Discord's limit.
	maxDescription = 4096
	// maxShownTitle cuts a title in a list.
	maxShownTitle = 100
)

type view struct {
	text  string
	embed *discord.Embed
	rows  []discord.LayoutComponent
	files []*discord.File
}

func text(pr *i18n.Printer, msg core.Msg) view { return view{text: pr.Text(msg)} }

func (v *view) embeds() []discord.Embed {
	if v.embed == nil {
		return []discord.Embed{}
	}
	return []discord.Embed{*v.embed}
}

// create is v as a new message only the member sees.
func (v *view) create() discord.MessageCreate {
	return discord.MessageCreate{
		Content: v.text, Embeds: v.embeds(), Components: v.rows, Files: v.files, Flags: discord.MessageFlagEphemeral,
		AllowedMentions: &discord.AllowedMentions{},
	}
}

// update is v in place of the message before, nothing of which stays.
func (v *view) update() discord.MessageUpdate {
	rows, embeds := v.rows, v.embeds()
	if rows == nil {
		rows = []discord.LayoutComponent{}
	}
	return discord.MessageUpdate{
		Content: &v.text, Embeds: &embeds, Components: &rows, Attachments: &[]discord.AttachmentUpdate{}, Files: v.files,
		AllowedMentions: &discord.AllowedMentions{},
	}
}

// The custom IDs, below the module's own prefix.
const (
	idPrefix     = "/github"
	pathStart    = "/filing/start" // on public messages: it stays
	pathPick     = "/filing/pick"
	pathFind     = "/filing/find/"
	pathSearch   = "/filing/search/"
	pathUnlisted = "/filing/unlisted/"
	pathPicked   = "/filing/extension/"
	pathKnown    = "/filing/known/"
	pathPage     = "/filing/page/"
	pathOpen     = "/filing/open/"
	pathEdit     = "/filing/edit/"
	pathTitle    = "/filing/title/"
	pathCard     = "/filing/card/"
	pathThis     = "/filing/this/"
	pathNext     = "/filing/next/"
	pathPass     = "/filing/pass/"
	pathDrop     = "/filing/drop/"
	pathSend     = "/filing/send/"
	noDraft      = "new"
	varDraft     = "draft"
	varRef       = "ref"
	varPage      = "page"
	varNumber    = "number"
	varHash      = "hash"
	varExtension = "extension"
)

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

// pickView asks for the form. ext is the choice of the extension the issue is about, "" none.
func pickView(pr *i18n.Printer, all []offer, ext string) view {
	if ext != "" {
		ext = "/" + ext
	}
	var rows []discord.LayoutComponent
	n := 0
	for some := range slices.Chunk(all, 25) {
		options := make([]discord.StringSelectMenuOption, len(some))
		for i := range some {
			options[i] = discord.NewStringSelectMenuOption(discordfmt.Cut(discordfmt.Plain(some[i].name), maxHint, asIs), some[i].ref).
				WithDescription(discordfmt.Cut(some[i].target.name, maxHint, asIs))
		}
		n++
		rows = append(rows, discord.NewActionRow(
			discord.NewStringSelectMenu(idPrefix+pathPick+"/"+strconv.Itoa(n)+ext, pr.Text(msgPickForm()), options...)))
	}
	return view{rows: rows}
}

// cardView is a draft with pages to fill in; note, when set, says what is wrong with it.
func cardView(pr *i18n.Printer, sh *sheet, d *draft, note core.Msg) view {
	e := discord.NewEmbed().WithTitle(discordfmt.Truncate(discordfmt.Inline(sh.name), maxEmbedTitle)).WithColor(discordfmt.ColorBlue)
	var lines []string
	if note.ID != "" {
		lines = append(lines, "**"+pr.Text(note)+"**")
	}
	if d.title != "" {
		lines = append(lines, discordfmt.Inline(d.title))
	}
	steps := sh.steps(d)
	next := -1
	buttons := make([]discord.ActionRowSubComponent, 0, len(steps)+2)
	for i, st := range steps {
		n, state := i+1, msgPageDone(i+1)
		switch {
		case !st.answered:
			state = msgPageOpen(n)
		case st.missing > 0:
			state = msgPageMissing(n, st.missing)
		}
		lines = append(lines, pr.Text(state))
		if next < 0 && !st.done() {
			next = i // Continue opens it; Discord refuses two buttons with one ID
			continue
		}
		buttons = append(buttons, discord.NewSecondaryButton(pr.Text(msgButtonPage(n)), idPrefix+pathOpen+d.id+"/"+strconv.Itoa(i)))
	}
	first := discord.NewPrimaryButton(pr.Text(msgButtonContinue()), idPrefix+pathOpen+d.id+"/"+strconv.Itoa(next))
	if next < 0 {
		first = discord.NewPrimaryButton(pr.Text(msgButtonPreview()), idPrefix+pathNext+d.id)
	}
	embed := e.WithDescription(strings.Join(lines, "\n"))
	rows := append(buttonRows(first, dropButton(pr, d)), buttonRows(buttons...)...)
	return view{embed: &embed, rows: rows}
}

func dropButton(pr *i18n.Printer, d *draft) discord.ButtonComponent {
	return discord.NewDangerButton(pr.Text(msgButtonDiscard()), idPrefix+pathDrop+d.id)
}

// duplicateLines lists issues of repo.
func duplicateLines(pr *i18n.Printer, repo string, found []Duplicate) string {
	lines := make([]string, len(found))
	for i, f := range found {
		link, title := issueLink(repo, f.Number), discordfmt.Inline(discordfmt.Cut(f.Title, maxShownTitle, asIs))
		lines[i] = pr.Text(msgDuplicate(link, title))
		if f.Closed {
			lines[i] = pr.Text(msgDuplicateClosed(link, title, f.Reason))
		}
	}
	return strings.Join(lines, "\n")
}

// duplicatesView shows issues that may be about the same.
func duplicatesView(pr *i18n.Printer, sh *sheet, d *draft, found []Duplicate) view {
	these := make([]discord.ActionRowSubComponent, len(found))
	for i, f := range found {
		these[i] = discord.NewSecondaryButton(pr.Text(msgButtonThis("#"+strconv.Itoa(f.Number))),
			idPrefix+pathThis+d.id+"/"+strconv.Itoa(f.Number))
	}
	embed := discord.NewEmbed().WithTitle(pr.Text(msgDuplicatesTitle())).WithColor(discordfmt.ColorYellow).
		WithDescription(duplicateLines(pr, sh.target.name, found))
	rows := append(buttonRows(these...),
		buttonRows(discord.NewPrimaryButton(pr.Text(msgButtonAnyway()), idPrefix+pathPass+d.id), dropButton(pr, d))...)
	return view{embed: &embed, rows: rows}
}

// previewView is the issue as it will be sent, under title. searched: likely duplicates were looked for.
func previewView(pr *i18n.Printer, r *rendered, d *draft, title string, searched bool) view {
	_, body, _ := strings.Cut(r.issue.Body, "\n") // the mark is for the bot
	shown, left := issueform.Excerpt(body, maxShown)
	lines := []string{pr.Text(msgPreviewPublic(discordfmt.Escape(r.login))), pr.Text(msgPreviewUnnamed())}
	if m := &r.member; m.Username != "" {
		lines[1] = pr.Text(msgPreviewNamed(discordfmt.Inline(m.Name), discordfmt.Inline(m.Username)))
	}
	if title != d.title {
		lines = append(lines, pr.Text(msgPreviewTyped(discordfmt.Inline(d.title))))
	}
	if discordFile.MatchString(r.issue.Body) {
		lines = append(lines, pr.Text(msgPreviewDiscordFiles()))
	}
	if !searched {
		lines = append(lines, pr.Text(msgPreviewUnsearched(searchURL(r.target.name, d.title))))
	}
	v := view{text: strings.Join(lines, "\n")}
	if left > 0 {
		shown += "\n" + pr.Text(msgPreviewMore(left, bodyFile))
		v.files = []*discord.File{discord.NewFile(bodyFile, "", strings.NewReader(r.issue.Body))}
	}
	embed := discord.NewEmbed().WithTitle(discordfmt.Truncate(discordfmt.Escape(r.issue.Title), maxEmbedTitle)).
		WithColor(discordfmt.ColorBlue).WithDescription(shown).
		AddField(pr.Text(msgPreviewRepository()), discordfmt.Escape(r.target.name), true)
	if len(r.issue.Labels) > 0 && setsLabels(r.target.role) {
		embed = embed.AddField(pr.Text(msgPreviewLabels()), discordfmt.Truncate(discordfmt.Escape(strings.Join(r.issue.Labels, ", ")), maxField), true)
	}
	v.embed = &embed
	v.rows = buttonRows(
		discord.NewSuccessButton(pr.Text(msgButtonSubmit()), idPrefix+pathSend+d.id+"/"+r.hash),
		discord.NewSecondaryButton(pr.Text(msgButtonTitle()), idPrefix+pathEdit+d.id),
		discord.NewSecondaryButton(pr.Text(msgButtonEdit()), idPrefix+pathCard+d.id), dropButton(pr, d))
	return v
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

// outcome says where f is.
func outcome(f *filing) core.Msg {
	switch f.status {
	case statusFiled:
		return msgResultFiled(issueLink(f.repo, f.issue))
	case statusFailed:
		return msgResultFailed(f.reason.msg())
	case statusRejected:
		return msgResultFailed(f.reason.told())
	case statusExpired:
		return msgResultExpired()
	case statusUnclear:
		return msgResultWaiting(reasonChecking.msg())
	case statusQueued:
		if f.reason != "" {
			return msgResultWaiting(f.reason.msg())
		}
	case statusSending:
	}
	return msgResultSending()
}

// told is a rejection as the member reads it: not that they were blocked.
func (r reason) told() core.Msg {
	if r == reasonLeft {
		return r.msg()
	}
	return msgReasonYouNotAllowed()
}

// msg is r as staff read it, and the member all but a rejection's.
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
		WithDescription(pr.Text(outcome(f)))
}

func resultView(pr *i18n.Printer, f *filing) view {
	e := resultEmbed(pr, f)
	return view{embed: &e}
}

// waitingView is a submitted issue that can't be sent yet.
func waitingView(pr *i18n.Printer, why reason) view { return text(pr, msgResultWaiting(why.msg())) }

// mineView lists a member's filings, the newest that fit.
func mineView(pr *i18n.Printer, fs []filing) view {
	if len(fs) == 0 {
		return text(pr, msgMineNone())
	}
	var lines strings.Builder
	for i := range fs {
		f := &fs[i]
		line := pr.Text(msgMineRow(discordfmt.Inline(discordfmt.Cut(f.title, maxShownTitle, asIs)), outcome(f), discordfmt.Relative(f.submitted))) + "\n"
		if discordfmt.Units(lines.String())+discordfmt.Units(line) > maxDescription {
			break
		}
		lines.WriteString(line)
	}
	e := discord.NewEmbed().WithTitle(pr.Text(msgMineTitle())).WithColor(discordfmt.ColorBlue).WithDescription(strings.TrimSuffix(lines.String(), "\n"))
	return view{embed: &e}
}

// when is t for a member.
func when(t time.Time) string { return discordfmt.Relative(t) }
