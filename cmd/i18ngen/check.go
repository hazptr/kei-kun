package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/feature/plural"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/msgfmt"
)

// The catalog checks of ADR 0007 §9 that generation doesn't make: English metadata, each
// translation against English, length limits and markup. checkTree runs them after the
// runtime's loader (i18n.Load) has accepted the catalogs, so every message here parses.

// discordMax is Discord's limit on a command, option or choice description and a choice name.
const discordMax = 100

// enMessage is an English message as the checks read it.
type enMessage struct {
	key     string
	pattern string
	msg     *msgfmt.Message
	kinds   map[string][]msgfmt.Kind // each placeholder's kinds in the pattern
	cases   map[string][]string      // each select's case keys, sorted
	types   map[string]string        // the declared placeholder types
	limit   int                      // x-max, or Discord's for an x-discord message; 0 for none
	example map[string]any           // the example's arguments; nil when there is none
}

// translation is one translated message.
type translation struct {
	file, key, pattern string
	msg                *msgfmt.Message
	en                 *enMessage
}

// checker collects the findings of the catalog checks.
type checker struct {
	fsys    fs.FS
	english map[string]*enMessage                 // by ID
	byTag   map[string]map[string]*msgfmt.Message // locale → ID → message
	forms   map[string]map[string]bool            // locale → its plural categories
	errs    []error
}

func (c *checker) errorf(format string, args ...any) {
	c.errs = append(c.errs, fmt.Errorf(format, args...))
}

// loadCatalogs reads locales/ with the bot's own loader, so the check accepts what the bot
// starts with: the manifest, JSON, keys, every message parsing, @@locale.
func loadCatalogs(fsys fs.FS) (*i18n.Catalog, error) {
	sub, err := fs.Sub(fsys, "locales")
	if err != nil {
		return nil, fmt.Errorf("locales: %w", err)
	}
	cat, err := i18n.Load(sub)
	if err != nil {
		lines := strings.Split(err.Error(), "\n")
		for i, l := range lines {
			lines[i] = "locales: " + l
		}
		return nil, errors.Join(append([]error{errors.New(strings.Join(lines, "\n"))}, apostropheHints(fsys)...)...)
	}
	return cat, nil
}

// apostropheHints are the apostrophe findings on the messages that don't parse, in every
// locale's files: an elision before a plural's "#" ("l'# copie") quotes the rest of the case,
// so the loader reports only that the message doesn't parse.
func apostropheHints(fsys fs.FS) []error {
	files, _ := fs.Glob(fsys, "locales/*/*.json")
	var errs []error
	for _, file := range files {
		data, err := fs.ReadFile(fsys, file)
		if err != nil {
			continue
		}
		var members map[string]jsontext.Value
		if json.Unmarshal(data, &members) != nil {
			continue
		}
		for _, key := range messageKeys(members) {
			var pattern string
			if json.Unmarshal(members[key], &pattern) != nil {
				continue
			}
			if _, err := msgfmt.Parse(pattern); err == nil {
				continue
			}
			for _, p := range apostropheProblems(pattern) {
				errs = append(errs, fmt.Errorf("%s: %s: %s", file, key, p))
			}
		}
	}
	return errs
}

// checkCatalogs runs the catalog checks on the loaded catalogs and writes each translation's
// coverage (missing messages per locale and namespace) to out. Findings are joined.
func checkCatalogs(fsys fs.FS, cat *i18n.Catalog, out io.Writer) error {
	c := &checker{
		fsys: fsys, english: map[string]*enMessage{},
		byTag: map[string]map[string]*msgfmt.Message{}, forms: map[string]map[string]bool{},
	}
	shipped := map[string]bool{}
	for _, l := range cat.Locales() {
		shipped[l.Tag.String()] = true
	}
	c.strayLocales(shipped)
	c.checkEnglish(c.readEnglish())
	for _, l := range cat.Locales() {
		if tag := l.Tag.String(); tag != "en" {
			c.checkTranslations(tag, c.readLocale(tag, out))
		}
	}
	return errors.Join(c.errs...)
}

// strayLocales reports a locale directory the manifest doesn't list: the bot wouldn't load it.
func (c *checker) strayLocales(shipped map[string]bool) {
	entries, err := fs.ReadDir(c.fsys, "locales")
	if err != nil {
		c.errorf("locales: %w", err)
		return
	}
	for _, e := range entries {
		if e.IsDir() && !shipped[e.Name()] {
			c.errorf("locales/%s: not in locales/locales.json", e.Name())
		}
	}
}

// readMembers reads a catalog file's members; the loader has accepted it.
func (c *checker) readMembers(file string) map[string]jsontext.Value {
	data, err := fs.ReadFile(c.fsys, file)
	if err != nil {
		c.errorf("read %s: %w", file, err)
		return nil
	}
	var members map[string]jsontext.Value
	if err := json.Unmarshal(data, &members); err != nil {
		c.errorf("%s: %w", file, err)
		return nil
	}
	return members
}

// messageKeys are a file's message keys (not metadata), sorted.
func messageKeys(members map[string]jsontext.Value) []string {
	var keys []string
	for _, k := range slices.Sorted(maps.Keys(members)) {
		if !strings.HasPrefix(k, "@") {
			keys = append(keys, k)
		}
	}
	return keys
}

// englishFile is one English catalog file.
type englishFile struct {
	file, ns, owner string
	members         map[string]jsontext.Value
}

// readEnglish reads every English message, so the checks can render common.quoted, and returns
// the files.
func (c *checker) readEnglish() []englishFile {
	files, err := fs.Glob(c.fsys, "locales/en/*.json")
	if err != nil {
		c.errorf("list English catalogs: %w", err)
		return nil
	}
	c.byTag["en"] = map[string]*msgfmt.Message{}
	out := make([]englishFile, 0, len(files))
	for _, file := range files {
		f := englishFile{file: file, ns: strings.TrimSuffix(path.Base(file), ".json"), members: c.readMembers(file)}
		_ = json.Unmarshal(f.members["@@x-owner"], &f.owner)
		for _, key := range messageKeys(f.members) {
			var pattern string
			_ = json.Unmarshal(f.members[key], &pattern)
			msg, err := msgfmt.Parse(pattern)
			if err != nil {
				continue // the loader reported it
			}
			c.byTag["en"][f.ns+"."+key] = msg
			c.english[f.ns+"."+key] = newEnMessage(key, pattern, msg)
		}
		out = append(out, f)
	}
	return out
}

func newEnMessage(key, pattern string, msg *msgfmt.Message) *enMessage {
	m := &enMessage{key: key, pattern: pattern, msg: msg, types: map[string]string{}}
	m.kinds, m.cases = placeholderKinds(msg)
	return m
}

// placeholderKinds are each placeholder's kinds in msg and each select's case keys (of every
// select of the name), sorted.
func placeholderKinds(msg *msgfmt.Message) (kinds map[string][]msgfmt.Kind, cases map[string][]string) {
	kinds, cases = map[string][]msgfmt.Kind{}, map[string][]string{}
	for _, ph := range msg.Placeholders() {
		if !slices.Contains(kinds[ph.Name], ph.Kind) {
			kinds[ph.Name] = append(kinds[ph.Name], ph.Kind)
		}
		if ph.Kind != msgfmt.Select {
			continue
		}
		for _, k := range ph.Cases {
			if !slices.Contains(cases[ph.Name], k) {
				cases[ph.Name] = append(cases[ph.Name], k)
			}
		}
		slices.Sort(cases[ph.Name])
	}
	return kinds, cases
}

// checkEnglish checks every English message: its metadata, the placeholders of messages that
// get no accessor (generation checks the others), web owners, apostrophes, plural categories,
// markup across cases and limits.
func (c *checker) checkEnglish(files []englishFile) {
	for _, f := range files {
		web := strings.HasPrefix(f.ns, "web-")
		if web {
			if info, err := fs.Stat(c.fsys, f.owner); err != nil || !info.IsDir() {
				c.errorf("%s: owner %s: not a directory", f.file, f.owner)
			}
		}
		for _, key := range messageKeys(f.members) {
			if m := c.english[f.ns+"."+key]; m != nil {
				c.checkEnglishMessage(f, m, web)
			}
		}
		for _, key := range slices.Sorted(maps.Keys(f.members)) {
			if name, ok := strings.CutPrefix(key, "@"); ok && !strings.HasPrefix(name, "@") && f.members[name] == nil {
				c.errorf("%s: %s: metadata of no message", f.file, key)
			}
		}
	}
}

// metadataMembers are the members a message's "@key" object may have (ADR 0007 §5).
const metadataMembers = "description, placeholders, x-max, x-discord, example"

func (c *checker) checkEnglishMessage(f englishFile, m *enMessage, web bool) {
	if web || m.key == "settings" || strings.HasPrefix(m.key, "settings.") {
		if _, err := readMessage(m.key, f.members, f.owner, web); err != nil {
			c.errorf("%s: %s: %w", f.file, m.key, err)
		}
	}
	for _, problem := range c.englishProblems(m, f.members["@"+m.key]) {
		c.errorf("%s: %s: %s", f.file, m.key, problem)
	}
}

// englishProblems are the findings on one English message.
func (c *checker) englishProblems(m *enMessage, rawMeta jsontext.Value) []string {
	var meta map[string]jsontext.Value
	_ = json.Unmarshal(rawMeta, &meta)
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(meta)) {
		if !slices.Contains(strings.Split(metadataMembers, ", "), name) {
			problems = append(problems, fmt.Sprintf("unknown metadata %q (%s)", name, metadataMembers))
		}
	}
	var desc string
	if raw, ok := meta["description"]; !ok || json.Unmarshal(raw, &desc) != nil || strings.TrimSpace(desc) == "" {
		problems = append(problems, "no description")
	}
	if raw, ok := meta["placeholders"]; ok {
		var decls map[string]struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(raw, &decls) // generation reports a malformed one
		for name, d := range decls {
			m.types[name] = d.Type
		}
	}
	problems = append(problems, m.readLimit(meta)...)
	problems = append(problems, m.readExample(meta)...)
	problems = append(problems, c.pluralProblems(m.msg, "en")...)
	problems = append(problems, apostropheProblems(m.pattern)...)
	if _, complete := i18n.Variants(m.msg, language.English); !complete {
		problems = append(problems, fmt.Sprintf("more than %d combinations of cases; markup checked in the first %d", maxVariants, maxVariants))
	}
	for _, word := range i18n.MarkupAcrossCases(m.msg) {
		problems = append(problems, fmt.Sprintf("markup crosses a plural's or select's cases: %q; keep it inside each case", word))
	}
	return append(problems, c.limitProblems("en", m, m.msg)...)
}

// readLimit reads x-max and x-discord: a positive integer, and "description" or "choice" under
// Discord's limit.
func (m *enMessage) readLimit(meta map[string]jsontext.Value) []string {
	var problems []string
	if raw, ok := meta["x-max"]; ok {
		if json.Unmarshal(raw, &m.limit) != nil || m.limit <= 0 {
			problems = append(problems, "x-max must be a positive integer")
			m.limit = 0
		}
	}
	raw, ok := meta["x-discord"]
	if !ok {
		return problems
	}
	var kind string
	if json.Unmarshal(raw, &kind) != nil || (kind != "description" && kind != "choice") {
		return append(problems, `x-discord must be "description" or "choice"`)
	}
	switch {
	case m.limit == 0:
		m.limit = discordMax
	case m.limit > discordMax:
		problems = append(problems, fmt.Sprintf("x-max %d is over Discord's %d for a %s", m.limit, discordMax, kind))
		m.limit = discordMax
	}
	return problems
}

// readExample reads the example: an object giving each placeholder a value of its type (a
// number for int and num, a string otherwise), required when the message has placeholders and
// a limit.
func (m *enMessage) readExample(meta map[string]jsontext.Value) []string {
	raw, ok := meta["example"]
	if !ok {
		if len(m.kinds) > 0 && m.limit > 0 {
			return []string{"a message with placeholders and a limit needs an example"}
		}
		return nil
	}
	var values map[string]jsontext.Value
	if err := json.Unmarshal(raw, &values); err != nil {
		return []string{"example must be an object of the placeholders' values"}
	}
	var problems []string
	m.example = map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(m.kinds)) {
		v, ok := values[name]
		if !ok {
			problems = append(problems, fmt.Sprintf("example: no value for %s", name))
			continue
		}
		value, err := exampleValue(v, m.types[name])
		if err != nil {
			problems = append(problems, fmt.Sprintf("example: %s: %v", name, err))
			continue
		}
		m.example[name] = value
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if _, ok := m.kinds[name]; !ok {
			problems = append(problems, fmt.Sprintf("example: %s is not a placeholder", name))
		}
	}
	return problems
}

// exampleValue is an example's value for a placeholder of type typ.
func exampleValue(raw jsontext.Value, typ string) (any, error) {
	switch typ {
	case "int", "ID", "Size":
		var n int64
		if json.Unmarshal(raw, &n) != nil {
			return nil, fmt.Errorf("want an integer for %s", typ)
		}
		if typ == "Size" {
			// Measured in English's units and digits, as a Duration example is.
			return core.Size(n).English(), nil
		}
		return n, nil
	case "num":
		var f float64
		if json.Unmarshal(raw, &f) != nil {
			return nil, errors.New("want a number for num")
		}
		return f, nil
	default:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, fmt.Errorf("want a string for %s", typ)
		}
		return quotedValue{text: s, quoted: typ == "Quoted"}, nil
	}
}

// quotedValue is a string example; a Quoted one renders through the locale's common.quoted.
type quotedValue struct {
	text   string
	quoted bool
}

// readLocale reads the translations of tag, reporting files and keys English lacks, and writes
// the locale's coverage to out.
func (c *checker) readLocale(tag string, out io.Writer) []translation {
	files, err := fs.Glob(c.fsys, "locales/"+tag+"/*.json")
	if err != nil {
		c.errorf("list locale %s: %w", tag, err)
		return nil
	}
	c.byTag[tag] = map[string]*msgfmt.Message{}
	var ts []translation
	for _, file := range files {
		ns := strings.TrimSuffix(path.Base(file), ".json")
		if _, err := fs.Stat(c.fsys, "locales/en/"+ns+".json"); err != nil {
			c.errorf("%s: no English namespace %s (locales/en/%s.json)", file, ns, ns)
			continue
		}
		members := c.readMembers(file)
		for _, key := range slices.Sorted(maps.Keys(members)) {
			if strings.HasPrefix(key, "@") && key != "@@locale" {
				c.errorf("%s: %s: metadata in a translation; only English has it", file, key)
			}
		}
		for _, key := range messageKeys(members) {
			var pattern string
			_ = json.Unmarshal(members[key], &pattern)
			en := c.english[ns+"."+key]
			switch {
			case en == nil:
				c.errorf("%s: %s: not in English", file, key)
				continue
			case pattern == "":
				continue // not translated yet
			}
			msg, err := msgfmt.Parse(pattern)
			if err != nil {
				continue // the loader reported it
			}
			c.byTag[tag][ns+"."+key] = msg
			ts = append(ts, translation{file: file, key: key, pattern: pattern, msg: msg, en: en})
		}
	}
	c.coverage(tag, out)
	return ts
}

// coverage writes, per namespace of English, the messages tag lacks, or only their number when
// it has none.
func (c *checker) coverage(tag string, out io.Writer) {
	missing := map[string][]string{}
	total := map[string]int{}
	for _, id := range slices.Sorted(maps.Keys(c.english)) {
		ns, key, _ := strings.Cut(id, ".")
		total[ns]++
		if c.byTag[tag][id] == nil {
			missing[ns] = append(missing[ns], key)
		}
	}
	for _, ns := range slices.Sorted(maps.Keys(missing)) {
		keys := missing[ns]
		if len(keys) == total[ns] {
			_, _ = fmt.Fprintf(out, "i18ngen: coverage: %s/%s.json: none of %d translated\n", tag, ns, total[ns])
			continue
		}
		_, _ = fmt.Fprintf(out, "i18ngen: coverage: %s/%s.json: %d of %d translated; missing: %s\n",
			tag, ns, total[ns]-len(keys), total[ns], strings.Join(keys, ", "))
	}
}

// checkTranslations checks each translation of tag against its English message.
func (c *checker) checkTranslations(tag string, ts []translation) {
	for _, t := range ts {
		problems := placeholderProblems(t.en, t.msg)
		problems = append(problems, c.pluralProblems(t.msg, tag)...)
		problems = append(problems, markupProblems(t.en.msg, t.msg, tag)...)
		problems = append(problems, c.limitProblems(tag, t.en, t.msg)...)
		problems = append(problems, apostropheProblems(t.pattern)...)
		for _, p := range problems {
			c.errorf("%s: %s: %s", t.file, t.key, p)
		}
	}
}

// pluralProblems are the findings on a message's plurals in tag: categories the locale lacks.
func (c *checker) pluralProblems(msg *msgfmt.Message, tag string) []string {
	forms, ok := c.forms[tag]
	if !ok {
		forms = pluralForms(language.Make(tag))
		c.forms[tag] = forms
	}
	var problems []string
	for _, ph := range msg.Placeholders() {
		if ph.Kind != msgfmt.Plural {
			continue
		}
		for _, k := range ph.Cases {
			if !strings.HasPrefix(k, "=") && !forms[k] {
				problems = append(problems, fmt.Sprintf("plural %s: %s is not a plural category of %s", ph.Name, k, tag))
			}
		}
	}
	return problems
}

// placeholderProblems compares a translation's placeholders with English's: the same names, the
// same kinds (an int or num placeholder may move between plain, number and plural, but a plural
// doesn't become plain), and a select's cases as English's.
func placeholderProblems(en *enMessage, msg *msgfmt.Message) []string {
	kinds, cases := placeholderKinds(msg)
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(en.kinds)) {
		if _, ok := kinds[name]; !ok {
			problems = append(problems, fmt.Sprintf("placeholder %s is missing", name))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(kinds)) {
		want, ok := en.kinds[name]
		if !ok {
			problems = append(problems, fmt.Sprintf("placeholder %s is not in English", name))
			continue
		}
		for _, k := range kinds[name] {
			if !kindAllowed(k, want, en.types[name]) {
				problems = append(problems, fmt.Sprintf("placeholder %s is a %s; English has %s", name, kindWord(k), kindWords(want)))
			}
		}
		if got, ok := cases[name]; ok && en.cases[name] != nil && !slices.Equal(got, en.cases[name]) {
			problems = append(problems, fmt.Sprintf("select %s has cases %s; English has %s",
				name, strings.Join(got, " "), strings.Join(en.cases[name], " ")))
		}
	}
	return problems
}

// kindAllowed reports whether a translation may use a placeholder English uses as want (of
// type typ) as k: as English does, or, for an int or num, as any of plain, number and plural,
// except a plural of English's written plain (its cases' words would be lost). A select stays a
// select, and nothing else becomes one.
func kindAllowed(k msgfmt.Kind, want []msgfmt.Kind, typ string) bool {
	switch {
	case slices.Contains(want, k):
		return true
	case k == msgfmt.Select || slices.Contains(want, msgfmt.Select) || (typ != "int" && typ != "num"):
		return false
	default:
		return k != msgfmt.Plain || !slices.Contains(want, msgfmt.Plural)
	}
}

func kindWord(k msgfmt.Kind) string {
	if k == msgfmt.Plain {
		return "plain placeholder"
	}
	return kindName(k)
}

func kindWords(ks []msgfmt.Kind) string {
	words := make([]string, len(ks))
	for i, k := range ks {
		words[i] = "a " + kindWord(k)
	}
	return strings.Join(words, " and ")
}

// pluralForms are the plural categories x/text gives tag's language, "other" always, and
// "many" for French, Spanish, Portuguese and Italian, which the browser's newer CLDR has
// (ADR 0007 §4).
func pluralForms(tag language.Tag) map[string]bool {
	forms := map[string]bool{"other": true}
	ints := make([]int, 0, 205)
	for i := range 201 {
		ints = append(ints, i)
	}
	ints = append(ints, 1000, 10_000, 100_000, 1_000_000)
	for _, i := range ints {
		forms[formName(plural.Cardinal.MatchPlural(tag, i, 0, 0, 0, 0))] = true
	}
	// Decimals with one and two fraction digits: v digits shown, f their value, w and t the
	// same without trailing zeros.
	for i := range 111 {
		for f := range 100 {
			v, t, w := 2, f, 2
			for w > 0 && t%10 == 0 {
				t, w = t/10, w-1
			}
			forms[formName(plural.Cardinal.MatchPlural(tag, i, v, w, f, t))] = true
			if f < 10 {
				forms[formName(plural.Cardinal.MatchPlural(tag, i, 1, min(w, 1), f, f))] = true
			}
		}
	}
	if base, _ := tag.Base(); slices.Contains([]string{"fr", "es", "pt", "it"}, base.String()) {
		forms["many"] = true
	}
	return forms
}

func formName(f plural.Form) string {
	switch f {
	case plural.Zero:
		return "zero"
	case plural.One:
		return "one"
	case plural.Two:
		return "two"
	case plural.Few:
		return "few"
	case plural.Many:
		return "many"
	default:
		return "other"
	}
}

// markupProblems compares the Discord markup of a translation, in tag, with English's (ADR
// 0007 §9): a translation can't add or drop a ping, a timestamp, a code span or a link. Overall
// the markup is English's; then case by case, each rendering's markup is that of some rendering
// of English and the other way round, so a mention dropped from one plural case, or an
// @everyone added to a case English keeps clean, is found too.
func markupProblems(en, msg *msgfmt.Message, tag string) []string {
	want, _ := markupOf(en, language.English) // English's own truncation is reported on English
	got, complete := markupOf(msg, language.Make(tag))
	var problems []string
	if !complete {
		problems = append(problems, fmt.Sprintf("more than %d combinations of cases; markup checked in the first %d", maxVariants, maxVariants))
	}
	wantAll, gotAll := markupUnion(want), markupUnion(got)
	for _, tok := range slices.Sorted(maps.Keys(gotAll)) {
		if !wantAll[tok] {
			problems = append(problems, fmt.Sprintf("markup %s is not in English", tok))
		}
	}
	for _, tok := range slices.Sorted(maps.Keys(wantAll)) {
		if !gotAll[tok] {
			problems = append(problems, fmt.Sprintf("markup %s of English is missing", tok))
		}
	}
	if len(problems) > 0 {
		return problems
	}
	for _, c := range slices.Sorted(maps.Keys(got)) {
		if !want[c] {
			problems = append(problems, fmt.Sprintf("a case has markup %s, as no case of English has", c))
		}
	}
	for _, c := range slices.Sorted(maps.Keys(want)) {
		if !got[c] {
			problems = append(problems, fmt.Sprintf("English has a case with markup %s, as no case here has", c))
		}
	}
	return problems
}

// maxVariants is i18n.Variants' cap on the argument sets it returns.
const maxVariants = 1024

// markupOf is the markup of each rendering of msg in tag (i18n.Variants), each set of tokens
// joined by spaces ("none" for no markup), with each placeholder used only plainly rendered as its
// name ("<@{user}>") and a link without the sentence punctuation after it, as Discord reads it.
// complete is false when Variants returned only its first sets.
func markupOf(msg *msgfmt.Message, tag language.Tag) (cases map[string]bool, complete bool) {
	kinds, _ := placeholderKinds(msg)
	locale := msgfmt.NewLocale(tag)
	braces := strings.NewReplacer(string(i18n.ArgStart), "{", string(i18n.ArgEnd), "}")
	sets, complete := i18n.Variants(msg, tag)
	cases = map[string]bool{}
	for _, args := range sets {
		args = slices.Clone(args)
		for i, a := range args {
			if slices.Equal(kinds[a.Name], []msgfmt.Kind{msgfmt.Plain}) {
				args[i].Value = string(i18n.ArgStart) + a.Name + string(i18n.ArgEnd)
			}
		}
		var toks []string
		for _, tok := range i18n.Markup(locale.Format(msg, args)) {
			tok = braces.Replace(tok)
			if strings.HasPrefix(tok, "http") {
				tok = strings.TrimRight(tok, ".,;:!?'\"")
			}
			if !slices.Contains(toks, tok) {
				toks = append(toks, tok)
			}
		}
		slices.Sort(toks)
		if len(toks) == 0 {
			toks = []string{"none"}
		}
		cases[strings.Join(toks, " ")] = true
	}
	return cases, complete
}

// markupUnion is every token of the renderings' markup.
func markupUnion(cases map[string]bool) map[string]bool {
	all := map[string]bool{}
	for c := range cases {
		for tok := range strings.SplitSeq(c, " ") {
			if tok != "none" {
				all[tok] = true
			}
		}
	}
	return all
}

// limitProblems renders msg, the message of en in tag, against en's limit when it can be known
// statically: a message without placeholders, or with the example's arguments. Length counts
// characters, as discordfmt.Truncate does; Discord refuses an empty description or choice.
func (c *checker) limitProblems(tag string, en *enMessage, msg *msgfmt.Message) []string {
	if en.limit == 0 || (len(en.kinds) > 0 && en.example == nil) {
		return nil
	}
	args := make([]msgfmt.Arg, 0, len(en.example))
	for _, name := range slices.Sorted(maps.Keys(en.example)) {
		v := en.example[name]
		if q, ok := v.(quotedValue); ok {
			v = c.quote(tag, q)
		}
		args = append(args, msgfmt.Arg{Name: name, Value: v})
	}
	text := msgfmt.NewLocale(language.Make(tag)).Format(msg, args)
	switch n := utf8.RuneCountInString(text); {
	case n > en.limit:
		return []string{fmt.Sprintf("renders %d characters, over the limit of %d: %q", n, en.limit, text)}
	case strings.TrimSpace(text) == "":
		return []string{fmt.Sprintf("renders blank: %q", text)}
	}
	return nil
}

// quote renders a string example: a Quoted one as the printer renders it, escaped
// (core.Quoted.Escaped) into common.quoted of tag, a shorter tag (pt-BR, then pt) or English.
func (c *checker) quote(tag string, q quotedValue) string {
	if !q.quoted {
		return q.text
	}
	text := core.Quoted(q.text).Escaped()
	for t := tag; ; {
		if m := c.byTag[t]["common.quoted"]; m != nil {
			return msgfmt.NewLocale(language.Make(t)).Format(m, []msgfmt.Arg{{Name: "text", Value: text}})
		}
		i := strings.LastIndex(t, "-")
		switch {
		case i > 0:
			t = t[:i]
		case t != "en":
			t = "en"
		default:
			return `"` + text + `"`
		}
	}
}

// changesMessage reports whether other parses differently from the pattern that gave msg, or
// the error perr.
func changesMessage(msg *msgfmt.Message, perr error, other string) bool {
	m, err := msgfmt.Parse(other)
	switch {
	case perr != nil && err != nil:
		return perr.Error() != err.Error()
	case perr != nil || err != nil:
		return true
	default:
		return m.String() != msg.String()
	}
}

// apostropheProblems finds an apostrophe after a letter that starts quoted text (ADR 0007,
// i18n-msgfmt's amendment): before "{", "}", "<", ">" or a plural's "#" ICU reads it as a
// quote, so an elision such as French "l'{item}" swallows the placeholder. An apostrophe counts
// when doubling it changes the message.
func apostropheProblems(pattern string) []string {
	msg, perr := msgfmt.Parse(pattern)
	var problems []string
	for i := 1; i+1 < len(pattern); i++ {
		if pattern[i] != '\'' || !strings.ContainsRune("{}<>#", rune(pattern[i+1])) {
			continue
		}
		if r, _ := utf8.DecodeLastRuneInString(pattern[:i]); !unicode.IsLetter(r) {
			continue
		}
		if !changesMessage(msg, perr, pattern[:i]+"'"+pattern[i:]) {
			continue
		}
		start := max(0, strings.LastIndexFunc(pattern[:i], unicode.IsSpace)+1)
		problems = append(problems, fmt.Sprintf("the apostrophe in %q starts quoted text; write '' for an apostrophe",
			pattern[start:min(len(pattern), i+2)]))
	}
	return problems
}
