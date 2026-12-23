package issueform

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

// TestComment: nothing in a comment acts on GitHub, and no line of it starts with a command.
func TestComment(t *testing.T) {
	t.Parallel()
	needCmark(t)
	texts := map[string]string{
		"plain": "Not a bug.\nSee the FAQ.", "command": "/close\n  /label x", "blank lines": "\n\n/close\n\n\n/reopen\n",
		"fence": "```\n/close\n```\n/close", "open fence": "```\nx\n\n/close", "tabs": "\t/close\n- \tx\n\t/close",
	}
	for _, c := range corpus() {
		texts["corpus: "+c.name] = c.text
	}
	for name, text := range texts {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			body, err := Comment(7, text)
			if err != nil {
				t.Fatal(err)
			}
			head, rest, _ := strings.Cut(body, "\n\n")
			if head != "_Closed from Discord (F-7):_" {
				t.Fatalf("starts %q", head)
			}
			for line := range strings.SplitSeq(rest, "\n") {
				if !strings.HasPrefix(line, "> ") {
					t.Errorf("line %q isn't quoted", line)
				}
			}
			if m := regexp.MustCompile(`(?m)^\s*(?:/\w+\s*$|::set-)|##\[`).FindString(body); m != "" {
				t.Errorf("command %q", m)
			}
			checkRendered(t, body)
		})
	}
}

func TestCommentRefused(t *testing.T) {
	t.Parallel()
	if got, err := Comment(7, " \n\u200b\u3164 "); got != "" || err != nil {
		t.Errorf("a blank one: %q, %v", got, err)
	}
	if _, err := Comment(7, strings.Repeat("a\n", maxBody/3)); !errors.Is(err, ErrBodyTooLong) {
		t.Errorf("a long one: %v", err)
	}
}

func TestRemoved(t *testing.T) {
	t.Parallel()
	mark := Mark{1}
	got := Removed(7, mark)
	if got.Title != "Removed (F-7)" || got.Body != mark.Line()+"\n_Text removed by the project (F-7)._" {
		t.Errorf("%+v", got)
	}
}
