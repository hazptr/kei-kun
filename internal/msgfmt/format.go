package msgfmt

import (
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"

	"golang.org/x/text/feature/plural"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"golang.org/x/text/number"
)

// Locale renders messages with one locale's plural rules and number format (CLDR, as
// golang.org/x/text has them). Safe for concurrent use.
type Locale struct {
	tag     language.Tag
	printer *message.Printer
	wrap    func(value any, text string) string
}

// NewLocale returns the renderer for tag.
func NewLocale(tag language.Tag) *Locale {
	return &Locale{tag: tag, printer: message.NewPrinter(tag)}
}

// WrapArgs returns a copy of l that writes each rendered argument ("{name}", "{name, number}",
// "#") as wrap returns it, given the argument's value and its rendered text; text, and the
// "{name}" shown for a missing argument, are not wrapped.
func (l *Locale) WrapArgs(wrap func(value any, text string) string) *Locale {
	c := *l
	c.wrap = wrap
	return &c
}

// Tag is the locale's tag.
func (l *Locale) Tag() language.Tag { return l.tag }

// Format renders m with args, matched by name. It never fails: a placeholder without an argument
// renders as "{name}" (a plural or select without one takes its "other" case), arguments m
// doesn't name are ignored, a plural over a value that isn't a number takes "other", and a nil
// m is the empty message.
func (l *Locale) Format(m *Message, args []Arg) string {
	if m == nil {
		return ""
	}
	var b strings.Builder
	l.write(&b, m.parts, args, nil)
	return b.String()
}

// FormatEnglish renders m with args in English, as NewLocale(language.English).Format does, for
// a caller that renders English without a catalog or a language tag of its own (core).
func FormatEnglish(m *Message, args []Arg) string {
	return NewLocale(language.English).Format(m, args)
}

// pound is the argument "#" stands for, inside a plural's case.
type pound struct {
	name  string
	value any
	ok    bool
}

func (l *Locale) write(b *strings.Builder, parts []part, args []Arg, pnd *pound) {
	for _, p := range parts {
		switch p.kind {
		case kindText:
			b.WriteString(p.text)
		case kindArg:
			v, ok := lookup(args, p.text)
			l.writeArg(b, p.text, v, ok, plainText)
		case kindNumber:
			v, ok := lookup(args, p.text)
			l.writeArg(b, p.text, v, ok, l.numberText)
		case kindPound:
			if pnd != nil {
				l.writeArg(b, pnd.name, pnd.value, pnd.ok, l.numberText)
			}
		case kindPlural:
			v, ok := lookup(args, p.text)
			l.write(b, l.pluralCase(p.cases, v, ok), args, &pound{name: p.text, value: v, ok: ok})
		case kindSelect:
			v, ok := lookup(args, p.text)
			l.write(b, selectCase(p.cases, v, ok), args, nil)
		}
	}
}

// writeArg writes an argument's text, wrapped, or "{name}" when it is missing.
func (l *Locale) writeArg(b *strings.Builder, name string, v any, ok bool, text func(any) string) {
	switch {
	case !ok:
		b.WriteString("{" + name + "}")
	case l.wrap != nil:
		b.WriteString(l.wrap(v, text(v)))
	default:
		b.WriteString(text(v))
	}
}

func lookup(args []Arg, name string) (any, bool) {
	for _, a := range args {
		if a.Name == name {
			return a.Value, true
		}
	}
	return nil, false
}

// plainText is a value in a "{name}" placeholder: a string as it is, a Go integer or float in
// plain decimal (as FormatJS renders numbers), anything else (a named type such as an ID
// included) as fmt prints it.
func plainText(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case nil:
		return ""
	}
	if n, isNum := toNumber(v, false); isNum {
		return n.plain()
	}
	return fmt.Sprint(v)
}

// numberText is a value in "{name, number}" or "#": a number, of a Go numeric type or a type
// defined on one, in the locale's digits and grouping; anything else as in a placeholder.
func (l *Locale) numberText(v any) string {
	n, isNum := toNumber(v, true)
	if !isNum {
		return plainText(v)
	}
	return l.printer.Sprint(number.Decimal(n.value()))
}

// pluralCase picks a plural's case for v: an exact "=N" first, then v's CLDR category in the
// locale, then "other".
func (l *Locale) pluralCase(cases []branch, v any, ok bool) []part {
	n, isNum := toNumber(v, true)
	if !ok || !isNum {
		return caseOf(cases, "other")
	}
	for _, c := range cases {
		if c.key[0] == '=' && n.equals(c.exact) {
			return c.msg
		}
	}
	if form, known := n.form(l.tag); known {
		for _, c := range cases {
			if c.key == form {
				return c.msg
			}
		}
	}
	return caseOf(cases, "other")
}

// selectCase picks the case keyed by v's text, else "other".
func selectCase(cases []branch, v any, ok bool) []part {
	if ok {
		key := plainText(v)
		for _, c := range cases {
			if c.key == key {
				return c.msg
			}
		}
	}
	return caseOf(cases, "other")
}

func caseOf(cases []branch, key string) []part {
	for _, c := range cases {
		if c.key == key {
			return c.msg
		}
	}
	return nil
}

// num is a numeric argument: an int64, a uint64 or a float (bits 32 or 64), by the kind of
// the Go value it came from.
type num struct {
	kind byte // 'i', 'u', 'f'
	i    int64
	u    uint64
	f    float64
	bits int
}

// toNumber reports whether v is a Go integer or float and returns it as a num. With named, a
// type defined on one (an ID, a count type) counts too; without, only the predeclared types do.
func toNumber(v any, named bool) (num, bool) {
	if v == nil {
		return num{}, false
	}
	rv := reflect.ValueOf(v)
	if !named && rv.Type().PkgPath() != "" {
		return num{}, false
	}
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return num{kind: 'i', i: rv.Int()}, true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return num{kind: 'u', u: rv.Uint()}, true
	case reflect.Float32:
		return num{kind: 'f', f: rv.Float(), bits: 32}, true
	case reflect.Float64:
		return num{kind: 'f', f: rv.Float(), bits: 64}, true
	default:
		return num{}, false
	}
}

func (n num) value() any {
	switch n.kind {
	case 'i':
		return n.i
	case 'u':
		return n.u
	default:
		return n.f
	}
}

func (n num) plain() string {
	switch n.kind {
	case 'i':
		return strconv.FormatInt(n.i, 10)
	case 'u':
		return strconv.FormatUint(n.u, 10)
	default:
		return strconv.FormatFloat(n.f, 'f', -1, n.bits)
	}
}

func (n num) equals(x int64) bool {
	switch n.kind {
	case 'i':
		return n.i == x
	case 'u':
		return x >= 0 && n.u == uint64(x)
	default:
		return n.f == float64(x)
	}
}

// form is n's CLDR plural category in tag, computed from n as the locale's number format shows
// it (at most three fraction digits, trailing zeros dropped). Infinities and NaN have none.
func (n num) form(tag language.Tag) (string, bool) {
	var whole, frac string
	switch n.kind {
	case 'i':
		whole = strings.TrimPrefix(strconv.FormatInt(n.i, 10), "-")
	case 'u':
		whole = strconv.FormatUint(n.u, 10)
	default:
		if math.IsInf(n.f, 0) || math.IsNaN(n.f) {
			return "", false
		}
		whole, frac = shown(math.Abs(n.f))
	}
	f, _ := strconv.Atoi("0" + frac) // at most three digits
	form := plural.Cardinal.MatchPlural(tag, operand(whole), len(frac), len(frac), f, f)
	return formName(form), true
}

// shown is the integer and fraction digits of x >= 0 as golang.org/x/text's decimal format shows
// them: x's exact binary value rounded to three fraction digits, trailing zeros dropped.
func shown(x float64) (whole, frac string) {
	whole, frac, _ = strings.Cut(strconv.FormatFloat(x, 'f', 3, 64), ".")
	return whole, strings.TrimRight(frac, "0")
}

// operand is the integer digits as the plural rules' i. Rules look only at the value modulo
// powers of ten up to a million and at small values, so an integer too large for int keeps its
// last 17 digits above 10^18.
func operand(whole string) int {
	const keep = 17
	if len(whole) <= keep {
		i, _ := strconv.Atoi(whole)
		return i
	}
	i, _ := strconv.Atoi(whole[len(whole)-keep:])
	return 1_000_000_000_000_000_000 + i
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
