package tags

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// shownTexts are the texts a response shows: content, embeds, a modal's title and labels.
func shownTexts(t *testing.T, r discordtest.Response) []string {
	t.Helper()
	b, err := json.Marshal(r.Data)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Content string `json:"content"`
		Title   string `json:"title"`
		Embeds  []struct {
			Title       string `json:"title"`
			Description string `json:"description"`
			Fields      []struct {
				Name string `json:"name"`
			} `json:"fields"`
		} `json:"embeds"`
		Components []struct {
			Label      string `json:"label"`
			Components []struct {
				Label string `json:"label"`
			} `json:"components"`
		} `json:"components"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	out := []string{v.Content, v.Title}
	for _, e := range v.Embeds {
		out = append(out, e.Title, e.Description)
		for _, f := range e.Fields {
			out = append(out, f.Name)
		}
	}
	for _, c := range v.Components {
		out = append(out, c.Label)
		for _, b := range c.Components {
			out = append(out, b.Label)
		}
	}
	return out
}

// TestCommandsPseudo: every answer of the commands renders from the catalog in en-XA; only the
// server's own text (tag names and bodies) is left.
func TestCommandsPseudo(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t, envOpts{printer: i18ntest.Pseudo(t)})
	var got []discordtest.Response
	for _, r := range [][]discordtest.Response{
		e.sub("list", memberID),
		e.tagCmd("nope", memberID, permsSend, chanA),
		e.sub("create", memberID),
		e.sub("create", staffID),
		e.modal("/tags/create", staffID, [2]string{inputName, "two words"}, [2]string{inputBody, "body"}),
		e.modal("/tags/create", staffID, [2]string{inputName, "cf"}, [2]string{inputBody, "body"}),
		e.modal("/tags/create", staffID, [2]string{inputName, "CF"}, [2]string{inputBody, "body"}),
		e.sub("edit", staffID, opt(optName, "cf", false)),
		e.modal("/tags/edit/999999", staffID, [2]string{inputBody, "body"}),
		e.sub("alias", staffID, opt(optName, "cf", false), opt(optAlias, "c", false)),
		e.sub("info", memberID, opt(optName, "cf", false)),
		e.sub("delete", staffID, opt(optName, "c", false)),
		e.sub("list", memberID),
		e.tagCmd("cf", memberID, permsNoSend, chanA),
		e.sub("export", staffID),
	} {
		got = append(got, r...)
	}
	// The server's text: tag names as the answers quote them, and the body.
	own := strings.NewReplacer("`two words`", "", "`nope`", "", "`cf`", "", "`CF`", "", "`c`", "", "body", "")
	n := 0
	for _, r := range got {
		for _, text := range shownTexts(t, r) {
			if text == "" || text == "cf" || text == "body" {
				continue
			}
			n++
			if !strings.ContainsRune(text, '⟦') {
				t.Errorf("%q not rendered by the pseudo-locale", text)
			}
			i18ntest.NoEnglish(t, own.Replace(text))
		}
	}
	for _, ed := range e.rest.Edits() {
		n++
		i18ntest.NoEnglish(t, *ed.Content)
	}
	if n < 20 {
		t.Errorf("only %d texts checked", n)
	}
}

// TestEnvelopesPseudo: the section's refusals render in en-XA.
func TestEnvelopesPseudo(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.envelope = i18ntest.Pseudo(t)
	id := e.create("cf", "x")
	for _, row := range []struct {
		method, pattern string
		vars            map[string]string
		body            any
		viewer          snowflake.ID
	}{
		{http.MethodPost, PathTags, nil, CreateTag{Name: "cf", Content: "x"}, staffID},
		{http.MethodPatch, PathTag, idVar(id), EditTag{Content: ""}, staffID},
		{http.MethodPost, PathAliases, idVar(id), AddAlias{Alias: "a b"}, staffID},
	} {
		rec := e.serve(row.method, row.pattern, row.vars, "", row.body, row.viewer)
		var env webapi.Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		msg := strings.ReplaceAll(env.Error.Message, "`cf`", "")
		if !strings.ContainsRune(msg, '⟦') {
			t.Errorf("%s %s: %q not rendered by the pseudo-locale", row.method, row.pattern, msg)
		}
		i18ntest.NoEnglish(t, msg)
	}
}
