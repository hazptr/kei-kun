package filing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
)

// offer is a form a member can fill in.
type offer struct {
	ref    string // names it in a custom ID
	name   string
	file   string
	url    string
	target target
	// closedWithin is how far back closed issues count as likely duplicates; 0 none.
	closedWithin time.Duration
	// extensionSearch: its extension is searched for before the first page.
	extensionSearch bool
}

// refOf names a form of a repository in a custom ID.
func refOf(repo int64, file string) string {
	b, _ := json.Marshal([]any{repo, file}) // never fails
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// offers are the forms switched on that can be filled in now, in the settings' order.
func (s *Service) offers(ctx context.Context, q db.DBTX) ([]offer, error) {
	if s.mode() == ModeOff {
		return nil, nil
	}
	ts, err := listTargets(ctx, q, s.GuildID)
	if err != nil {
		return nil, err
	}
	forms := s.parsedForms()
	var out []offer
	for _, ref := range s.Settings.Current().Forms {
		for i := range ts {
			if ts[i].problem != "" {
				continue
			}
			n := slices.IndexFunc(forms, func(p parsed) bool {
				return p.repo == ts[i].id && p.err == nil && formKey(ts[i].name, p.file) == ref.Form
			})
			if n >= 0 {
				p := &forms[n]
				out = append(out, offer{
					ref: refOf(p.repo, p.file), name: p.name, file: p.file, url: p.url, target: ts[i],
					closedWithin: ref.ClosedWithin, extensionSearch: ref.ExtensionSearch,
				})
			}
		}
	}
	return out, nil
}

// offered is the offer named ref; nil when it isn't one now.
func offered(all []offer, ref string) *offer {
	i := slices.IndexFunc(all, func(o offer) bool { return o.ref == ref })
	if i < 0 {
		return nil
	}
	return &all[i]
}

// switchedOn reports whether the form of a repository is one the settings list.
func (s *Service) switchedOn(name, file string) bool {
	return slices.ContainsFunc(s.Settings.Current().Forms, func(f FormRef) bool { return f.Form == formKey(name, file) })
}

// sheet is an offer's form, laid out.
type sheet struct {
	*offer
	form  *issueform.Form
	pages []issueform.Page // those that ask something
	keys  []string
}

// sheet reads o's form; nil when it went or can't be offered any more.
func (s *Service) sheet(ctx context.Context, q db.DBTX, o *offer) (*sheet, error) {
	body, ok, err := formBody(ctx, q, s.GuildID, o.target.id, o.file)
	if err != nil || !ok {
		return nil, err
	}
	return layOut(o, body), nil
}

// layOut reads body as o's form; nil when it can't be offered.
func layOut(o *offer, body string) *sheet {
	f, err := issueform.Parse(body)
	if err != nil {
		return nil
	}
	pages, err := f.Pages(o.url)
	if err != nil {
		return nil
	}
	pages = slices.DeleteFunc(pages, func(p issueform.Page) bool {
		return !slices.ContainsFunc(p, func(part issueform.Part) bool { return part.Kind != issueform.Show })
	})
	return &sheet{offer: o, form: f, pages: pages, keys: f.Keys()}
}

// step is how far a page is.
type step struct {
	answered bool
	missing  int
}

func (st step) done() bool { return st.answered && st.missing == 0 }

// steps are the pages' states for d.
func (sh *sheet) steps(d *draft) []step {
	missing := sh.form.Missing(d.title, sh.form.Answers(d.kept))
	out := make([]step, len(sh.pages))
	for i, page := range sh.pages {
		seen := map[int]bool{}
		for _, part := range page {
			if part.Kind == issueform.Show || seen[part.Element] {
				continue
			}
			seen[part.Element] = true
			if part.Element == issueform.TitleField {
				out[i].answered = out[i].answered || d.title != ""
			} else if _, ok := d.kept[sh.keys[part.Element]]; ok {
				out[i].answered = true
			}
			if slices.Contains(missing, part.Element) {
				out[i].missing++
			}
		}
	}
	return out
}

// rendered is an issue as it would be sent, with what the member agrees to by submitting it.
type rendered struct {
	target  target
	form    string
	account int64
	login   string
	member  issueform.Reporter // as shown; empty when they aren't
	issue   newIssue
	repeat  [32]byte
	hash    string // over all of it but form and login
}

// entry is what d is filed under. It is worked out once in a step and passed on: what the extensions are
// called can change at any time.
type entry struct {
	title   string          // not neutralised yet
	written issueform.Issue // without mark, number and reporter; empty when it can't be written
}

// entry puts the name of the extension that d's answers name before its title, unless the title names it,
// was set in the preview, belongs to a form with one of its own, or gets too long.
func (s *Service) entry(ctx context.Context, q db.DBTX, sh *sheet, d *draft) (entry, error) {
	report := issueform.Report{Title: d.title, Answers: sh.form.Answers(d.kept)}
	written, err := sh.form.Write(report)
	typed := entry{title: d.title, written: written}
	if err != nil || d.titleKept || strings.TrimSpace(sh.form.Title) != "" {
		return typed, nil //nolint:nilerr // render says what is wrong
	}
	name, err := s.Index.Extension(ctx, q, &Look{Repo: sh.target.id, Title: d.title, Body: written.Body})
	if err != nil || name == "" {
		return typed, err //nolint:wrapcheck // named by the index
	}
	report.Title = name + ": " + strings.TrimSpace(d.title)
	if written, err = sh.form.Write(report); err != nil {
		return typed, nil //nolint:nilerr // too long with the name, as it is or once neutralised
	}
	return entry{title: report.Title, written: written}, nil
}

// render writes d's issue under title as it would be sent now. An error is issueform's: too long.
func (s *Service) render(sh *sheet, d *draft, title string, a *account, member issueform.Reporter) (*rendered, error) {
	r := &rendered{target: sh.target, form: sh.name, account: a.id, login: a.login, repeat: d.repeat(title)}
	if s.Settings.Current().ShowReporter {
		r.member = member
	}
	issue, err := sh.form.Write(issueform.Report{
		Title: title, Answers: sh.form.Answers(d.kept), Mark: d.mark, Number: d.number, Reporter: r.member,
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // read by the caller
	}
	r.issue = newIssue{
		Title: storable(issue.Title), Body: storable(issue.Body), Labels: some(sh.form.Labels), Assignees: some(sh.form.Assignees),
		Type: sh.form.IssueType,
	}
	b, _ := json.Marshal([]any{r.issue, r.target.id, r.account, r.member}) // strings and numbers never fail
	h := sha256.Sum256(b)
	r.hash = hex.EncodeToString(h[:8])
	return r, nil
}

// some is list, never nil: a column takes no NULL.
func some(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

var discordFile = regexp.MustCompile(`(?i)\b(?:cdn|media|images-ext-\d+)\.discordapp\.(?:com|net)/`)

// maxLink bounds a link: a button takes no longer one.
const maxLink = 512

// searchURL is GitHub's own search of a repository's issues for title, its last words left out where
// they don't fit.
func searchURL(repo, title string) string {
	words := strings.Fields(title)
	for {
		u := ghhttp.RepoURL(repo) + "/issues?q=" + url.QueryEscape(strings.TrimSpace("is:issue "+strings.Join(words, " ")))
		if len(u) <= maxLink || len(words) == 0 {
			return u
		}
		words = words[:len(words)-1]
	}
}
