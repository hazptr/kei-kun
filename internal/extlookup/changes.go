package extlookup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/githubapi"
	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
)

// Which changes the list of Recent changes has (ADR 0010 §13).
const (
	firstChanges = 6  // before More
	maxChanges   = 15 // after it
	// ownFiles and themeFiles are how many files a commit may change to be about the extension, or about
	// its theme: a larger one is a clean-up of the whole repository. One that starts with the extension's
	// name is about it whatever its size.
	ownFiles   = 20
	themeFiles = 40
	// themeChanges is how many changes of its theme an extension shows, so that at least half of the
	// first ones are its own.
	themeChanges = 3
)

// How the list is written, in runes unless named otherwise.
const (
	maxChangeTitle = 80
	maxTitleRead   = 200  // of a commit's title, without its number
	maxChangesText = 4096 // Discord's limit on an embed's description, in UTF-16 units
	maxChangeURL   = 250  // bytes
	// maxChangesWait bounds an answer: up to three queries.
	maxChangesWait = 15 * time.Second
	// soon is the longest wait GitHub may ask for that is worth trying again.
	soon = 2 * time.Minute
)

// The buttons' paths below the module's mount, with the row's ID: they work after a restart and on a
// posted answer.
const (
	patternChanges = "/changes/{row}"
	patternMore    = "/changes/{row}/more"
)

// change is a commit as the list shows it.
type change struct {
	title  string // at most maxChangeTitle runes, not escaped
	number int    // its pull request's; 0: none
	hash   string
	at     time.Time
	// about are the packages of the extensions a theme's change names (extmatch.Matcher.Find).
	about []string
}

// folder is what is kept of an extension's or a theme's folder.
type folder struct {
	repo    string    // the repository's name on GitHub now
	built   bool      // an extension's: its build file is there
	pkg     string    // the package the build file sets, its last two parts; "": the folder's
	theme   string    // the theme the build file names; "": none
	first   time.Time // the oldest commit's
	changes []change  // what may be shown, newest first, at most maxChanges
}

// found are an extension's changes: in the folder path of the repository source; path "" is no folder.
type found struct {
	source, path string
	list         []change
}

// url is the folder's history on GitHub, or the repository without one.
func (f *found) url() string {
	if f.path == "" {
		return ghhttp.RepoURL(f.source)
	}
	return ghhttp.CommitsURL(f.source, f.path)
}

var (
	// themeLine and pkgLine are the lines of a build file that name the theme and the package.
	themeLine = regexp.MustCompile(`(?m)^\s*theme(?:Pkg)?\s*=\s*["']([a-z0-9_-]{1,50})["']`)
	pkgLine   = regexp.MustCompile(`(?m)^\s*pkgName\s*=\s*["']([A-Za-z0-9_.]{1,200})["']`)
	// closingNumber is a pull request's number at a title's end.
	closingNumber = regexp.MustCompile(`\s*\(#([1-9]\d{0,8})\)$`)
	// languageAfter is a language in brackets after a name, or another single word: "(EN)", "[multi]".
	// languageLeft is one between "[Name]" and the colon or dash that follows.
	languageAfter = regexp.MustCompile(`\s*[(\[][A-Za-z0-9-]{2,10}[)\]]\s*$`)
	languageLeft  = regexp.MustCompile(`^\s*[(\[][A-Za-z0-9-]{2,10}[)\]]\s*(?::|- )`)
	// word is what a title needs to say something: "1.6" alone reads as a version.
	word = regexp.MustCompile(`\p{L}\p{M}*\p{L}`)
)

// newFolder is what is kept of got, which q asked for; exts finds the extensions a theme's titles name.
func newFolder(got *githubapi.History, q *query, exts *extmatch.Matcher) *folder {
	f := &folder{repo: got.Repo}
	if n := len(got.Commits); n > 0 {
		f.first = got.Commits[n-1].At
	}
	for _, text := range got.Files {
		if text != "" {
			f.built, f.pkg, f.theme = true, submatch(pkgLine, text), submatch(themeLine, text)
			break
		}
	}
	base := q.path[strings.LastIndexByte(q.path, '/')+1:]
	about := newNames(q.name, base)
	inFront := newNames(q.name, base, f.theme)
	for i := range got.Commits {
		c := &got.Commits[i]
		title, number := readTitle(c.Title)
		after, named := about.cut(title)
		small := c.Files >= 0 && (c.Files <= ownFiles || q.theme && c.Files <= themeFiles)
		if q.theme && (!named || !small) || !q.theme && !named && !small {
			continue
		}
		f.changes = append(f.changes, change{
			title:  discordfmt.Truncate(cmp.Or(inFront.without(title), c.Hash[:min(len(c.Hash), 7)]), maxChangeTitle),
			number: number, hash: c.Hash, at: c.At, about: exts.Find(after),
		})
		if len(f.changes) == maxChanges {
			break
		}
	}
	return f
}

// submatch is what re's group matches in s, without keeping s.
func submatch(re *regexp.Regexp, s string) string {
	if m := re.FindStringSubmatch(s); m != nil {
		return strings.Clone(m[1])
	}
	return ""
}

// readTitle is a commit's title on one line, without the pull request's number that ends it, and that
// number.
func readTitle(raw string) (title string, number int) {
	title = discordfmt.Plain(raw)
	if m := closingNumber.FindStringSubmatchIndex(title); len(m) == 4 && m[0] > 0 {
		number, _ = strconv.Atoi(title[m[2]:m[3]]) // at most 9 digits
		title = title[:m[0]]
	}
	if r := []rune(title); len(r) > maxTitleRead {
		title = string(r[:maxTitleRead])
	}
	return title, number
}

// names are the names a title may start with, joined.
type names []string

func newNames(list ...string) names {
	var out names
	for _, n := range list {
		if j := joined(n); j != "" {
			out = append(out, j)
		}
	}
	return out
}

// joined is name as names are compared: folded, its words joined.
func joined(name string) string { return strings.ReplaceAll(extmatch.Normalize(name), " ", "") }

func (n names) has(s string) bool {
	j := joined(s)
	return j != "" && slices.Contains(n, j)
}

// cut is what follows one of n in front of title: "Name: ", "Name (EN): ", "Name - " or "[Name] ", a
// language in either kind of brackets. False
// when title starts with none.
func (n names) cut(title string) (after string, ok bool) {
	if inner, bracket := strings.CutPrefix(title, "["); bracket {
		if name, tail, closed := strings.Cut(inner, "]"); closed && n.has(name) {
			return strings.TrimLeft(languageLeft.ReplaceAllString(tail, ""), " :-"), true
		}
	}
	for i := range len(title) {
		end := i
		switch {
		case title[i] == ':':
			end++
		case strings.HasPrefix(title[i:], " - "):
			end += len(" - ")
		default:
			continue
		}
		if name := title[:i]; n.has(name) || n.has(languageAfter.ReplaceAllString(name, "")) {
			return strings.TrimSpace(title[end:]), true
		}
	}
	return "", false
}

// without is title without the name of n in front, its first letter in upper case. The name
// stays when no word would be left.
func (n names) without(title string) string {
	if after, ok := n.cut(title); ok && word.MatchString(after) {
		title = after
	}
	r, size := utf8.DecodeRuneInString(title)
	if size == 0 {
		return ""
	}
	return string(unicode.ToUpper(r)) + title[size:]
}

// merge is the changes of the extension pkg with its theme's newest, newest first: at most themeChanges, not
// older than the extension, none that is its own too and none that names other extensions but not this one.
func merge(own *folder, theme []change, pkg string) []change {
	out := slices.Clone(own.changes)
	added := 0
	for _, c := range theme {
		if added == themeChanges {
			break
		}
		if c.at.Before(own.first) || len(c.about) > 0 && !slices.Contains(c.about, pkg) || slices.ContainsFunc(own.changes, func(o change) bool { return o.hash == c.hash }) {
			continue
		}
		out = append(out, c)
		added++
	}
	slices.SortStableFunc(out, func(a, b change) int { return b.at.Compare(a.at) })
	return out[:min(len(out), maxChanges)]
}

// changesAnswer is the answer to a press: an extension's changes, or the sentence that says why there are
// none.
type changesAnswer struct {
	ext     extindex.Found
	found   found
	refused core.Msg // with found.source set, the link to its history stays
}

// changesButton is the button of an answer about one extension; none when its changes can't be read.
func (m *Module) changesButton(text func(core.Msg) string, a *answer) []discord.LayoutComponent {
	f := cmp.Or(a.found, a.removed)
	if f == nil || m.history == nil || f.Repo.Source == "" {
		return nil
	}
	return []discord.LayoutComponent{discord.NewActionRow(discord.NewSecondaryButton(text(msgChangesButton()), changesID(f.ID)))}
}

// changesID is the custom ID of the button for the row id.
func changesID(id int64) string { return "/" + Name + "/changes/" + strconv.FormatInt(id, 10) }

// recentChanges answers a press of Recent changes, by anyone, with the list for them alone.
func (m *Module) recentChanges(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer recent changes: %w", err)
	}
	a, err := m.readChanges(e.Ctx, e.Vars["row"])
	if err != nil {
		return err
	}
	if _, err := e.UpdateInteractionResponse(a.update(core.Msg.English, firstChanges), rest.WithCtx(e.Ctx)); err != nil {
		return fmt.Errorf("answer recent changes: %w", err)
	}
	return nil
}

// moreChanges answers a press of More: the list grows in place. When that fails it stays, and the member
// is told in a message of its own.
func (m *Module) moreChanges(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	if err := e.DeferUpdateMessage(); err != nil {
		return fmt.Errorf("defer more changes: %w", err)
	}
	a, err := m.readChanges(e.Ctx, e.Vars["row"])
	if err != nil {
		return err
	}
	if a.refused.ID == "" {
		_, err = e.UpdateInteractionResponse(a.update(core.Msg.English, maxChanges), rest.WithCtx(e.Ctx))
	} else {
		_, err = e.CreateFollowupMessage(discord.MessageCreate{
			Content: a.refused.English(), Flags: discord.MessageFlagEphemeral, AllowedMentions: &discord.AllowedMentions{},
		}, rest.WithCtx(e.Ctx))
	}
	if err != nil {
		return fmt.Errorf("answer more changes: %w", err)
	}
	return nil
}

// readChanges is the answer about the row a button carries. The error is the database's, or a button the
// bot didn't make.
func (m *Module) readChanges(ctx context.Context, row string) (changesAnswer, error) {
	id, ok := parseID(choicePrefix + row)
	if !ok {
		return changesAnswer{}, fmt.Errorf("recent changes: row %q", row)
	}
	ctx, cancel := context.WithTimeout(ctx, maxChangesWait)
	defer cancel()
	var a changesAnswer
	rctx, done := db.Bound(ctx)
	defer done()
	err := db.Read(rctx, m.pool, func(q db.DBTX) error {
		var err error
		a.ext, ok, err = m.idx.Row(rctx, q, id, m.idx.Filter())
		return err //nolint:wrapcheck // the index names the read; wrapped below
	})
	switch {
	case err != nil:
		return changesAnswer{}, fmt.Errorf("recent changes: %w", err)
	case !ok:
		a.refused = msgNotFound()
		return a, nil
	case m.history == nil || a.ext.Repo.Source == "":
		a.refused = msgChangesUnavailable()
		return a, nil
	}
	a.found, err = m.history.changes(ctx, a.ext.Repo.Source, &a.ext.Package, a.ext.RemovedAt != nil)
	switch {
	case err != nil:
		a.refused = refusal(err, m.history.now())
		if errors.Is(err, githubapi.ErrNoRepo) {
			a.found = found{} // the link would lead nowhere
		}
	case len(a.found.list) == 0:
		a.refused = msgChangesNone()
	}
	return a, nil
}

// refusal is what a member is told of err: whether trying again soon helps.
func refusal(err error, now time.Time) core.Msg {
	var limit *githubapi.RateLimitError
	if errors.Is(err, githubapi.ErrTokenRejected) || errors.Is(err, githubapi.ErrNoRepo) || errors.Is(err, githubapi.ErrRepoRefused) ||
		errors.As(err, &limit) && limit.Until.Sub(now) > soon {
		return msgChangesUnavailable()
	}
	return msgChangesLater()
}

// update is the message with the first n changes, or with why there are none.
func (a *changesAnswer) update(text func(core.Msg) string, n int) discord.MessageUpdate {
	var buttons []discord.ActionRowSubComponent
	content, embeds := "", []discord.Embed{}
	if a.refused.ID == "" {
		embeds = append(embeds, changesEmbed(text, &a.ext, &a.found, n))
		if len(a.found.list) > n && n < maxChanges {
			buttons = append(buttons, discord.NewSecondaryButton(text(msgChangesMore()), changesID(a.ext.ID)+"/more"))
		}
	} else {
		content = text(a.refused)
	}
	if a.found.source != "" {
		buttons = append(buttons, discord.NewLinkButton(text(msgChangesFull()), a.found.url()))
	}
	rows := []discord.LayoutComponent{}
	if len(buttons) > 0 {
		rows = append(rows, discord.NewActionRow(buttons...))
	}
	return discord.MessageUpdate{Content: &content, Embeds: &embeds, Components: &rows, AllowedMentions: &discord.AllowedMentions{}}
}

// changesEmbed is the list: the extension's name, its version now, and a line for each of the first n
// changes. Each line gets an even share of what is left of maxChangesText, to which its title is cut.
func changesEmbed(text func(core.Msg) string, f *extindex.Found, at *found, n int) discord.Embed {
	e := discord.Embed{Title: text(msgValue(discordfmt.Escape(extindex.ShownName(&f.Package)))), Color: discordfmt.ColorBlue}
	head := text(msgChangesVersion(versionText(&f.Package)))
	switch {
	case f.RemovedAt != nil:
		e.Color = discordfmt.ColorGrey
		head = text(msgChangesRemoved(discordfmt.Relative(*f.RemovedAt)))
	case f.VersionAt != nil:
		head = text(msgChangesVersionOut(versionText(&f.Package), discordfmt.Relative(*f.VersionAt)))
	}
	rows := at.list[:min(len(at.list), n)]
	lines := make([]string, 0, len(rows)+2)
	lines = append(lines, head, "")
	used := discordfmt.Units(head) + 1
	for i := range rows {
		line := changeLine(text, &rows[i], at.source, (maxChangesText-used)/(len(rows)-i)-1) // the line break before it
		lines = append(lines, line)
		used += 1 + discordfmt.Units(line)
	}
	e.Description = strings.Join(lines, "\n")
	return e
}

// changeLine is one change in at most room UTF-16 units: its title, linked to its pull request or commit,
// and when it was made.
func changeLine(text func(core.Msg) string, c *change, source string, room int) string {
	url := ghhttp.CommitURL(source, c.hash)
	if c.number > 0 {
		url = ghhttp.PullURL(source, c.number)
	}
	url = discordfmt.SafeLink(url, ghhttp.Web, maxChangeURL)
	when := text(msgSep()) + text(msgValue(discordfmt.Relative(c.at)))
	title := func(t string) string { return text(msgChangesLink(t, url)) }
	return title(discordfmt.Cut(discordfmt.Defuse(c.title), room-discordfmt.Units(title("")+when), discordfmt.EscapeInline)) + when
}

// Health implements core.Reporter: what keeps the recent changes from being read, where a repository has a
// source.
func (m *Module) Health(context.Context) core.Health {
	var h core.Health
	sources := m.idx.Sources()
	problem := func(subject core.Value, text core.Msg) core.Problem {
		return core.Problem{State: core.StateDegraded, Subject: subject, Text: text, Fix: core.FixSetting(extindex.Name, "repositories")}
	}
	switch {
	case len(sources) == 0:
	case m.history == nil:
		h.Add(problem(nil, msgHealthNoToken()))
	case m.history.gh.TokenRejected():
		h.Add(problem(nil, msgHealthTokenRejected()))
	default:
		for _, l := range m.history.lost(sources) {
			text := msgHealthNoSource()
			if l.refused {
				text = msgHealthSourceRefused()
			}
			h.Add(problem(core.Literal(l.source), text))
		}
	}
	return h
}
