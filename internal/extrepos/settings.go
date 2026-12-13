package extrepos

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys that Validate names, and the repository record's fields.
const (
	keyRepositories = "repositories"
	keyChannel      = "channel"
	keyLanguages    = "languages"
	keyInterval     = "interval"

	fieldURL     = "url"
	fieldChannel = "channel"
	fieldLink    = "link"
	fieldPageURL = "page_url"
)

// Bounds of the settings (ADR 0010 §2).
const (
	maxRepositories = 10
	maxURL          = 500
	maxLanguages    = 50
	maxLanguagesLen = 500
	minInterval     = time.Minute
	maxInterval     = 24 * time.Hour
)

// pkgPlaceholder is page_url's only placeholder.
const pkgPlaceholder = "{pkg}"

// placeholder is what reads as a placeholder in page_url (ADR 0008 §6's lexical rule); other
// braces are literal.
var placeholder = regexp.MustCompile(`\{[a-z_]+\}`)

// Settings are the module's settings.
type Settings struct {
	Repositories []Repository
	Channel      snowflake.ID // posts of repositories without a channel of their own; 0 unset
	Content      ContentFilter
	Languages    string // codes separated by spaces or commas; "" is every language
	Interval     time.Duration
}

// Repository is one polled index.
type Repository struct {
	URL     string       // the index URL; its normalised form is the repository's identity
	Channel snowflake.ID // 0: the module's channel
	Link    LinkMode
	PageURL string // https URL with {pkg}, for LinkPage
}

// DefaultSettings are the defaults: no repositories, so nothing is fetched.
func DefaultSettings() Settings {
	return Settings{Content: ContentAll, Interval: 5 * time.Minute}
}

// textChannels are the channels posts can go to: text and announcement (§2, §10).
func textChannels() []discord.ChannelType {
	return []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews}
}

// SettingsSpec describes the module's settings group.
func SettingsSpec() settings.Spec[Settings] {
	const repos, posts, polling = "Repositories", "Posts", "Polling"
	record := []settings.Field[Repository]{
		settings.String(fieldURL, func(r *Repository) *string { return &r.URL }, settings.Opts{
			Label: "URL", Help: "The index URL (https).", MaxLen: maxURL, NaturalKey: true,
		}),
		settings.Channel(fieldChannel, func(r *Repository) *snowflake.ID { return &r.Channel }, settings.Opts{
			Label: "Channel", Help: "Where its posts go; unset: the default channel.", ChannelTypes: textChannels(),
		}),
		settings.Enum(fieldLink, func(r *Repository) *LinkMode { return &r.Link }, []settings.Choice{
			{Value: string(LinkAPK), Label: "APK"}, {Value: string(LinkPage), Label: "Page"}, {Value: string(LinkNone), Label: "None"},
		}, settings.Opts{Label: "Link", Help: "Each line's link."}),
		settings.String(fieldPageURL, func(r *Repository) *string { return &r.PageURL }, settings.Opts{
			Label: "Page URL", Help: "https URL with {pkg} for the package name, for the page link.",
			Optional: true, MaxLen: maxURL,
		}),
	}
	return settings.Spec[Settings]{
		Name:    "extrepos",
		Module:  "extrepos",
		Title:   "Extension repositories",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Records(keyRepositories, func(s *Settings) *[]Repository { return &s.Repositories }, record, settings.Opts{
				Label: "Repositories", Help: "Mihon/Tachiyomi extension index URLs (index.min.json or index.json)",
				Section: repos, MaxItems: maxRepositories, AdminOnly: true,
			}),
			settings.Channel(keyChannel, func(s *Settings) *snowflake.ID { return &s.Channel }, settings.Opts{
				Label: "Default channel", Help: "Where posts go for repositories without a channel.", Section: posts,
				ChannelTypes: textChannels(),
			}),
			settings.Enum("content", func(s *Settings) *ContentFilter { return &s.Content }, []settings.Choice{
				{Value: string(ContentAll), Label: "All, NSFW marked 18+"},
				{Value: string(ContentHideNSFW), Label: "Hide NSFW"},
				{Value: string(ContentSafeOnly), Label: "Safe only"},
			}, settings.Opts{Label: "Content", Help: "Which extensions posts list.", Section: posts}),
			settings.String(keyLanguages, func(s *Settings) *string { return &s.Languages }, settings.Opts{
				Label: "Languages", Help: "Language codes, separated by spaces or commas; empty: every language.",
				Section: posts, Optional: true, MaxLen: maxLanguagesLen,
			}),
			settings.Duration(keyInterval, func(s *Settings) *time.Duration { return &s.Interval }, settings.Opts{
				Label: "Interval", Help: "How often each repository is checked.", Section: polling,
			}),
		},
	}
}

// Validate reports what the module can't work with, by setting key; a repository's problems are
// named by record field (repositories.2.url).
func (s Settings) Validate() error {
	errs := s.validateRepositories()
	if _, err := parseLanguages(s.Languages); err != nil {
		errs = append(errs, err)
	}
	if s.Interval < minInterval || s.Interval > maxInterval {
		errs = append(errs, core.ErrBetween(keyInterval, minInterval, maxInterval))
	}
	return errors.Join(errs...)
}

func (s Settings) validateRepositories() []error {
	var errs []error
	first := make(map[string]int, len(s.Repositories))
	for i := range s.Repositories {
		r := &s.Repositories[i]
		n := i + 1
		field := func(f string) string { return core.ItemField(keyRepositories, n, f) }
		if norm, ok := normaliseURL(r.URL); !ok {
			errs = append(errs, core.ErrNotHTTPSURL(field(fieldURL)))
		} else if m, seen := first[norm]; seen {
			errs = append(errs, core.ErrSameKey(field(fieldURL), m))
		} else {
			first[norm] = n
		}
		if r.Channel == 0 && s.Channel == 0 {
			errs = append(errs, core.ErrRequiredWithout(field(fieldChannel), keyChannel))
		}
		switch {
		case r.PageURL != "":
			if err := checkPageURL(field(fieldPageURL), r.PageURL); err != nil {
				errs = append(errs, err)
			}
		case r.Link == LinkPage:
			errs = append(errs, core.ErrRequiredWhen(field(fieldPageURL), field(fieldLink), string(LinkPage)))
		}
	}
	return errs
}

// normaliseURL is an index URL's identity: an absolute https URL with a host and no user info or
// fragment, its scheme and host lower-cased, the host's trailing dot, the default port and an
// empty query dropped, and an empty path made "/". False when raw isn't such a URL.
func normaliseURL(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Fragment != "" ||
		strings.Contains(raw, "#") {
		return "", false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return "", false
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" && port != "443" {
		host += ":" + port
	}
	u.Scheme, u.Host, u.ForceQuery = "https", host, false
	if u.Path == "" {
		u.Path, u.RawPath = "/", ""
	}
	return u.String(), true
}

// pageURLRefused are the characters page_url can't hold besides whitespace and invisible ones:
// they break out of a markdown link.
const pageURLRefused = "()<>"

// pkgMark stands in for {pkg} while page_url is parsed.
const pkgMark = "kei-pkg-mark"

// checkPageURL applies page_url's rules: free of whitespace, invisible characters (as the apk
// rule) and pageURLRefused; {pkg} its only placeholder, present and outside the host; an https
// URL with a host and no user info once {pkg} is filled in (a fragment is allowed).
func checkPageURL(key, raw string) error {
	refused := func(r rune) bool {
		return unicode.IsSpace(r) || discordfmt.Invisible(r) || strings.ContainsRune(pageURLRefused, r)
	}
	if i := strings.IndexFunc(raw, refused); i >= 0 {
		r, _ := utf8.DecodeRuneInString(raw[i:])
		shown := string(r)
		if !unicode.IsGraphic(r) || unicode.IsSpace(r) {
			shown = fmt.Sprintf("U+%04X", r)
		}
		return core.ErrForbiddenChar(key, shown)
	}
	for _, ph := range placeholder.FindAllString(raw, -1) {
		if ph != pkgPlaceholder {
			return core.ErrUnknownPlaceholder(key, ph)
		}
	}
	u, err := url.Parse(strings.ReplaceAll(raw, pkgPlaceholder, pkgMark))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil ||
		!strings.Contains(raw, pkgPlaceholder) || strings.Contains(strings.ToLower(u.Host), pkgMark) {
		return core.ErrNotPageURL(key, pkgPlaceholder)
	}
	return nil
}

// parseLanguages reads the languages setting: codes separated by spaces or commas, lower-cased,
// each once; none is every language.
func parseLanguages(s string) ([]string, error) {
	codes := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	var out []string
	for _, c := range codes {
		if !validLang(c) {
			return nil, core.ErrNotLanguage(keyLanguages, c)
		}
		c = strings.ToLower(c)
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	if len(codes) > maxLanguages {
		return nil, core.ErrAtMostItems(keyLanguages, maxLanguages)
	}
	return out, nil
}
