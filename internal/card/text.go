package card

import (
	"image"
	"slices"
	"unicode"

	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/segmenter"
	"github.com/go-text/typesetting/shaping"
	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/msgtext"
)

const (
	// maxRunes bounds a line of text: Discord's names have at most 32 characters, role names 100.
	maxRunes = 128
	// maxMarks is how many combining marks one cluster keeps: more than any language stacks, few
	// enough that a name can't draw over the rows around it.
	maxMarks = 3
)

// style is how a text is set: the font tried first and the size in card units.
type style struct {
	file string
	size float64
	// tabular sets digits at one width, for numbers above each other.
	tabular bool
}

// thing is what stands in a text in place of a character: a picture, or without one a piece of the bar
// over a spoiler.
type thing struct{ picture *image.RGBA }

// typesetter shapes text. Its shaper, segmenters and faces keep state between calls: one user at
// a time (painter).
type typesetter struct {
	fonts     *fontSet
	fallbacks []fallback
	faces     map[string]*font.Face
	shaper    shaping.HarfbuzzShaper
	split     shaping.Segmenter
	clusters  segmenter.Segmenter
	pictos    *unicode.RangeTable
}

func newTypesetter(fonts *fontSet) *typesetter {
	return &typesetter{fonts: fonts, fallbacks: fallbacks(), faces: map[string]*font.Face{}, pictos: emojiByDefault()}
}

// face returns this typesetter's face of an embedded font.
func (t *typesetter) face(file string) (*font.Face, error) {
	if f, ok := t.faces[file]; ok {
		return f, nil
	}
	fnt, err := t.fonts.font(file)
	if err != nil {
		return nil, err
	}
	f := font.NewFace(fnt)
	t.faces[file] = f
	return f, nil
}

// drawn is a text as it can be drawn: its characters, the face of each and whether it is struck.
type drawn struct {
	text   []rune
	faces  []*font.Face // nil for a thing
	struck []bool
	things map[int]thing
	// visible: at least one character leaves a mark.
	visible bool
	// missing: a character that says something has no font.
	missing bool
}

func (d *drawn) add(cluster []rune, f *font.Face, struck bool) {
	for _, r := range cluster {
		d.text = append(d.text, r)
		d.faces = append(d.faces, f)
		d.struck = append(d.struck, struck)
		d.visible = d.visible || !msgtext.Blank(r) && !unicode.In(r, unicode.M, unicode.Cf)
	}
}

// resolve picks the fonts of s, a line of its own, of which it takes maxRunes characters (find). In a name
// nothing sets a direction: it would look like another.
func (t *typesetter) resolve(s, file string) (drawn, error) {
	rs := slices.DeleteFunc([]rune(s), msgtext.Direction)
	if len(rs) > maxRunes {
		rs = rs[:maxRunes]
	}
	var d drawn
	err := t.find(&d, rs, file, false)
	return d, err
}

// find adds rs to d with the font of every cluster (cluster): controls are left out, blanks become spaces,
// stacked marks are cut to maxMarks.
func (t *typesetter) find(d *drawn, rs []rune, file string, struck bool) error {
	if len(rs) == 0 {
		return nil
	}
	t.clusters.Init(rs)
	for it := t.clusters.GraphemeIterator(); it.Next(); {
		whole := it.Grapheme().Text
		cluster := cleanCluster(whole)
		d.missing = d.missing || crossed(whole) && !crossed(cluster)
		if len(cluster) == 0 {
			continue
		}
		add := t.cluster
		if msgtext.Direction(cluster[0]) { // always alone, and never drawn
			add = t.direction
		}
		if err := add(d, cluster, file, struck); err != nil {
			return err
		}
	}
	return nil
}

// cluster adds a cluster to d. One no font has is tried in its compatibility form (a circled or squared
// letter as the letter), then without its marks, and left out when none has a font.
func (t *typesetter) cluster(d *drawn, cluster []rune, file string, struck bool) error {
	bare := unmarked(cluster)
	for _, form := range [][]rune{cluster, []rune(norm.NFKC.String(string(cluster))), bare} {
		if len(form) == 0 {
			continue
		}
		f, ok, err := t.fontOf(form, file)
		if err != nil {
			return err
		}
		if ok {
			d.add(form, f, struck)
			d.missing = d.missing || crossed(cluster) && slices.Equal(form, bare)
			return nil
		}
	}
	d.missing = d.missing || speaks(cluster) || crossed(cluster)
	return nil
}

// direction adds a character that sets a direction, in the font of the one before: another would part letters
// that join.
func (t *typesetter) direction(d *drawn, cluster []rune, file string, struck bool) error {
	f, err := t.face(file)
	if err != nil {
		return err
	}
	if n := len(d.faces); n > 0 && d.faces[n-1] != nil {
		f = d.faces[n-1]
	}
	d.add(cluster, f, struck)
	return nil
}

// speaks reports whether a sentence says something else without cluster: a letter, a number, a sign of
// mathematics or money. Ornaments and emoji don't count.
func speaks(cluster []rune) bool {
	return slices.ContainsFunc(cluster, func(r rune) bool { return unicode.In(r, unicode.L, unicode.N, unicode.Sm, unicode.Sc) })
}

// crossed reports a mark that lies over its letter, such as a line or the circle of a ban: without it the
// letter would say the opposite.
func crossed(cluster []rune) bool {
	return slices.ContainsFunc(cluster, func(r rune) bool { return r >= 0x334 && r <= 0x338 || r >= 0x20d0 && r <= 0x20f0 })
}

// unmarked is a cluster without its combining marks.
func unmarked(cluster []rune) []rune {
	return slices.DeleteFunc(slices.Clone(cluster), func(r rune) bool { return unicode.Is(unicode.M, r) })
}

// cleanCluster is a grapheme cluster without controls but those that set a direction, blanks as spaces and
// at most maxMarks combining marks.
func cleanCluster(in []rune) []rune {
	out := make([]rune, 0, len(in))
	marks := 0
	for _, r := range in {
		switch {
		case r == '\t': // set draws a space, but the order of the text needs it
		case msgtext.Blank(r):
			r = ' '
		case r == zwj || r == zwnj || msgtext.Direction(r) || r >= 0xe0020 && r <= 0xe007f: // joiners, a flag's tags
		case unicode.In(r, unicode.C):
			continue
		case unicode.In(r, unicode.Mn, unicode.Me) && !variation(r):
			marks++
			if marks > maxMarks {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

const (
	zwnj     = 0x200c
	zwj      = 0x200d
	keycap   = 0x20e3
	asText   = 0xfe0e
	asEmoji  = 0xfe0f
	ellipsis = "…"
)

func variation(r rune) bool { return r >= 0xfe00 && r <= 0xfe0f || r >= 0xe0100 && r <= 0xe01ef }

// fontOf returns the first font that has all of cluster, false when none has: the emoji font for
// an emoji, else file, then the fallbacks.
func (t *typesetter) fontOf(cluster []rune, file string) (*font.Face, bool, error) {
	files := make([]string, 0, 8)
	if t.emoji(cluster) {
		files = append(files, fontEmoji)
	}
	files = append(files, file)
	for i := range t.fallbacks {
		if t.fallbacks[i].serves(cluster[0]) {
			files = append(files, t.fallbacks[i].file)
		}
	}
	for _, name := range files {
		f, err := t.face(name)
		if err != nil {
			return nil, false, err
		}
		if covers(f, cluster) {
			return f, true, nil
		}
	}
	return nil, false, nil
}

// covers reports whether f has a glyph for each of cluster's characters but joiners and variation
// selectors, which shaping hides when unused.
func covers(f *font.Face, cluster []rune) bool {
	for _, r := range cluster {
		if r == zwj || r == zwnj || r == '\t' || variation(r) {
			continue
		}
		if _, ok := f.NominalGlyph(r); !ok {
			return false
		}
	}
	return len(cluster) > 0
}

// emoji reports whether a cluster is shown as an emoji: asked for by its variation selector, a
// keycap or a flag, or a character that is one by default.
func (t *typesetter) emoji(cluster []rune) bool {
	for _, r := range cluster {
		switch r {
		case asText:
			return false
		case asEmoji, keycap:
			return true
		}
	}
	return unicode.Is(t.pictos, cluster[0])
}

// emojiByDefault is Unicode's Emoji_Presentation property in the BMP, and the pictograph blocks
// past it (fontOf asks the emoji font whether it has the character).
func emojiByDefault() *unicode.RangeTable {
	return &unicode.RangeTable{
		R16: []unicode.Range16{
			{0x231a, 0x231b, 1},
			{0x23e9, 0x23ec, 1},
			{0x23f0, 0x23f3, 3},
			{0x25fd, 0x25fe, 1},
			{0x2614, 0x2615, 1},
			{0x2648, 0x2653, 1},
			{0x267f, 0x2693, 0x14},
			{0x26a1, 0x26aa, 9},
			{0x26ab, 0x26bd, 0x12},
			{0x26be, 0x26c4, 6},
			{0x26c5, 0x26ce, 9},
			{0x26d4, 0x26ea, 0x16},
			{0x26f2, 0x26f3, 1},
			{0x26f5, 0x26fa, 5},
			{0x26fd, 0x2705, 8},
			{0x270a, 0x270b, 1},
			{0x2728, 0x274c, 0x24},
			{0x274e, 0x2753, 5},
			{0x2754, 0x2755, 1},
			{0x2757, 0x2795, 0x3e},
			{0x2796, 0x2797, 1},
			{0x27b0, 0x27bf, 0xf},
			{0x2b1b, 0x2b1c, 1},
			{0x2b50, 0x2b55, 5},
		},
		R32: []unicode.Range32{
			{0x1f004, 0x1f0cf, 0xcb},
			{0x1f18e, 0x1f18e, 1},
			{0x1f191, 0x1f19a, 1},
			{0x1f1e6, 0x1f1ff, 1},
			{0x1f201, 0x1f201, 1},
			{0x1f21a, 0x1f22f, 0x15},
			{0x1f232, 0x1f236, 1},
			{0x1f238, 0x1f23a, 1},
			{0x1f250, 0x1f251, 1},
			{0x1f300, 0x1f64f, 1},
			{0x1f680, 0x1f6ff, 1},
			{0x1f7e0, 0x1f7f0, 1},
			{0x1f900, 0x1faff, 1},
		},
	}
}

// oneFace is the font map of a split by direction and script alone: the faces are resolve's.
type oneFace struct{ f *font.Face }

func (o oneFace) ResolveFace(rune) *font.Face { return o.f }
