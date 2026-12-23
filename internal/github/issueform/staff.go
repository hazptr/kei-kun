package issueform

import (
	"strconv"
	"strings"
)

// What staff have written on GitHub from Discord (ADR 0026 §10).

// Comment is what staff say to the issue of filing number when they close it, neutralised as an answer
// is. Every line is quoted: automation runs a comment that starts with a command when its author is a
// member of the organisation, as the account is. "" when text shows nothing; ErrBodyTooLong when it is
// too long as written.
func Comment(number int64, text string) (string, error) {
	text = lines(clean(text))
	if blank(text) {
		return "", nil
	}
	n := newNeutraliser(&Form{})
	head := "_Closed from Discord (F-" + strconv.FormatInt(number, 10) + "):_\n\n"
	body := head + quoted(n.answer(text))
	if r := n.read(body); len(r.fixes) > 0 || len(r.breaks()) > 0 {
		body = head + quoted(n.flat(text))
	}
	if length(body) > maxBody {
		return "", ErrBodyTooLong
	}
	return body, nil
}

// quoted is s with every line a quote's.
func quoted(s string) string { return "> " + strings.ReplaceAll(s, "\n", "\n> ") }

// Removed is what stands in place of the issue of filing number once staff removed its text. It keeps
// the mark, by which the bot knows the issue as its own.
func Removed(number int64, mark Mark) Issue {
	name := "F-" + strconv.FormatInt(number, 10)
	return Issue{Title: "Removed (" + name + ")", Body: mark.Line() + "\n_Text removed by the project (" + name + ")._"}
}
