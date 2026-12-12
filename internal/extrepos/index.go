package extrepos

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// Limits of an index (ADR 0010 §3); the body's is maxBody.
const (
	maxPackages   = 20_000 // entries in the index, bad ones included
	maxSources    = 500    // sources kept per package
	maxBadSources = 500    // bad sources decoded per package; later ones are skipped unread
	maxText       = 100    // runes in a name or version
	maxLink       = 500    // bytes in an APK link or a source URL
	maxPkg        = 200
	maxLang       = 20
)

// Errors that make a whole index invalid.
var (
	ErrUnsupportedFormat = errors.New("unsupported format")
	ErrTooLarge          = errors.New("index over 32 MiB")
	ErrTooManyPackages   = errors.New("index over 20000 packages")
)

// Content is a package's content warning.
type Content string

// Content warnings.
const (
	ContentSafe  Content = "safe"
	ContentMixed Content = "mixed"
	ContentNSFW  Content = "nsfw"
)

// Source is one source of a package.
type Source struct {
	ID   int64
	Name string
	Lang string // lower case; "" when the index's value fails the language rule
	URL  string // "" when it fails the source URL rule (sourceURL)
}

// Package is one extension of an index, in the model both formats share.
type Package struct {
	Pkg     string
	Name    string // may be "": the post shows the pkg instead
	Code    int64
	Version string
	Langs   []string // lower case, each once, in index order; none counts as all
	Content Content
	APK     string // "" when the link fails the apk rule
	Icon    string // "" when the link fails the apk rule
	Lib     string // the extension library version; "" when it fails the lib rule
	Sources []Source
}

// BadEntries counts what an index got wrong, by kind.
type BadEntries struct {
	Pkg       int // entries skipped: not an object, pkg missing or failing its rule
	Code      int // entries with a valid pkg whose code doesn't parse
	Duplicate int // entries dropped for a repeated pkg (the one with the highest code is kept)
	Content   int // entries whose content warning is unknown, taken as nsfw
	Source    int // sources dropped: not an object, or id not an int64
	Sources   int // sources dropped unread: past maxSources kept or maxBadSources bad
}

// Index is a parsed index.
type Index struct {
	Format   int    // 1 or 2
	Name     string // the repository's name (v2), "" for v1
	Entries  int    // entries read, bad ones included
	Packages []Package
	// Unparsed lists the valid pkgs whose every entry has a code that doesn't parse: a stored
	// row keeps its values and isn't removed, a pkg not stored is skipped.
	Unparsed []string
	Bad      BadEntries
}

// Parse reads an index body. indexURL is the index's own URL, which v1's APK file names are
// relative to. Bad entries are counted, not errors; an error means the whole body is invalid:
// ErrUnsupportedFormat, ErrTooLarge, ErrTooManyPackages, or malformed JSON.
func Parse(body io.Reader, indexURL string) (Index, error) {
	r := bufio.NewReader(&capReader{r: body, left: maxBody})
	if bom, _ := r.Peek(3); bytes.Equal(bom, []byte("\xEF\xBB\xBF")) {
		_, _ = r.Discard(3) // peeked: the bytes are buffered
	}
	p := &parser{
		base:  indexDir(indexURL),
		dec:   jsontext.NewDecoder(r, decodeOpts()...),
		byPkg: map[string]*Package{},
		unset: map[string]bool{},
	}
	if err := p.parse(); err != nil {
		return Index{}, err
	}
	return p.index(), nil
}

// decodeOpts accept duplicate keys (the last wins) and invalid UTF-8 (replaced in text), so one
// bad entry doesn't make the whole index invalid.
func decodeOpts() []json.Options {
	return []json.Options{jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true)}
}

type parser struct {
	base    *url.URL // the index URL's directory; nil when the index URL isn't absolute https
	dec     *jsontext.Decoder
	format  int
	name    string
	entries int
	byPkg   map[string]*Package
	unset   map[string]bool // valid pkgs seen only with a code that doesn't parse
	bad     BadEntries
}

func (p *parser) parse() error {
	switch p.dec.PeekKind() {
	case '[':
		p.format = 1
		if err := p.array(p.v1Entry); err != nil {
			return err
		}
	case '{':
		p.format = 2
		if err := p.v2Index(); err != nil {
			return err
		}
	default:
		return ErrUnsupportedFormat
	}
	_, err := p.dec.ReadToken()
	switch {
	case errors.Is(err, io.EOF):
		return nil
	case err == nil:
		return errTrailing
	default:
		return invalid(err)
	}
}

// errTrailing is a value after the index's own.
var errTrailing = errors.New("invalid json: data after the index")

func invalid(err error) error {
	if errors.Is(err, ErrTooLarge) {
		return ErrTooLarge
	}
	return fmt.Errorf("invalid json: %w", err)
}

// array reads a JSON array one element at a time, so the body is never held whole.
func (p *parser) array(entry func(jsontext.Value)) error {
	if _, err := p.dec.ReadToken(); err != nil {
		return invalid(err)
	}
	for p.dec.PeekKind() != ']' {
		v, err := p.dec.ReadValue()
		if err != nil {
			return invalid(err)
		}
		p.entries++
		if p.entries > maxPackages {
			return ErrTooManyPackages
		}
		entry(v)
	}
	if _, err := p.dec.ReadToken(); err != nil {
		return invalid(err)
	}
	return nil
}

// v2Index reads index.json's object; only name and extensionList.extensions matter. Protobuf
// JSON leaves an empty list out, so a missing extensionList or extensions is an empty index, but
// only in an object carrying the repository's name: a bare {} or an error object is no index.
func (p *parser) v2Index() error {
	named, listed := false, false
	err := p.members(func(key string) error {
		switch key {
		case "name":
			v, err := p.dec.ReadValue()
			if err != nil {
				return invalid(err)
			}
			named = v.Kind() == '"'
			p.name = cleanText(str(v))
			return nil
		case "extensionList":
			if p.dec.PeekKind() != '{' {
				return ErrUnsupportedFormat
			}
			return p.members(func(key string) error {
				if key != "extensions" {
					return p.skip()
				}
				if p.dec.PeekKind() != '[' {
					return ErrUnsupportedFormat
				}
				listed = true
				return p.array(p.v2Entry)
			})
		default:
			return p.skip()
		}
	})
	if err == nil && !named && !listed {
		return ErrUnsupportedFormat
	}
	return err
}

// members reads the object the decoder is at, calling member with each key while the decoder
// is at that key's value; member must consume the value.
func (p *parser) members(member func(key string) error) error {
	if _, err := p.dec.ReadToken(); err != nil {
		return invalid(err)
	}
	for p.dec.PeekKind() != '}' {
		tok, err := p.dec.ReadToken()
		if err != nil {
			return invalid(err)
		}
		if err := member(tok.String()); err != nil {
			return err
		}
	}
	if _, err := p.dec.ReadToken(); err != nil {
		return invalid(err)
	}
	return nil
}

func (p *parser) skip() error {
	if err := p.dec.SkipValue(); err != nil {
		return invalid(err)
	}
	return nil
}

type v1Entry struct {
	Name    jsontext.Value `json:"name"`
	Pkg     jsontext.Value `json:"pkg"`
	APK     jsontext.Value `json:"apk"`
	Lang    jsontext.Value `json:"lang"`
	Code    jsontext.Value `json:"code"`
	Version jsontext.Value `json:"version"`
	NSFW    jsontext.Value `json:"nsfw"`
	Sources jsontext.Value `json:"sources"`
}

type v1Source struct {
	ID      jsontext.Value `json:"id"`
	Name    jsontext.Value `json:"name"`
	Lang    jsontext.Value `json:"lang"`
	BaseURL jsontext.Value `json:"baseUrl"`
}

func (p *parser) v1Entry(v jsontext.Value) {
	var e v1Entry
	if !decodeObject(v, &e) {
		p.bad.Pkg++
		return
	}
	pkg := Package{Pkg: str(e.Pkg), Name: cleanText(str(e.Name)), Version: cleanText(str(e.Version)), Content: ContentSafe}
	if n, ok := parseInt(e.NSFW); ok && n == 1 {
		pkg.Content = ContentNSFW
	}
	pkg.APK = p.v1Link(str(e.APK))
	pkg.Icon = p.v1Icon(pkg.Pkg)
	pkg.Lib = v1Lib(pkg.Version)
	pkg.Sources = p.sources(e.Sources, func(raw jsontext.Value) (Source, bool) {
		var s v1Source
		if !decodeObject(raw, &s) {
			return Source{}, false
		}
		return newSource(s.ID, s.Name, s.Lang, s.BaseURL)
	})
	pkg.Langs = langs(str(e.Lang), pkg.Sources)
	p.add(pkg, e.Code, true)
}

type v2Entry struct {
	Name           jsontext.Value `json:"name"`
	PackageName    jsontext.Value `json:"packageName"`
	Resources      jsontext.Value `json:"resources"`
	VersionCode    jsontext.Value `json:"versionCode"`
	VersionName    jsontext.Value `json:"versionName"`
	ContentWarning jsontext.Value `json:"contentWarning"`
	ExtensionLib   jsontext.Value `json:"extensionLib"`
	Sources        jsontext.Value `json:"sources"`
}

type v2Resources struct {
	APKURL  jsontext.Value `json:"apkUrl"`
	IconURL jsontext.Value `json:"iconUrl"`
}

type v2Source struct {
	ID       jsontext.Value `json:"id"`
	Name     jsontext.Value `json:"name"`
	Language jsontext.Value `json:"language"`
	HomeURL  jsontext.Value `json:"homeUrl"`
}

func (p *parser) v2Entry(v jsontext.Value) {
	var e v2Entry
	if !decodeObject(v, &e) {
		p.bad.Pkg++
		return
	}
	var res v2Resources
	decodeObject(e.Resources, &res)
	content, known := v2Content(str(e.ContentWarning))
	pkg := Package{
		Pkg:     str(e.PackageName),
		Name:    cleanText(str(e.Name)),
		Version: cleanText(str(e.VersionName)),
		Content: content,
		APK:     link(str(res.APKURL)),
		Icon:    link(str(res.IconURL)),
		Lib:     lib(str(e.ExtensionLib)),
	}
	pkg.Sources = p.sources(e.Sources, func(raw jsontext.Value) (Source, bool) {
		var s v2Source
		if !decodeObject(raw, &s) {
			return Source{}, false
		}
		return newSource(s.ID, s.Name, s.Language, s.HomeURL)
	})
	pkg.Langs = langs("", pkg.Sources)
	p.add(pkg, e.VersionCode, known)
}

// decodeObject decodes a JSON object into a struct of raw members; false when v isn't one.
func decodeObject(v jsontext.Value, into any) bool {
	return v.Kind() == '{' && json.Unmarshal(v, into, decodeOpts()...) == nil
}

// v2Content maps a content warning; an unknown one (missing, a number, a new name) fails closed
// as nsfw, reported by known.
func v2Content(s string) (c Content, known bool) {
	switch s {
	case "CONTENT_WARNING_SAFE":
		return ContentSafe, true
	case "CONTENT_WARNING_MIXED":
		return ContentMixed, true
	case "CONTENT_WARNING_NSFW":
		return ContentNSFW, true
	default:
		return ContentNSFW, false
	}
}

// sources walks a sources array one element at a time: at most maxSources kept and maxBadSources
// bad ones decoded, the rest skipped and counted without being decoded.
func (p *parser) sources(raw jsontext.Value, decode func(jsontext.Value) (Source, bool)) []Source {
	if raw.Kind() != '[' {
		return nil
	}
	dec := jsontext.NewDecoder(bytes.NewReader(raw), decodeOpts()...)
	if _, err := dec.ReadToken(); err != nil {
		return nil
	}
	var out []Source
	bad := 0
	for dec.PeekKind() != ']' {
		if len(out) == maxSources || bad == maxBadSources {
			if dec.SkipValue() != nil {
				break
			}
			p.bad.Sources++
			continue
		}
		v, err := dec.ReadValue()
		if err != nil {
			break
		}
		s, ok := decode(v)
		if !ok {
			bad++
			p.bad.Source++
			continue
		}
		out = append(out, s)
	}
	return out
}

// newSource applies the source rules; false when the id isn't an int64.
func newSource(rawID, name, lang, home jsontext.Value) (Source, bool) {
	id, ok := parseInt(rawID)
	if !ok {
		return Source{}, false
	}
	l := strings.ToLower(str(lang))
	if !validLang(l) {
		l = ""
	}
	return Source{ID: id, Name: cleanText(str(name)), Lang: l, URL: sourceURL(str(home))}, true
}

// add applies the pkg and code rules: a bad pkg skips the entry, a repeated pkg keeps its highest
// code, and a pkg seen only with codes that don't parse is listed as unparsed. knownContent
// false counts an unknown content warning, once the pkg is valid.
func (p *parser) add(pkg Package, rawCode jsontext.Value, knownContent bool) {
	if !validPkg(pkg.Pkg) {
		p.bad.Pkg++
		return
	}
	if !knownContent {
		p.bad.Content++
	}
	code, ok := parseInt(rawCode)
	if !ok {
		p.bad.Code++
		if p.byPkg[pkg.Pkg] == nil {
			p.unset[pkg.Pkg] = true
		}
		return
	}
	pkg.Code = code
	delete(p.unset, pkg.Pkg)
	prev := p.byPkg[pkg.Pkg]
	if prev != nil {
		p.bad.Duplicate++
		if prev.Code >= code {
			return
		}
	}
	p.byPkg[pkg.Pkg] = &pkg
}

func (p *parser) index() Index {
	idx := Index{Format: p.format, Name: p.name, Entries: p.entries, Bad: p.bad}
	for _, pkg := range p.byPkg {
		idx.Packages = append(idx.Packages, *pkg)
	}
	slices.SortFunc(idx.Packages, func(a, b Package) int { return cmp.Compare(a.Pkg, b.Pkg) })
	for pkg := range p.unset {
		idx.Unparsed = append(idx.Unparsed, pkg)
	}
	slices.Sort(idx.Unparsed)
	return idx
}

// indexDir is the index URL's directory, which v1's apk/ and icon/ resolve against.
func indexDir(indexURL string) *url.URL {
	u, err := url.Parse(indexURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil
	}
	return u.ResolveReference(&url.URL{Path: "./"})
}

// v1Link joins a v1 APK file name to the index's apk/ directory.
func (p *parser) v1Link(name string) string {
	if p.base == nil || !validAPKName(name) {
		return ""
	}
	return link(p.base.ResolveReference(&url.URL{Path: "apk/" + name}).String())
}

// v1Icon is a v1 package's icon: the index's icon/ directory plus pkg.png (ADR 0011). pkg must
// already pass its rule, which keeps it a plain file name.
func (p *parser) v1Icon(pkg string) string {
	if p.base == nil || !validPkg(pkg) {
		return ""
	}
	return link(p.base.ResolveReference(&url.URL{Path: "icon/" + pkg + ".png"}).String())
}

// v1Lib is the extension library version a v1 display version carries: the version without its
// last dot segment, when it has two or more ("1.4.33" → "1.4", "14.33" → "14").
func v1Lib(version string) string {
	i := strings.LastIndexByte(version, '.')
	if i < 0 {
		return ""
	}
	return lib(version[:i])
}

// lib applies the lib rule, [0-9]{1,3}(\.[0-9]{1,3}){0,2}: s, or "" when it fails.
func lib(s string) string {
	parts := strings.Split(s, ".")
	if len(parts) > 3 {
		return ""
	}
	for _, part := range parts {
		if len(part) < 1 || len(part) > 3 || strings.Trim(part, "0123456789") != "" {
			return ""
		}
	}
	return s
}

// link applies the apk rule: at most maxLink bytes of valid UTF-8, an absolute https URL with a
// hostname and no user info, and nothing that breaks out of a markdown link or hides in a line
// (whitespace, invisible characters, parentheses, angle brackets). It returns "" otherwise.
func link(s string) string {
	if !plainURL(s) || strings.ContainsAny(s, "()<>") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	return s
}

// sourceURL is the source URL rule: kept when plainURL holds, else "". It is stored for a later
// lookup, never rendered as a link by this ADR.
func sourceURL(s string) string {
	if !plainURL(s) {
		return ""
	}
	return s
}

// plainURL reports whether s is at most maxLink bytes of valid UTF-8 with no whitespace and no
// invisible characters.
func plainURL(s string) bool {
	return len(s) <= maxLink && utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || invisible(r)
	})
}

// invisible is what the text rule strips: control (Cc), format (Cf) and line and paragraph
// separators (Zl, Zp), except the zero-width joiner and non-joiner that emoji and some scripts
// need.
func invisible(r rune) bool {
	if r == '‌' || r == '‍' {
		return false
	}
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
}

// cleanText applies the text rule to names and versions: valid UTF-8, whitespace (tabs and line
// breaks included) collapsed to single spaces, invisible characters stripped, trimmed, at most
// maxText runes.
func cleanText(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case invisible(r):
			return -1
		default:
			return r
		}
	}, strings.ToValidUTF8(s, "�"))
	s = strings.Join(strings.Fields(s), " ")
	cut := discordfmt.Truncate(s, maxText)
	if base, ok := strings.CutSuffix(cut, "…"); ok && cut != s {
		cut = strings.TrimSpace(base) + "…"
	}
	return cut
}

// langs is a package's languages: its own (v1) then its kept sources', lower-cased, dropping
// those failing the language rule and repeats.
func langs(own string, sources []Source) []string {
	var out []string
	add := func(l string) {
		l = strings.ToLower(l)
		if validLang(l) && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	add(own)
	for i := range sources {
		add(sources[i].Lang)
	}
	return out
}

// str is v's string value, "" when v isn't a JSON string.
func str(v jsontext.Value) string {
	var s string
	if v.Kind() != '"' || json.Unmarshal(v, &s, decodeOpts()...) != nil {
		return ""
	}
	return s
}

// parseInt reads an int64 written as a JSON integer or, as protobuf JSON writes int64, a
// decimal string.
func parseInt(v jsontext.Value) (int64, bool) {
	var s string
	switch v.Kind() {
	case '0':
		s = string(v)
	case '"':
		s = str(v)
	default:
		return 0, false
	}
	if s == "" || s[0] == '+' {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// validPkg is the pkg rule: [A-Za-z0-9_.]{1,200}.
func validPkg(s string) bool {
	return len(s) >= 1 && len(s) <= maxPkg && !strings.ContainsFunc(s, func(r rune) bool {
		return !isAlnum(r) && r != '_' && r != '.'
	})
}

// validLang is the language rule: [A-Za-z0-9-]{1,20}.
func validLang(s string) bool {
	return len(s) >= 1 && len(s) <= maxLang && !strings.ContainsFunc(s, func(r rune) bool {
		return !isAlnum(r) && r != '-'
	})
}

// validAPKName is v1's file name rule: [A-Za-z0-9._+-]+\.apk.
func validAPKName(s string) bool {
	stem, ok := strings.CutSuffix(s, ".apk")
	return ok && stem != "" && !strings.ContainsFunc(stem, func(r rune) bool {
		return !isAlnum(r) && !strings.ContainsRune("._+-", r)
	})
}

func isAlnum(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}

// capReader reads at most left bytes; a read past them fails with ErrTooLarge.
type capReader struct {
	r    io.Reader
	left int64
}

func (c *capReader) Read(b []byte) (int, error) {
	if c.left < 0 {
		return 0, ErrTooLarge
	}
	if int64(len(b)) > c.left+1 {
		b = b[:c.left+1]
	}
	n, err := c.r.Read(b)
	c.left -= int64(n)
	if c.left < 0 {
		return n, ErrTooLarge
	}
	return n, err //nolint:wrapcheck // an io.Reader passes its source's errors on as they are
}
