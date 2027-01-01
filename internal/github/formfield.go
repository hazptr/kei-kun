package github

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	// maxFormBody is how much of a body the form field is looked for in (§5).
	maxFormBody = 64 << 10
	// maxFormValue is the runes of a stored form_value.
	maxFormValue = 300
	// noResponse is how an issue form renders an empty optional answer.
	noResponse = "_No response_"
	// headingPrefix starts a heading line: issue forms render each label as "### <label>".
	headingPrefix = "### "
)

// formValue is the answer under the first of labels that body has a heading for (ADR 0011 §5):
// the lines after its first "### <label>" line, up to the next line starting "### " or the end,
// headings and their ends counted outside fenced code blocks only. Labels compare after NFKC and
// case folding. An answer of "_No response_" is empty; control characters are stripped (line
// breaks and tabs become spaces) and the value cut to 300 runes. Only the first 64 KiB of body
// are read. "" when labels is empty or none has a heading.
func formValue(body string, labels []string) string {
	if len(labels) == 0 || body == "" {
		return ""
	}
	caser := cases.Fold()
	want := make([]string, len(labels))
	for i, l := range labels {
		want[i] = foldLabel(caser, l)
	}
	values := formValues(normaliseBody(body), want, caser)
	for _, v := range values {
		if v.found {
			return cleanValue(v.text)
		}
	}
	return ""
}

// fieldAmong is which of a form's headings formValue reads the answer under, with labels; -1 for none.
func fieldAmong(headings, labels []string) int {
	caser := cases.Fold()
	for _, l := range labels {
		want := foldLabel(caser, l)
		if i := slices.IndexFunc(headings, func(h string) bool { return foldLabel(caser, h) == want }); i >= 0 {
			return i
		}
	}
	return -1
}

// formAnswer is one label's answer: found once its first heading is seen.
type formAnswer struct {
	found bool
	text  string
}

// formValues are the answers under the first heading of each label in want (folded), in want's
// order.
func formValues(body string, want []string, caser cases.Caser) []formAnswer {
	out := make([]formAnswer, len(want))
	var fence string // the open fence's marker ("```" or "~~~"); "" outside a fence
	collecting := -1 // the label whose answer the lines go to; -1 none
	var b strings.Builder
	finish := func() {
		if collecting >= 0 {
			out[collecting].text = b.String()
			b.Reset()
			collecting = -1
		}
	}
	for line := range strings.SplitSeq(body, "\n") {
		if fence == "" && strings.HasPrefix(line, headingPrefix) {
			finish()
			label := foldLabel(caser, line[len(headingPrefix):])
			for i, w := range want {
				if w == label && !out[i].found {
					out[i].found = true
					collecting = i
					break
				}
			}
			continue
		}
		fence = toggleFence(fence, line)
		if collecting >= 0 {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	finish()
	return out
}

// toggleFence is the fence state after line: a line starting with ``` or ~~~ (after up to three
// spaces) opens a fence, and one starting with the open fence's marker closes it.
func toggleFence(fence, line string) string {
	trimmed := line
	for i := 0; i < 3 && strings.HasPrefix(trimmed, " "); i++ {
		trimmed = trimmed[1:]
	}
	for _, marker := range []string{"```", "~~~"} {
		if !strings.HasPrefix(trimmed, marker) {
			continue
		}
		switch fence {
		case "":
			return marker
		case marker:
			return ""
		}
	}
	return fence
}

// foldLabel is a label as labels compare: trimmed, NFKC, case-folded.
func foldLabel(caser cases.Caser, s string) string {
	return caser.String(norm.NFKC.String(strings.TrimSpace(s)))
}

// normaliseBody is the first 64 KiB of body, cut back to a rune boundary, with its line endings
// made "\n".
func normaliseBody(body string) string {
	if len(body) > maxFormBody {
		cut := maxFormBody
		for cut > 0 && !utf8.RuneStart(body[cut]) {
			cut--
		}
		body = body[:cut]
	}
	body = strings.ReplaceAll(body, "\r\n", "\n")
	return strings.ReplaceAll(body, "\r", "\n")
}

// cleanValue is an answer as stored: trimmed, "_No response_" empty, line breaks and tabs made
// spaces, other control characters removed, cut to 300 runes.
func cleanValue(s string) string {
	s = strings.TrimSpace(s)
	if s == noResponse {
		return ""
	}
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
	if utf8.RuneCountInString(s) > maxFormValue {
		n := 0
		for i := range s {
			if n == maxFormValue {
				s = s[:i]
				break
			}
			n++
		}
	}
	return strings.TrimSpace(s)
}
