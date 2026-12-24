// Package tagdate reads the format of a tag's {date:…} (docs/tags.md#dates): a name, which Discord
// shows in each reader's own time zone and language, or a pattern of parts (YYYY-MM-DD), which is
// plain text in UTC. The dashboard's previews read it the same way (web/src/components/date-format.ts);
// testdata/dates.json holds the cases both are tested with.
package tagdate

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Default is the format of {date} alone.
const Default = "long"

// maxFormat is the most characters a format may have.
const maxFormat = 40

// Text is at in format, false for one that is neither a name nor a pattern. plain: where it goes
// shows no Markdown, so a name becomes plain text in UTC too.
func Text(format string, at time.Time, plain bool) (string, bool) {
	style, pattern, zone := byName(format)
	if style == "" {
		return fill(format, at.UTC())
	}
	if !plain {
		return "<t:" + strconv.FormatInt(at.Unix(), 10) + ":" + style + ">", true
	}
	text, ok := fill(pattern, at.UTC())
	return text + zone, ok
}

// byName is Discord's timestamp style for a format's name, "" for no name, and what stands for it in
// plain text: a pattern and, where it holds a time, the zone after it.
func byName(name string) (style, pattern, zone string) {
	switch name {
	case "short":
		return "d", "DD/MM/YYYY", ""
	case "long":
		return "D", "D MMMM YYYY", ""
	case "time":
		return "t", "HH:mm", " UTC"
	case "full":
		return "F", "dddd, D MMMM YYYY HH:mm", " UTC"
	}
	return "", "", ""
}

// run is a letter of the parts, repeated, or a character no pattern holds: another letter, a brace or
// a line's end.
var run = regexp.MustCompile(`Y+|M+|D+|d+|H+|m+|[\p{L}{}\n]`)

// fill is pattern with its parts filled in for at; false without a part, with other letters or too long.
func fill(pattern string, at time.Time) (string, bool) {
	runs := run.FindAllString(pattern, -1)
	if len(runs) == 0 || utf8.RuneCountInString(pattern) > maxFormat {
		return "", false
	}
	for _, r := range runs {
		if layout(r) == "" {
			return "", false
		}
	}
	return run.ReplaceAllStringFunc(pattern, func(r string) string { return at.Format(layout(r)) }), true
}

// layout is a part's layout for time.Format; "" for no part.
func layout(part string) string {
	switch part {
	case "YYYY":
		return "2006"
	case "YY":
		return "06"
	case "MMMM":
		return "January"
	case "MMM":
		return "Jan"
	case "MM":
		return "01"
	case "DD":
		return "02"
	case "D":
		return "2"
	case "dddd":
		return "Monday"
	case "HH":
		return "15"
	case "mm":
		return "04"
	}
	return ""
}

// directive is one of strftime's, or a letter outside them.
var directive = regexp.MustCompile(`%-?[A-Za-z%]|\p{L}`)

// FromStrftime is a strftime format (Carl-bot's {strf:…}) as a pattern; false where it holds what a
// pattern can't.
func FromStrftime(format string) (string, bool) {
	var b strings.Builder
	end := 0
	for _, at := range directive.FindAllStringIndex(format, -1) {
		b.WriteString(format[end:at[0]])
		d := format[at[0]:at[1]]
		part := fromDirective(d)
		// Two parts of one letter side by side would read as another part: %m%m is no MMMM.
		if part == "" || strings.HasSuffix(b.String(), part[:1]) {
			return "", false
		}
		b.WriteString(part)
		end = at[1]
	}
	b.WriteString(format[end:])
	_, ok := fill(b.String(), time.Time{})
	return b.String(), ok
}

// fromDirective is what a pattern holds for a strftime directive; "" for none.
func fromDirective(d string) string {
	switch d {
	case "%%":
		return "%"
	case "%Y":
		return "YYYY"
	case "%y":
		return "YY"
	case "%B":
		return "MMMM"
	case "%b":
		return "MMM"
	case "%m":
		return "MM"
	case "%d":
		return "DD"
	case "%-d":
		return "D"
	case "%A":
		return "dddd"
	case "%H":
		return "HH"
	case "%M":
		return "mm"
	}
	return ""
}
