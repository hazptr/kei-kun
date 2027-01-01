package extindex

import (
	"bytes"
	"cmp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// What a member picks a package from: an autocomplete choice, or a select's option.

const (
	// MaxChoice is the most UTF-16 units of a choice's text: Discord's limit.
	MaxChoice     = 100
	maxChoiceRepo = 30 // units of the repository's name in it
	maxChoiceVer  = 20 // runes of the version in it
	// ChoicePrefix starts a choice's value, a row's id following, so a value never reads as free text: a name
	// of digits stays a name.
	ChoicePrefix = "id:"
)

// ChoiceValue is the value of the choice of row id.
func ChoiceValue(id int64) string { return ChoicePrefix + strconv.FormatInt(id, 10) }

// ParseChoice is the row id of a choice's value: ChoicePrefix and digits only, no leading zero, 1 to 2⁶³−1.
func ParseChoice(v string) (int64, bool) {
	v, ok := strings.CutPrefix(v, ChoicePrefix)
	if !ok || v == "" || v[0] == '0' || len(v) > 19 || strings.TrimLeft(v, "0123456789") != "" {
		return 0, false
	}
	id, err := strconv.ParseInt(v, 10, 64)
	return id, err == nil
}

// SortChoices sorts rows by rank, then name in tag's collation, then repository name and pkg.
func SortChoices(tag language.Tag, rows []Found) {
	coll := collate.New(tag)
	var buf collate.Buffer
	keys := make(map[int64][]byte, len(rows))
	for i := range rows {
		keys[rows[i].ID] = bytes.Clone(coll.KeyFromString(&buf, ShownName(&rows[i].Package)))
		buf.Reset()
	}
	slices.SortStableFunc(rows, func(a, b Found) int {
		return cmp.Or(cmp.Compare(a.Rank, b.Rank), bytes.Compare(keys[a.ID], keys[b.ID]),
			cmp.Compare(ShownRepo(a.Repo), ShownRepo(b.Repo)), cmp.Compare(a.Package.Pkg, b.Package.Pkg))
	})
}

// ChoiceName is a choice's text: `<name> · <lang> · <version> · <repository>`,
// plain text (Discord shows it as typed), the version cut to maxChoiceVer runes, the
// repository to maxChoiceRepo units and the name to what is left of MaxChoice (discordfmt.Cut:
// a room of 1 holds just "…"; the tail always leaves the name far more).
func ChoiceName(text func(core.Msg) string, c *Found) string {
	sep := text(msgChoiceSep())
	var tail string
	if l := ShownLang(c.Package.Langs); l != "" {
		tail += sep + text(msgChoiceValue(l))
	}
	tail += sep + text(msgChoiceValue(discordfmt.Truncate(discordfmt.Plain(ShownVersion(&c.Package)), maxChoiceVer)))
	tail += sep + text(msgChoiceValue(discordfmt.Cut(discordfmt.Plain(ShownRepo(c.Repo)), maxChoiceRepo, asIs)))
	name := text(msgChoiceValue(discordfmt.Cut(discordfmt.Plain(ShownName(&c.Package)), MaxChoice-discordfmt.Units(tail), asIs)))
	return discordfmt.Cut(name+tail, MaxChoice, asIs)
}

// asIs is discordfmt.Cut's escape for plain text: none.
func asIs(s string) string { return s }
