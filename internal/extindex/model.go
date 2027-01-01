package extindex

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// Display bounds the model's helpers apply.
const (
	maxShownName = 100 // runes of a name before escaping
	maxRepoName  = 100 // runes of a repository's shown name
)

// LinkMode is what each extension links to: in posts and in /ext's answers.
type LinkMode string

// Link modes.
const (
	LinkAPK  LinkMode = "apk"
	LinkPage LinkMode = "page"
	LinkNone LinkMode = "none"
)

// ContentFilter is which content warnings /ext and posts list.
type ContentFilter string

// Content filters.
const (
	ContentAll      ContentFilter = "all"       // every package, NSFW ones marked 18+
	ContentHideNSFW ContentFilter = "hide_nsfw" // no NSFW packages
	ContentSafeOnly ContentFilter = "safe_only" // no NSFW or mixed packages
)

// Repo is a repository as consumers show it.
type Repo struct {
	Name    string // the index's name (v2); "" shows the URL's host and path
	URL     string // normalised
	Source  string // the GitHub repository of its source code (owner/name, lower case); "" none
	Link    LinkMode
	PageURL string // https URL with {pkg}, for LinkPage
}

// ShownRepo is how a repository is named: the index's name, else its URL's host and path, cut
// to 100 runes. Not escaped.
func ShownRepo(r Repo) string {
	name := r.Name
	if name == "" {
		if u, err := url.Parse(r.URL); err == nil {
			name = u.Host + u.Path
		} else {
			name = r.URL
		}
	}
	return discordfmt.Truncate(name, maxRepoName)
}

// Filter picks the packages /ext and posts list; the zero value lists every one, an unknown
// Content only safe ones.
type Filter struct {
	Content   ContentFilter
	Languages []string // none: every language
}

// Pass reports whether f lists p.
func (f Filter) Pass(p *Package) bool {
	return f.passContent(p.Content) && f.passLangs(p.Langs)
}

func (f Filter) passContent(c Content) bool {
	switch f.Content {
	case ContentAll, "":
		return true
	case ContentHideNSFW:
		return c == ContentSafe || c == ContentMixed
	case ContentSafeOnly:
		return c == ContentSafe
	default: // an unknown filter fails closed
		return c == ContentSafe
	}
}

func (f Filter) passLangs(langs []string) bool {
	if len(f.Languages) == 0 || len(langs) == 0 || slices.Contains(langs, "all") {
		return true
	}
	return slices.ContainsFunc(f.Languages, func(l string) bool {
		return slices.ContainsFunc(langs, func(pl string) bool { return strings.EqualFold(l, pl) })
	})
}

// ShownName is p's name, or its pkg when the name is empty, cut to 100 runes.
func ShownName(p *Package) string {
	return discordfmt.Truncate(cmp.Or(p.Name, p.Pkg), maxShownName)
}

// ShownVersion is p's version, or its code when it has none. Not escaped.
func ShownVersion(p *Package) string {
	return cmp.Or(p.Version, strconv.FormatInt(p.Code, 10))
}

// ShownLang is the language a package shows: its one, "all" for several or "all", "" for none.
func ShownLang(langs []string) string {
	switch {
	case len(langs) == 0:
		return ""
	case len(langs) == 1:
		return langs[0]
	default:
		return "all"
	}
}

// PackageLink is p's link by repo's link setting: its APK, its page, or none.
func PackageLink(repo Repo, p *Package) string {
	switch repo.Link {
	case LinkAPK:
		return p.APK
	case LinkPage:
		if repo.PageURL == "" {
			return ""
		}
		return strings.ReplaceAll(repo.PageURL, pkgPlaceholder, url.PathEscape(p.Pkg))
	default:
		return ""
	}
}

// Shown is the package a change is about: the old one for a removal, else the new one.
func (c *Change) Shown() *Package {
	if c.Kind == Removed {
		return &c.Old
	}
	return &c.New
}

// Pkg is the change's package name: the old package's for a removal, else the new one's.
func (c *Change) Pkg() string { return c.Shown().Pkg }
