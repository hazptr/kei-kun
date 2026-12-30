package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// said is what an interaction was answered with: at once, or as an edit of the deferred answer.
type said struct {
	kind    discord.InteractionResponseType
	text    string // the content, then the embed's text and its fields as "name: value"
	buttons map[string]string
	modal   *discord.ModalCreate
	choices []discord.AutocompleteChoiceString
	file    string   // of the answer or the message after it
	after   []string // the messages after it
}

// router is the module's Discord surface as the host mounts it. The host answers for an error, which fail gets.
func (e *env) router(fail func(error)) *handler.Mux {
	r := handler.New()
	r.Error(func(_ *handler.InteractionEvent, err error) { fail(err) })
	r.NotFound(func(ev *handler.InteractionEvent) error { return fmt.Errorf("no handler for %+v", ev.Interaction) })
	e.m.Commands()[0].Mount(r)
	r.Route("/"+Name, e.m.Components)
	return r
}

// staffRole is the role of staffID, which the interactions carry.
const staffRole = snowflake.ID(1215000000000000031)

// interaction is one by user with data, more being JSON of further fields.
func interaction(typ discord.InteractionType, user snowflake.ID, data, more string) string {
	roles := ""
	if user == staffID {
		roles = fmt.Sprintf("%q", staffRole.String())
	}
	return fmt.Sprintf(`{"type":%d,"id":"1","application_id":"2","token":"token","guild_id":"%d","channel_id":"5",%s
		"channel":{"id":"5","type":0,"guild_id":"%d","name":"general"},"locale":"en-US",
		"member":{"user":{"id":"%d","username":"u"},"roles":[%s],"permissions":"0","joined_at":"2026-01-01T00:00:00Z"},"data":%s}`,
		typ, discordtest.GuildID, more, discordtest.GuildID, user, roles, data)
}

// send sends an interaction by user, from a private message of the bot's with preview.
func (e *env) send(typ discord.InteractionType, user snowflake.ID, data string, preview bool) (said, error) {
	e.t.Helper()
	msg := ""
	if preview {
		msg = `"message":{"id":"77","channel_id":"5","flags":64,"author":{"id":"2","username":"bot"},"components":[]},`
	}
	ev, got := discordtest.Interaction(e.client, interaction(typ, user, data, msg))
	edits, calls := len(e.rest.Edits()), len(e.rest.Calls())
	var failed error
	e.router(func(err error) { failed = err }).OnEvent(ev)
	all := got.All()
	if failed != nil && len(all) == 0 {
		return said{}, failed
	}
	if len(all) != 1 {
		e.t.Fatalf("%s: %d answers, want one", data, len(all))
	}
	out := said{kind: all[0].Type, buttons: map[string]string{}}
	switch d := all[0].Data.(type) {
	case discord.ModalCreate:
		checkForm(e.t, &d)
		out.modal = &d
	case discord.AutocompleteResult:
		out.choices = checkChoices(e.t, d)
	case discord.MessageCreate:
		if d.Flags.Has(discord.MessageFlagEphemeral) && out.kind == discord.InteractionResponseTypeDeferredCreateMessage {
			break
		}
		wantPrivate(e.t, &d)
		out.read(e.t, d.Content, d.Embeds, d.Components, d.AllowedMentions)
	case discord.MessageUpdate:
		out.read(e.t, *d.Content, *d.Embeds, *d.Components, d.AllowedMentions)
	}
	for _, mu := range e.rest.Edits()[edits:] {
		var embeds []discord.Embed
		var rows []discord.LayoutComponent
		if mu.Embeds != nil {
			embeds = *mu.Embeds
		}
		if mu.Components != nil {
			rows = *mu.Components
		}
		out.read(e.t, *mu.Content, embeds, rows, mu.AllowedMentions)
		out.attached(e.t, mu.Files)
	}
	for _, c := range e.rest.Calls()[calls:] {
		if c.Method == discordtest.MethodCreateFollowupMessage {
			wantPrivate(e.t, c.Message)
			out.after = append(out.after, c.Message.Content)
			out.attached(e.t, c.Message.Files)
		}
	}
	return out, failed
}

func wantPrivate(t *testing.T, mc *discord.MessageCreate) {
	t.Helper()
	if !mc.Flags.Has(discord.MessageFlagEphemeral) || mc.AllowedMentions == nil {
		t.Errorf("a public answer, or one that pings: %+v", mc)
	}
}

func (s *said) read(t *testing.T, content string, embeds []discord.Embed, rows []discord.LayoutComponent, mentions *discord.AllowedMentions) {
	t.Helper()
	if n := discordfmt.Units(content); n > 2000 || n == 0 || mentions == nil {
		t.Errorf("content of %d units, mentions %+v", n, mentions)
	}
	s.text, s.buttons = content, map[string]string{}
	for i := range embeds {
		if d := embeds[i].Description; d != "" {
			s.text += "\n" + d
		}
		for _, f := range embeds[i].Fields {
			if n := discordfmt.Units(f.Value); n > 1024 || n == 0 {
				t.Errorf("%s of %d units", f.Name, n)
			}
			s.text += "\n" + f.Name + ": " + f.Value
		}
	}
	for _, r := range rows {
		row, ok := r.(discord.ActionRowComponent)
		if !ok {
			t.Fatalf("row %+v", r)
		}
		for _, c := range row.Components {
			b, ok := c.(discord.ButtonComponent)
			if !ok {
				t.Fatalf("component %+v", c)
			}
			if len(b.CustomID) > 100 {
				t.Errorf("custom ID %q", b.CustomID)
			}
			s.buttons[b.Label] = b.CustomID
		}
	}
}

func (s *said) attached(t *testing.T, files []*discord.File) {
	t.Helper()
	for _, f := range files {
		b, err := io.ReadAll(f.Reader)
		if err != nil || f.Name != typedFile {
			t.Fatal(f.Name, err)
		}
		s.file += string(b)
	}
}

// parts are a form's fields.
func parts(t *testing.T, m *discord.ModalCreate) (inputs map[string]discord.TextInputComponent, menu *discord.StringSelectMenuComponent) {
	t.Helper()
	inputs = map[string]discord.TextInputComponent{}
	for _, c := range m.Components {
		l, ok := c.(discord.LabelComponent)
		if !ok || l.Label == "" || discordfmt.Units(l.Label) > 45 {
			t.Fatalf("form part %+v", c)
		}
		switch c := l.Component.(type) {
		case discord.TextInputComponent:
			inputs[c.CustomID] = c
		case discord.StringSelectMenuComponent:
			menu = &c
		default:
			t.Fatalf("form part %+v", c)
		}
	}
	return inputs, menu
}

// checkForm checks a form against Discord's limits, and that what it is filled in with can be sent back.
func checkForm(t *testing.T, m *discord.ModalCreate) {
	t.Helper()
	if len(m.CustomID) > 100 || m.Title == "" || discordfmt.Units(m.Title) > 45 || len(m.Components) > 5 {
		t.Errorf("form %q %q of %d", m.CustomID, m.Title, len(m.Components))
	}
	inputs, menu := parts(t, m)
	for id, in := range inputs {
		if in.MaxLength < 1 || in.MaxLength > 4000 || discordfmt.Units(in.Value) > in.MaxLength {
			t.Errorf("%s: %d units of %d", id, discordfmt.Units(in.Value), in.MaxLength)
		}
	}
	if menu == nil {
		return
	}
	if n := len(menu.Options); n < 1 || n > 25 || menu.MaxValues != n || menu.MinValues == nil || *menu.MinValues != 0 || menu.Required {
		t.Errorf("choice of extensions %+v", menu)
	}
	seen := map[string]bool{}
	for _, o := range menu.Options {
		if n, v := discordfmt.Units(o.Label), discordfmt.Units(o.Value); n < 1 || n > 100 || v < 1 || v > 100 || seen[o.Value] || !o.Default {
			t.Errorf("option %+v", o)
		}
		seen[o.Value] = true
	}
}

func checkChoices(t *testing.T, r discord.AutocompleteResult) []discord.AutocompleteChoiceString {
	t.Helper()
	if len(r.Choices) > 25 {
		t.Errorf("%d choices", len(r.Choices))
	}
	out := make([]discord.AutocompleteChoiceString, len(r.Choices))
	for i, c := range r.Choices {
		s, ok := c.(discord.AutocompleteChoiceString)
		if !ok {
			t.Fatalf("choice %+v", c)
		}
		out[i] = s
		if n, v := discordfmt.Units(out[i].Name), discordfmt.Units(out[i].Value); n < 1 || n > 100 || v < 1 || v > 100 {
			t.Errorf("choice %+v", out[i])
		}
	}
	return out
}

// done is s of an interaction that didn't fail.
func (e *env) done(s said, err error) said {
	e.t.Helper()
	return must(e, s, err)
}

func jsonOf(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) //nolint:forbidigo // a string always encodes
	}
	return string(b)
}

// options are the pairs of name and value as a command's.
func options(focused string, pairs ...string) string {
	var out []string
	for i := 0; i < len(pairs); i += 2 {
		more := ""
		if pairs[i] == focused {
			more = `,"focused":true`
		}
		out = append(out, fmt.Sprintf(`{"type":3,"name":%q,"value":%s%s}`, pairs[i], jsonOf(pairs[i+1]), more))
	}
	return strings.Join(out, ",")
}

// slash runs /update sub with pairs of an option and its value.
func (e *env) slash(user snowflake.ID, sub string, pairs ...string) said {
	e.t.Helper()
	return e.done(e.send(discord.InteractionTypeApplicationCommand, user,
		fmt.Sprintf(`{"type":1,"id":"4","name":"update","options":[{"type":1,"name":%q,"options":[%s]}]}`, sub, options("", pairs...)), false))
}

// complete are the choices for what is typed in the last of pairs.
func (e *env) complete(sub string, pairs ...string) []discord.AutocompleteChoiceString {
	e.t.Helper()
	return e.done(e.send(discord.InteractionTypeAutocomplete, staffID,
		fmt.Sprintf(`{"type":1,"id":"4","name":"update","options":[{"type":1,"name":%q,"options":[%s]}]}`, sub, options(pairs[len(pairs)-2], pairs...)), false)).choices
}

func (e *env) press(user snowflake.ID, id string) said {
	e.t.Helper()
	if id == "" {
		e.t.Fatal("no such button")
	}
	return e.done(e.send(discord.InteractionTypeComponent, user, fmt.Sprintf(`{"custom_id":%q,"component_type":2}`, id), true))
}

// submission is what form m sends back filled in so; picked nil leaves the extensions out.
func submission(t *testing.T, m *discord.ModalCreate, title, text, short string, picked []string) string {
	t.Helper()
	if m == nil {
		t.Fatal("no form")
	}
	var in []string
	for i, f := range [][2]string{{fieldTitle, title}, {fieldText, text}, {fieldShort, short}} {
		in = append(in, fmt.Sprintf(`{"type":18,"id":%d,"component":{"type":4,"id":%d,"custom_id":%q,"value":%s}}`, 2*i+1, 2*i+2, f[0], jsonOf(f[1])))
	}
	if picked != nil {
		in = append(in, fmt.Sprintf(`{"type":18,"id":7,"component":{"type":3,"id":8,"custom_id":%q,"values":%s}}`, fieldExtensions, jsonOf(picked)))
	}
	return fmt.Sprintf(`{"custom_id":%q,"components":[%s]}`, m.CustomID, strings.Join(in, ","))
}

// fill sends the form m back.
func (e *env) fill(user snowflake.ID, m *discord.ModalCreate, preview bool, title, text, short string, picked []string) said {
	e.t.Helper()
	return e.done(e.send(discord.InteractionTypeModalSubmit, user, submission(e.t, m, title, text, short, picked), preview))
}

// only is the only update there is.
func (e *env) only(state State) update {
	e.t.Helper()
	us, err := page(e.t.Context(), e.pool, discordtest.GuildID, state, nil, 10)
	if err != nil || len(us) != 1 {
		e.t.Fatalf("%d updates %s, want one: %v", len(us), state, err)
	}
	return us[0]
}

func pkgsOf(u *update) []string {
	out := make([]string, len(u.names))
	for i, a := range u.names {
		out[i] = a.pkg
	}
	return out
}

func wantText(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n%q, want\n%q", what, got, want)
	}
}

// linkTo is u's post.
func linkTo(u *update) string {
	return discord.MessageURL(discordtest.GuildID, u.post.channel, u.post.message)
}

const today = "<t:1797156000:D>"

// TestUpdateNew: from the command to the post, over a restart: the form has the extensions, the draft is shown as
// the post will be with what the post doesn't show, and Post posts it.
func TestUpdateNew(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	form := e.slash(staffID, subNew, "extension", alpha, "extension2", "beta", "extension3", "alpha").modal
	inputs, menu := parts(t, form)
	if menu == nil || len(menu.Options) != 2 || menu.Options[0].Label != "Alpha · en" || menu.Options[1].Value != beta || !inputs[fieldShort].Required {
		t.Fatalf("form %+v", form)
	}
	got := e.fill(staffID, form, false, " Search broken ", "It *fails*.\n", "Use <#5>.", []string{alpha})
	wantText(t, "preview", got.text, "## Search broken\nIt *fails*.\n-# Updated "+today+" · Alpha 1.4.1\nShort answer: Use <#5>.\nExtensions: Alpha · en")
	u := e.only(StateDraft)
	if u.createdBy != staffID || !u.publish || got.file != "" || len(e.posted(news)) != 0 {
		t.Errorf("draft %+v, file %q, posts %q", u, got.file, contents(e.posted(news)))
	}
	// The same form again, its answer having got lost, is the same draft.
	again := e.fill(staffID, form, false, "Search broken", "It *fails*.", "Use <#5>.", []string{alpha})
	wantText(t, "preview again", again.text, got.text)
	e.restart()
	posted := e.press(otherID, got.buttons["Post"])
	u = e.wantStatus(e.only(StateUp), StatusUp)
	wantText(t, "posted", posted.text, "Posted: "+linkTo(&u))
	if len(posted.buttons) != 0 {
		t.Errorf("buttons left: %v", posted.buttons)
	}
	e.wantPosts(news, u)
	wantText(t, "pressed twice", e.press(staffID, got.buttons["Post"]).text, posted.text)
	e.wantPosts(news, u)
	if log := e.logs.String(); !strings.Contains(log, "with /update\" module=updates did=posted") || !strings.Contains(log, otherID.String()) {
		t.Errorf("who posted isn't logged: %s", log)
	}
}

// TestUpdateNewAlone: an update about nothing has no choice of extensions and needs no short answer.
func TestUpdateNewAlone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	form := e.slash(staffID, subNew).modal
	inputs, menu := parts(t, form)
	if menu != nil || inputs[fieldShort].Required || !inputs[fieldTitle].Required || !inputs[fieldText].Required {
		t.Fatalf("form %+v", form)
	}
	got := e.fill(staffID, form, false, "Down", "Back soon.", "", nil)
	wantText(t, "preview", got.text, "## Down\nBack soon.\n-# Updated "+today)
	wantText(t, "discarded", e.press(staffID, got.buttons["Discard"]).text, "Discarded.")
	if log := e.logs.String(); !strings.Contains(log, "did=discarded") || !strings.Contains(log, "title=Down by="+staffID.String()) {
		t.Errorf("who discarded what isn't logged: %s", log)
	}
	wantText(t, "discarded twice", e.press(staffID, got.buttons["Discard"]).text, "Discarded.")
	wantText(t, "post of a discarded one", e.press(staffID, got.buttons["Post"]).text, "This update was discarded.")
	wantText(t, "edit of a discarded one", e.press(staffID, got.buttons["Edit"]).text, "This update was discarded.")
}

// TestUpdatePreviewEdit: Edit under the preview opens the form as the draft is, and the preview follows.
func TestUpdatePreviewEdit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	first := e.fill(staffID, e.slash(staffID, subNew, "extension", alpha).modal, false, "One", "Text.", "Short.", []string{alpha})
	e.advance(time.Second)
	edit := e.press(staffID, first.buttons["Edit"]).modal
	if in, _ := parts(t, edit); in[fieldTitle].Value != "One" || in[fieldText].Value != "Text." || in[fieldShort].Value != "Short." {
		t.Fatalf("form %+v", edit)
	}
	got := e.fill(staffID, edit, true, "Two", "Text.", "Short.", []string{})
	if got.kind != discord.InteractionResponseTypeDeferredUpdateMessage || len(got.after) != 0 {
		t.Errorf("not in the preview: %+v", got)
	}
	wantText(t, "preview", got.text, "## Two\nText.\n-# Updated <t:1797156001:D>\n"+nobodyTold+"\nShort answer: Short.")
	// The preview from before is out of date: nothing happens but that it is brought up to date.
	e.advance(time.Second)
	for _, button := range []string{"Post", "Discard"} {
		old := e.press(otherID, first.buttons[button])
		if !strings.HasPrefix(old.text, "## Two\n") || !slices.Equal(old.after, []string{"Update changed since you opened it."}) {
			t.Errorf("%s of an old preview: %+v", button, old)
		}
		e.wantStatus(e.only(StateDraft), StatusDraft)
	}
	e.press(staffID, got.buttons["Post"])
	u := e.only(StateUp)
	wantText(t, "discard once posted", e.press(staffID, got.buttons["Discard"]).text, "Posted: "+linkTo(&u))
	wantText(t, "edit once posted", e.press(staffID, got.buttons["Edit"]).text, "Posted: "+linkTo(&u))
}

// TestUpdateEdit: the form is filled in with what the update says, saves at once, and leaves alone what it hasn't.
func TestUpdateEdit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := input("Down", alpha, beta)
	in.Names, in.Publish = []string{"Something Else"}, false
	u := e.up(in)
	e.advance(time.Hour)
	form := e.slash(otherID, subEdit, "update", u.id.String()).modal
	inputs, menu := parts(t, form)
	if inputs[fieldTitle].Value != "Down" || inputs[fieldText].Value != in.Text || inputs[fieldShort].Value != in.Short || !inputs[fieldShort].Required || len(menu.Options) != 2 {
		t.Fatalf("form %+v", form)
	}
	got := e.fill(otherID, form, false, "Down", "Works again.", "Update it.", []string{beta})
	u = e.again(u)
	wantText(t, "saved", got.text, "Saved: "+linkTo(&u))
	if u.editedBy != otherID || u.publish || !slices.Equal(pkgsOf(&u), []string{beta, ""}) || u.short != "Update it." {
		t.Errorf("after the edit: %+v", u)
	}
	e.wantPosts(news, u)
	// A form that comes back without its choice of extensions has none chosen.
	e.advance(time.Minute)
	e.fill(otherID, e.slash(otherID, subEdit, "update", "down").modal, false, "Down", "Text.", "Update it.", nil)
	if u = e.again(u); !slices.Equal(pkgsOf(&u), []string{""}) {
		t.Errorf("extensions %v", pkgsOf(&u))
	}
	// Discord doesn't take the edit: the change stands, and the answer says so.
	e.advance(time.Minute)
	e.rest.next(discordtest.MethodUpdateMessage, fate{err: down()})
	got = e.fill(otherID, e.slash(otherID, subEdit, "update", u.id.String()).modal, false, "Down", "Once more.", "Update it.", nil)
	if !strings.HasPrefix(got.text, "Saved: "+linkTo(&u)+"\nNot updated yet.") {
		t.Errorf("an edit Discord doesn't take: %q", got.text)
	}
}

// TestUpdateEditDraft: an edit of a draft ends in its preview, which is how a preview that was dismissed comes back.
func TestUpdateEditDraft(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.draft(input("Down"))
	got := e.fill(otherID, e.slash(otherID, subEdit, "update", u.id.String()).modal, false, u.title, u.text, "", nil)
	wantText(t, "preview", got.text, "## Down\n"+u.text+"\n-# Updated "+today)
	e.press(otherID, got.buttons["Post"])
	e.wantPosts(news, e.only(StateUp))
}

// nobodyTold is what the preview of a draft says that has a short answer and is about nothing.
const nobodyTold = "No extension: nobody is told. Add one with /update edit."

// TestUpdatePreviewNobodyTold: the preview says that nobody is told of a draft with a short answer that is about
// nothing, and only of such a one. It can be posted all the same.
func TestUpdatePreviewNobodyTold(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, tt := range []struct {
		name, short string
		pkgs, names []string
		want        bool
	}{
		{name: "short answer alone", short: "Short.", want: true},
		{name: "no short answer"},
		{name: "extension", short: "Short.", pkgs: []string{alpha}},
		{name: "other name", short: "Short.", names: []string{"Something Else"}},
	} {
		u := e.draft(Input{Title: tt.name, Text: "Text.", Short: tt.short, Extensions: tt.pkgs, Names: tt.names})
		form := e.slash(staffID, subEdit, "update", u.id.String()).modal
		got := e.fill(staffID, form, false, u.title, u.text, u.short, tt.pkgs)
		if strings.Contains(got.text, nobodyTold) != tt.want || strings.Contains(got.text, "nobody") != tt.want || got.buttons["Post"] == "" {
			t.Errorf("%s: %+v", tt.name, got)
		}
		if tt.want {
			e.press(staffID, got.buttons["Post"])
			e.wantPosts(news, e.only(StateUp))
		}
	}
}

// values are what a form's choice of extensions offers.
func values(t *testing.T, m *discord.ModalCreate) []string {
	t.Helper()
	if m == nil {
		t.Fatal("no form")
	}
	_, menu := parts(t, m)
	if menu == nil {
		return nil
	}
	out := make([]string, len(menu.Options))
	for i, o := range menu.Options {
		out[i] = o.Value
	}
	return out
}

func wantPkgs(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

// TestUpdateEditAdd: the extensions given to /update edit are in the form after the update's own, and those that come
// back chosen are added at the end, in a draft and in one that is up. The command alone saves nothing.
func TestUpdateEditAdd(t *testing.T) {
	t.Parallel()
	for _, up := range []bool{false, true} {
		t.Run(fmt.Sprintf("up %t", up), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			in := input("Down", beta)
			in.Names = []string{"Something Else"}
			u := e.draft(in)
			if up {
				e.advance(time.Second)
				u = e.post(u)
			}
			e.advance(time.Second)
			// Given twice, by package and by name, and one it has already.
			form := e.slash(otherID, subEdit, "update", u.id.String(), "extension", gamma, "extension2", "Gamma", "extension3", beta).modal
			wantPkgs(t, "form", values(t, form), beta, gamma)
			if now := e.again(u); !now.updatedAt.Equal(u.updatedAt) || len(now.names) != 2 {
				t.Errorf("saved by the command: %+v", now)
			}
			got := e.fill(otherID, form, false, u.title, u.text, u.short, []string{beta, gamma})
			u = e.again(u)
			wantPkgs(t, "added", pkgsOf(&u), beta, gamma, "")
			if up {
				wantText(t, "saved", got.text, "Saved: "+linkTo(&u))
				e.wantPosts(news, u)
			} else if !strings.Contains(got.text, "\nExtensions: Beta · en, Gamma · en\n") {
				t.Errorf("preview %q", got.text)
			}
			// The same form again adds nothing twice.
			wantText(t, "sent twice", e.fill(otherID, form, false, u.title, u.text, u.short, []string{beta, gamma}).text, "Update changed since you opened it.")
			// Only one it has: nothing changes.
			e.advance(time.Second)
			form = e.slash(otherID, subEdit, "update", u.id.String(), "extension2", gamma).modal
			wantPkgs(t, "form with one it has", values(t, form), beta, gamma)
			e.fill(otherID, form, false, u.title, u.text, u.short, []string{beta, gamma})
			// One given is taken out again in the form, and one of its own.
			e.advance(time.Second)
			u = e.again(u)
			form = e.slash(otherID, subEdit, "update", u.id.String(), "extension", alpha).modal
			e.fill(otherID, form, false, u.title, u.text, u.short, []string{gamma})
			u = e.again(u)
			wantPkgs(t, "taken out", pkgsOf(&u), gamma, "")
		})
	}
}

// TestUpdateEditAddToNothing: one that is up and about nothing is told of once it has an extension, which needs a short
// answer.
func TestUpdateEditAddToNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Down"))
	e.advance(time.Second)
	if u.told() {
		t.Error("told before")
	}
	form := e.slash(staffID, subEdit, "update", u.id.String(), "extension", beta, "extension2", alpha).modal
	inputs, _ := parts(t, form)
	if !inputs[fieldShort].Required {
		t.Error("short answer not required")
	}
	wantPkgs(t, "form", values(t, form), beta, alpha)
	// In the order the form gives them.
	e.fill(staffID, form, false, u.title, u.text, "Short.", []string{alpha, beta})
	u = e.again(u)
	wantPkgs(t, "added", pkgsOf(&u), alpha, beta)
	if !u.told() {
		t.Error("not told")
	}
	e.wantPosts(news, u)
}

// TestUpdateEditAddRefused: what can't be added is refused, before the form where that is known, and the post stays as
// it is.
func TestUpdateEditAddRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ended := e.up(input("Over"))
	e.end(ended)
	wantText(t, "ended", e.slash(staffID, subEdit, "update", ended.id.String(), "extension", alpha).text, "Ended.")
	u := e.up(input("Down"))
	e.advance(time.Second)
	wantText(t, "no such extension", e.slash(staffID, subEdit, "update", u.id.String(), "extension", "nope").text, "nope isn't listed.")
	form := e.slash(staffID, subEdit, "update", u.id.String(), "extension", alpha, "extension2", beta).modal
	// The post had room for its text, and has none for a last line with extensions.
	long := strings.Repeat("x", MaxPost-frameRoom()-discordfmt.Units(u.title))
	got := e.fill(staffID, form, false, u.title, long, "Short.", []string{alpha})
	wantText(t, "too long", got.text, fmt.Sprintf("%d characters too long.", roomOf("Alpha")))
	if !strings.Contains(got.file, long) {
		t.Errorf("file %q", got.file)
	}
	// One leaves the repositories before the form comes back.
	extindextest.Remove(t, e.pool, discordtest.GuildID, repoA, e.clk.Now(), beta)
	got = e.fill(staffID, form, false, "Title", " Text", "Short", []string{alpha, beta})
	wantText(t, "no longer listed", got.text, beta+" isn't listed.")
	wantText(t, "file", got.file, typedBack)
	if now := e.again(u); !now.updatedAt.Equal(u.updatedAt) || len(now.names) != 0 {
		t.Errorf("saved: %+v", now)
	}
	e.wantPosts(news, u)
}

// TestUpdateEditAddKeeps: one of the update's own that is no longer listed stays when another is added.
func TestUpdateEditAddKeeps(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.draft(input("Down", beta))
	extindextest.Remove(t, e.pool, discordtest.GuildID, repoA, e.clk.Now(), beta)
	form := e.slash(staffID, subEdit, "update", u.id.String(), "extension", alpha).modal
	e.fill(staffID, form, false, u.title, u.text, u.short, []string{beta, alpha})
	u = e.again(u)
	wantPkgs(t, "extensions", pkgsOf(&u), beta, alpha)
}

// TestUpdateEditAddRoom: given extensions the form or the update has no room for are refused before the form opens;
// one the update has already never is, also when the form can't have it.
func TestUpdateEditAddRoom(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pkgs := make([]string, MaxExtensions+1)
	for i := range pkgs {
		pkgs[i] = fmt.Sprintf("app.example.en.x%02d", i)
	}
	long := "app." + strings.Repeat("y", 150)
	e.list(repoB, "1.4.1", append(slices.Clone(pkgs), long)...)
	const full, many = "The form holds 25 extensions. Change them on the dashboard.", "Over 30 extensions."
	for _, tt := range []struct {
		name  string
		own   []string
		given []string
		want  string
		form  int
	}{
		{name: "last places", own: pkgs[:22], given: pkgs[22:25], form: 25},
		{name: "one over the form", own: pkgs[:23], given: pkgs[23:26], want: full},
		{name: "one place, two of three its own", own: pkgs[:24], given: []string{pkgs[0], pkgs[24], pkgs[23]}, form: 25},
		{name: "full, given its own", own: pkgs[:30], given: []string{pkgs[0], pkgs[29]}, form: 25},
		{name: "one the form can't have takes no place", own: append([]string{long}, pkgs[:24]...), given: pkgs[24:25], form: 25},
		{name: "over the update", own: pkgs[:28], given: pkgs[28:31], want: many},
		{name: "up to the update", own: pkgs[:28], given: pkgs[28:30], want: full},
	} {
		u := e.draft(input(tt.name, tt.own...))
		pairs := []string{"update", u.id.String()}
		for i, pkg := range tt.given {
			pairs = append(pairs, extensionOptions()[i], pkg)
		}
		got := e.slash(staffID, subEdit, pairs...)
		wantText(t, tt.name, got.text, tt.want)
		if (got.modal != nil) != (tt.form > 0) {
			t.Errorf("%s: %+v", tt.name, got)
			continue
		}
		if tt.form == 0 {
			continue
		}
		offered := values(t, got.modal)
		if len(offered) != tt.form {
			t.Errorf("%s: %d in the form, want %d", tt.name, len(offered), tt.form)
		}
		e.fill(staffID, got.modal, false, u.title, u.text, u.short, offered)
		want := slices.Clone(tt.own)
		for _, pkg := range tt.given {
			if !slices.Contains(want, pkg) {
				want = append(want, pkg)
			}
		}
		u = e.again(u)
		wantPkgs(t, tt.name, pkgsOf(&u), want...)
	}
}

// TestUpdateEditOldForm: a form opened by a version of the bot whose /update edit took no extensions means the same.
func TestUpdateEditOldForm(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Down", alpha, beta))
	e.advance(time.Second)
	old := &discord.ModalCreate{CustomID: fmt.Sprintf("/updates/edit/%s/%d", u.id, u.updatedAt.UnixMicro())}
	got := e.fill(staffID, old, false, u.title, "New.", u.short, []string{beta})
	u = e.again(u)
	wantText(t, "saved", got.text, "Saved: "+linkTo(&u))
	wantPkgs(t, "extensions", pkgsOf(&u), beta)
	e.wantPosts(news, u)
}

// typedBack is the file of the form that says Title, Text and Short.
const typedBack = "Title:\nTitle\n\nText:\n Text\n\nShort answer:\nShort\n"

// TestUpdateRefused: whatever keeps a form from being saved, what was typed comes back as it was typed.
func TestUpdateRefused(t *testing.T) {
	t.Parallel()
	const stale, gone = "Update changed since you opened it.", "This update was discarded."
	tests := []struct {
		name    string
		sub     string // of the form
		up      bool   // of an edit: the update is up
		before  func(e *env, u update)
		extra   []string // picked
		want    string
		preview string // what the preview says after
	}{
		{name: "drafts full", sub: subNew, want: "50 drafts already.", before: func(e *env, _ update) {
			for range MaxDrafts {
				e.draft(input("Draft"))
			}
		}},
		{name: "extension no longer listed", sub: subNew, extra: []string{"app.example.en.a_b_c"}, want: "app.example.en.a\\_b\\_c isn't listed."},
		{name: "changed", sub: subEdit, before: func(e *env, u update) { e.edit(u, input("Other")) }, want: stale, preview: "## Other\n"},
		{name: "changed once up", sub: subEdit, up: true, before: func(e *env, u update) { e.edit(u, input("Other")) }, want: stale, preview: "Posted: "},
		{name: "posted", sub: subEdit, before: func(e *env, u update) { e.post(u) }, want: stale, preview: "Posted: "},
		{name: "ended", sub: subEdit, up: true, before: func(e *env, u update) { e.end(u) }, want: stale, preview: "Ended."},
		{name: "discarded", sub: subEdit, before: func(e *env, u update) {
			_, err := e.m.drop(e.t.Context(), u.id, time.Time{})
			must(e, 0, err)
		}, want: gone, preview: gone},
		{name: "off", sub: subEdit, up: true, before: func(e *env, _ update) { e.m.EnterOff(e.t.Context()) }, want: "Status updates are Off."},
		{name: "database gone", sub: subNew, before: func(e *env, _ update) { e.pool.Close() }, want: "Error. Logged."},
		{name: "database gone in an edit", sub: subEdit, before: func(e *env, _ update) { e.pool.Close() }, want: "Error. Logged."},
	}
	for _, tt := range tests {
		for _, preview := range []bool{false, true} {
			if preview && tt.sub == subNew {
				continue // no preview has it
			}
			t.Run(fmt.Sprintf("%s/%t", tt.name, preview), func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				var u update
				var form *discord.ModalCreate
				if tt.sub == subNew {
					form = e.slash(staffID, subNew).modal
				} else {
					u = e.draft(input("Down"))
					e.advance(time.Second)
					if tt.up {
						u = e.post(u)
					}
					form = e.slash(staffID, subEdit, "update", u.id.String()).modal
				}
				e.advance(time.Second)
				if tt.before != nil {
					tt.before(e, u)
				}
				got := e.fill(staffID, form, preview, "Title", " Text", "Short", tt.extra)
				why := got.text
				if preview {
					why = strings.Join(got.after, "|")
					if !strings.HasPrefix(got.text, tt.preview) || (tt.preview == "") != (got.text == "") {
						t.Errorf("the preview says %q, want %q", got.text, tt.preview)
					}
				}
				wantText(t, "refusal", why, tt.want)
				wantText(t, "file", got.file, typedBack)
			})
		}
	}
}

// TestUpdateFieldsRefused: each refusal of a field has a line, and nothing is saved.
func TestUpdateFieldsRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	form := e.slash(staffID, subNew, "extension", alpha).modal
	long := strings.Repeat("x", MaxTitle)
	for _, tt := range []struct{ title, text, short, want string }{
		{" ", "Text", "", "Title missing.\nShort answer missing."},
		{long, strings.Repeat("y", MaxPost-frameRoom()-1), "Short", fmt.Sprintf("%d characters too long.", MaxTitle-1+roomOf("Alpha"))},
		{"Title", "\n", "Short", "Text missing."},
	} {
		got := e.fill(staffID, form, false, tt.title, tt.text, tt.short, []string{alpha})
		wantText(t, "refusal", got.text, tt.want)
		if !strings.Contains(got.file, tt.title) || !strings.Contains(got.file, tt.text) || !strings.Contains(got.file, tt.short) {
			t.Errorf("file %q", got.file)
		}
	}
	// Mended, it is written; then what the same form says otherwise isn't.
	e.fill(staffID, form, false, "Title", "Text", "Short", []string{alpha})
	got := e.fill(staffID, form, false, "Title", "Other", "Short", []string{alpha})
	wantText(t, "written already", got.text, "Already saved.")
	wantText(t, "file", got.file, "Title:\nTitle\n\nText:\nOther\n\nShort answer:\nShort\n")
	if u := e.only(StateDraft); u.text != "Text" {
		t.Errorf("draft %q", u.text)
	}
}

// TestUpdateTwoEditors: of two who open the same update, the second to save is refused and keeps the text.
func TestUpdateTwoEditors(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Down"))
	e.advance(time.Second)
	one, two := e.slash(staffID, subEdit, "update", u.id.String()).modal, e.slash(otherID, subEdit, "update", u.id.String()).modal
	e.fill(staffID, one, false, "One", "Text", "", nil)
	e.advance(time.Second)
	got := e.fill(otherID, two, false, "Two", "Mine", "", nil)
	wantText(t, "the second", got.text, "Update changed since you opened it.")
	wantText(t, "file", got.file, "Title:\nTwo\n\nText:\nMine\n")
	u = e.again(u)
	wantText(t, "title", u.title, "One")
	e.wantPosts(news, u)
}

// TestUpdateLimits: an update at every limit fits its form, its preview and its post; the extensions the form has no
// place for stay.
func TestUpdateLimits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pkgs := make([]string, MaxExtensions)
	for i := range pkgs {
		pkgs[i] = fmt.Sprintf("app.example.en.%s%02d", strings.Repeat("x", 60), i)
	}
	long := "app." + strings.Repeat("y", 150)
	pkgs[1] = long // no option can have it
	e.list(repoB, "1.4.1", pkgs...)
	in := Input{Title: strings.Repeat("😀", MaxTitle), Short: strings.Repeat("😀", MaxShort), Extensions: pkgs, Publish: true}
	for i := range MaxNames {
		in.Names = append(in.Names, strings.Repeat("*", MaxName-5)+"name"+string(rune('a'+i)))
	}
	in.Text = strings.Repeat("*", MaxPost-frameRoom()-2*MaxTitle-roomOf("X"+strings.Repeat("x", 70))*2-roomOf("Y"+strings.Repeat("y", 149)))
	u := e.draft(in)
	form := e.slash(staffID, subEdit, "update", u.id.String()).modal
	_, menu := parts(t, form)
	if len(menu.Options) != 25 {
		t.Fatalf("%d options", len(menu.Options))
	}
	picked := make([]string, 0, 24)
	for _, o := range menu.Options[1:] {
		picked = append(picked, o.Value)
	}
	got := e.fill(staffID, form, false, u.title, u.text, u.short, picked)
	u = e.again(u)
	if want := pkgs[1:]; !slices.Equal(pkgsOf(&u)[:len(pkgs)-1], want) || len(u.names) != len(want)+MaxNames {
		t.Errorf("extensions %v", pkgsOf(&u))
	}
	e.advance(time.Second)
	e.press(staffID, got.buttons["Post"])
	e.wantPosts(news, u)
}

// TestUpdatePostRefused: a refused post leaves the draft and its preview as they were.
func TestUpdatePostRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	first := e.fill(staffID, e.slash(staffID, subNew).modal, false, "Down", "Text", "", nil)
	refused := func(what, want string) {
		t.Helper()
		got := e.press(staffID, first.buttons["Post"])
		if got.text != "" || !slices.Equal(got.after, []string{want}) {
			t.Errorf("%s: %+v, want %q", what, got, want)
		}
		e.wantStatus(e.only(StateDraft), StatusDraft)
	}
	e.set.Set(Settings{Channel: mute})
	refused("no permission", "Missing: Send Messages.")
	e.set.Set(Settings{Channel: unknown})
	refused("no such channel", "Channel deleted.")
	e.set.Set(Settings{})
	refused("no channel", "No channel set.")
	wantText(t, "new without a channel", e.slash(staffID, subNew).text, "No channel set.")
	e.set.Set(Settings{Channel: news})
	e.rest.next(discordtest.MethodCreateMessage, fate{lost: true})
	wantText(t, "no answer", e.press(staffID, first.buttons["Post"]).text, "Not confirmed.")
}

// TestUpdateEnd: it asks, naming what links to the post, and ends what was asked about.
func TestUpdateEnd(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Down *now*"))
	wantText(t, "nothing links", e.slash(staffID, subEnd, "update", u.id.String()).text, "End Down \\*now\\*?\n"+linkTo(&u))
	linking := input("Linking")
	linking.Text = "See " + linkTo(&u)
	e.draft(linking)
	e.advance(time.Second)
	ask := e.slash(staffID, subEnd, "update", u.id.String())
	wantText(t, "question", ask.text, "End Down \\*now\\*?\n"+linkTo(&u)+"\nLinked in: Linking")
	e.wantStatus(u, StatusUp)
	// Changed meanwhile, it asks again.
	e.edit(u, input("Down"))
	again := e.press(staffID, ask.buttons["End"])
	if !strings.HasPrefix(again.text, "End Down?") || !slices.Equal(again.after, []string{"Update changed since you opened it."}) {
		t.Errorf("changed since: %+v", again)
	}
	e.wantStatus(u, StatusUp)
	e.rest.next(discordtest.MethodDeleteMessage, fate{err: down()})
	got := e.press(staffID, again.buttons["End"])
	if !strings.HasPrefix(got.text, "Ended. The post isn't deleted yet.") || len(got.buttons) != 0 {
		t.Errorf("a post Discord doesn't delete: %+v", got)
	}
	if u = e.again(u); u.endedBy != staffID {
		t.Errorf("ended by %d", u.endedBy)
	}
	e.advance(time.Hour)
	e.check()
	wantText(t, "pressed twice", e.press(otherID, again.buttons["End"]).text, "Ended.")
	wantText(t, "ended", e.slash(staffID, subEnd, "update", u.id.String()).text, "Ended.")
	wantText(t, "edit of an ended one", e.slash(staffID, subEdit, "update", u.id.String()).text, "Ended.")
}

// TestUpdateEndMany: the question fits a message however much links to the post.
func TestUpdateEndMany(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input(strings.Repeat("*", MaxTitle)))
	for i := range 40 {
		in := input(strings.Repeat("_", 90) + fmt.Sprint(i))
		in.Text = linkTo(&u)
		e.draft(in)
	}
	if got := e.slash(staffID, subEnd, "update", u.id.String()); !strings.HasSuffix(got.text, " more") {
		t.Errorf("question %q", got.text)
	}
}

func names(cs []discord.AutocompleteChoiceString) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Name
	}
	return out
}

// TestUpdateCompleteExtension: extensions that share a name are told apart, by language or package, at Discord's
// limits.
func TestUpdateCompleteExtension(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pkg := func(id, name string, langs ...string) extindex.Package {
		return extindex.Package{Pkg: id, Name: name, Code: 1, Version: "1.4.1", Langs: langs, Content: extindex.ContentSafe}
	}
	wide, tail := strings.Repeat("Long ", 40), strings.Repeat("z", 84)
	stored := append(make([]extindex.Package, 0, 36), []extindex.Package{
		pkg("app.example.en.same", "Same", "en"), pkg("app.example.fr.same", "Same", "fr"), pkg("app.example.fr.same2", "Same", "fr"),
		pkg("app.example."+tail+"1", wide, "en"), pkg("app.example."+tail+"2", wide, "en"),
		pkg("app.example."+strings.Repeat("w", 100), "Toolong", "en"),
	}...)
	for i := range 30 {
		stored = append(stored, pkg(fmt.Sprintf("app.example.en.many%02d", i), fmt.Sprintf("Many %02d", i), "en"))
	}
	extindextest.Store(t, e.pool, discordtest.GuildID, repoB, e.clk.Now(), nil, stored...)
	if got, want := names(e.complete(subNew, "extension", alpha, "extension2", "same")),
		[]string{"Same · en", "Same · fr · app.example.fr.same", "Same · fr · app.example.fr.same2"}; !slices.Equal(got, want) {
		t.Errorf("same name: %q, want %q", got, want)
	}
	both := e.fill(staffID, e.slash(staffID, subNew, "extension", "app.example.en.same", "extension2", "app.example.fr.same").modal, false,
		"Title", "Text", "Short", []string{"app.example.en.same", "app.example.fr.same"})
	if !strings.HasSuffix(both.text, "Extensions: Same · en, Same · fr") {
		t.Errorf("preview %q", both.text)
	}
	if got := e.complete(subNew, "extension3", "long"); len(got) != 2 || got[0].Name == got[1].Name {
		t.Errorf("long names: %q", names(got))
	}
	if got := e.complete(subNew, "extension", "many"); len(got) != 25 {
		t.Errorf("%d of 30", len(got))
	}
	if got := e.complete(subNew, "extension", "toolong"); len(got) != 0 {
		t.Errorf("a package no choice can have: %q", names(got))
	}
	wantText(t, "typed name of several", e.slash(staffID, subNew, "extension", "Same").text, "Several named Same. Pick one from the list.")
	wantText(t, "typed name of none", e.slash(staffID, subNew, "extension", "no\x00*pe*").text, "no\\*pe\\* isn't listed.")
}

// TestUpdateCompleteUpdate: edit offers what is up, then drafts; end what is up. Ended ones aren't offered.
func TestUpdateCompleteUpdate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.end(e.up(input("Search over")))
	e.advance(time.Minute)
	down := e.up(input("Search down"))
	e.advance(time.Minute)
	draft := e.draft(input("Sëarch draft"))
	if got, want := names(e.complete(subEdit, "update", "search")),
		[]string{"Search down · 2026-12-13 10:01 UTC", "Sëarch draft · Draft · 2026-12-13 10:02 UTC"}; !slices.Equal(got, want) {
		t.Errorf("edit offers %q, want %q", got, want)
	}
	if got := e.complete(subEnd, "update", ""); len(got) != 1 || got[0].Value != down.id.String() {
		t.Errorf("end offers %+v", got)
	}
	if got := e.complete(subEdit, "update", "down se"); len(got) != 1 {
		t.Errorf("both words: %+v", got)
	}
	// The other options of edit offer extensions, whatever update is given.
	for _, option := range extensionOptions() {
		if got := names(e.complete(subEdit, "update", down.id.String(), option, "alp")); !slices.Equal(got, []string{"Alpha · en"}) {
			t.Errorf("%s offers %q", option, got)
		}
	}
	for range 30 {
		e.draft(input(strings.Repeat("😀", MaxTitle)))
	}
	if got := e.complete(subEdit, "update", ""); len(got) != 25 {
		t.Errorf("%d of 32", len(got))
	}
	wantText(t, "typed title of several", e.slash(staffID, subEdit, "update", strings.Repeat("😀", MaxTitle)).text,
		"Several named "+strings.Repeat("😀", MaxTitle)+". Pick one from the list.")
	for sub, value := range map[string]string{subEnd: draft.id.String(), subEdit: "nothing"} {
		wantText(t, sub, e.slash(staffID, sub, "update", value).text, "Not found.")
	}
	wantText(t, "discarded", e.slash(staffID, subEdit, "update", uuid.New().String()).text, "This update was discarded.")
}

// TestUpdateForged: a custom ID that isn't the bot's does nothing, and what was typed still comes back.
func TestUpdateForged(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.draft(input("Down"))
	for _, id := range []string{"/updates/post/x/1", "/updates/discard/x/1", "/updates/change/x/1"} {
		wantText(t, id, e.press(staffID, id).text, "This update was discarded.")
	}
	for _, id := range []string{"/updates/new/x", "/updates/edit/x/1"} {
		got := e.fill(staffID, &discord.ModalCreate{CustomID: id}, false, "Title", " Text", "Short", nil)
		wantText(t, id, got.text+got.file, "This update was discarded."+typedBack)
	}
	e.only(StateDraft)
}

// TestUpdateDatabaseGone: a command and a button without a database fail, for the host to answer.
func TestUpdateDatabaseGone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Down"))
	e.pool.Close()
	for _, sub := range []string{subEdit, subEnd} {
		if _, err := e.send(discord.InteractionTypeApplicationCommand, staffID,
			fmt.Sprintf(`{"type":1,"id":"4","name":"update","options":[{"type":1,"name":%q,"options":[%s]}]}`, sub, options("", "update", "x")), false); err == nil {
			t.Errorf("/update %s doesn't fail", sub)
		}
	}
	for _, do := range []string{doPost, doChange, doDiscard, doEnd} {
		if _, err := e.send(discord.InteractionTypeComponent, staffID, fmt.Sprintf(`{"custom_id":%q,"component_type":2}`, buttonID(do, &u)), true); err == nil {
			t.Errorf("%s doesn't fail", do)
		}
	}
}

// submitIn sends data, a form, with ctx as the interaction's context and the deferral failing with lost.
func (e *env) submitIn(ctx context.Context, data string, lost error) error {
	e.t.Helper()
	ev, got := discordtest.Interaction(e.client, interaction(discord.InteractionTypeModalSubmit, staffID, data, ""))
	got.Fail(lost)
	var failed error
	r := handler.New()
	r.DefaultContext(func() context.Context { return ctx })
	r.Error(func(_ *handler.InteractionEvent, err error) { failed = err })
	r.Route("/"+Name, e.m.Components)
	r.OnEvent(ev)
	return failed
}

// TestUpdateSavedAnyway: a form is saved, and answered in time of its own, when Discord's answer to the deferral is
// lost and when the interaction is over. Sent again, a new one is the same draft, and an edit comes back as a file.
func TestUpdateSavedAnyway(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		over bool
		lost error
	}{{"no answer", false, errLost}, {"over", true, nil}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.over {
				cancel()
			}
			e := newEnv(t)
			answered := func(want string) {
				t.Helper()
				calls := e.rest.Calls()
				last, edits := calls[len(calls)-1], e.rest.Edits()
				if last.Method != discordtest.MethodUpdateInteractionResponse || last.CtxDone || !strings.HasPrefix(*edits[len(edits)-1].Content, want) {
					t.Errorf("last call %+v, answers %+v", last, edits)
				}
			}
			form := e.slash(staffID, subNew).modal
			if err := e.submitIn(ctx, submission(t, form, "One", "Text", "", nil), tt.lost); err != nil {
				t.Error(err)
			}
			answered("## One\n")
			u := e.only(StateDraft)
			e.fill(staffID, form, false, "One", "Text", "", nil)
			e.only(StateDraft)
			e.advance(time.Second)
			edit := e.slash(staffID, subEdit, "update", u.id.String()).modal
			if err := e.submitIn(ctx, submission(t, edit, "Two", "Text", "", nil), tt.lost); err != nil {
				t.Error(err)
			}
			answered("## Two\n")
			wantText(t, "saved", e.again(u).title, "Two")
			got := e.fill(staffID, edit, false, "Two", "Text", "", nil)
			wantText(t, "sent again", got.text+"|"+got.file, "Update changed since you opened it.|Title:\nTwo\n\nText:\nText\n")
		})
	}
}

// TestUpdatePostBehind: an answer says what of the post isn't as it should be, and why.
func TestUpdatePostBehind(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	edited := func(u update) string {
		t.Helper()
		e.advance(time.Second)
		return e.fill(staffID, e.slash(staffID, subEdit, "update", u.id.String()).modal, false, u.title, u.text+".", "", nil).text
	}
	d := e.draft(input("Unpublished"))
	e.rest.next(discordtest.MethodCrosspostMessage, fate{err: forbidden()})
	got := e.press(staffID, buttonID(doPost, &d)).text
	d = e.again(d)
	wantText(t, "not published", got, "Posted: "+linkTo(&d)+"\nNot published yet.\n"+e.m.problem(&d).why.English())
	if e.m.problem(&d).why.ID == "" {
		t.Error("no reason")
	}
	gone := e.up(input("Gone"))
	deliver(e, discordtest.GuildMessageDelete(e.client, discordtest.GuildID, news, gone.post.message))
	wantText(t, "post gone", edited(gone), "Saved.\nPost gone.")
	lost := e.draft(input("Lost"))
	e.rest.next(discordtest.MethodCreateMessage, fate{err: errLost})
	e.press(staffID, buttonID(doPost, &lost))
	if got := edited(lost); !strings.HasPrefix(got, "Saved.\nNot confirmed.") {
		t.Errorf("not confirmed: %q", got)
	}
}

// commandsOnly is the module's commands and buttons alone, so the host runs them without its job.
type commandsOnly struct{ m *Module }

func (commandsOnly) Name() string                           { return Name }
func (c commandsOnly) Commands() []core.Command             { return c.m.Commands() }
func (c commandsOnly) Components(r handler.Router)          { c.m.Components(r) }
func (c commandsOnly) ComponentCaps() map[string]core.CapID { return c.m.ComponentCaps() }

// TestUpdateWithoutTheRight: a member without updates.manage gets nothing done, nor to see anything, by a command,
// its options, a form or a button.
func TestUpdateWithoutTheRight(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.draft(input("Down"))
	e.client.Caches.AddRole(discord.Role{ID: staffRole, GuildID: discordtest.GuildID})
	h := host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID, Intents: gateway.IntentGuilds, Inline: true,
		Access: accesstest.Live(t, accesstest.NewDoc(accesstest.Roles([]snowflake.ID{staffRole}, nil)), e.m), Members: e.client.Caches,
	}, slog.New(slog.DiscardHandler))
	if err := errors.Join(h.Register(commandsOnly{e.m}), h.Start(t.Context())); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	run := func(typ discord.InteractionType, user snowflake.ID, data string) discordtest.Response {
		t.Helper()
		ev, got := discordtest.Interaction(e.client, interaction(typ, user, data, ""))
		h.OnEvent(ev)
		all := got.All()
		if len(all) != 1 {
			t.Fatalf("%s: %+v", data, all)
		}
		return all[0]
	}
	edit := `{"type":1,"id":"4","name":"update","options":[{"type":1,"name":"edit","options":[` + options("update", "update", u.id.String()) + `]}]}`
	opened := run(discord.InteractionTypeApplicationCommand, staffID, edit)
	form, ok := opened.Data.(discord.ModalCreate)
	if !ok {
		t.Fatalf("staff got %+v", opened)
	}
	button := func(do string) string { return fmt.Sprintf(`{"custom_id":%q,"component_type":2}`, buttonID(do, &u)) }
	for _, tt := range []struct {
		typ  discord.InteractionType
		data string
	}{
		{discord.InteractionTypeApplicationCommand, edit},
		{discord.InteractionTypeComponent, button(doPost)},
		{discord.InteractionTypeComponent, button(doChange)},
		{discord.InteractionTypeComponent, button(doDiscard)},
		{discord.InteractionTypeComponent, button(doEnd)},
		{discord.InteractionTypeModalSubmit, submission(t, &form, "Title", "Text", "", nil)},
	} {
		if mc, ok := run(tt.typ, otherID, tt.data).Data.(discord.MessageCreate); !ok || mc.Content != "Not allowed." {
			t.Errorf("%s: %+v", tt.data, mc)
		}
	}
	if r, ok := run(discord.InteractionTypeAutocomplete, otherID, strings.Replace(edit, u.id.String(), "", 1)).Data.(discord.AutocompleteResult); !ok || len(r.Choices) != 0 {
		t.Errorf("choices %+v", r)
	}
	if now := e.only(StateDraft); !now.updatedAt.Equal(u.updatedAt) || now.title != u.title {
		t.Errorf("draft %+v", now)
	}
}

// TestUpdateCommandGates: every path, form and button is under updates.manage, and the command is offered while
// there is a channel.
func TestUpdateCommandGates(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.m.Commands()[0]
	for _, path := range []string{"/update/new", "/update/edit", "/update/end"} {
		if c.Caps[path] != CapManage || !c.Offered[path]() {
			t.Errorf("%s: %q, offered %t", path, c.Caps[path], c.Offered[path]())
		}
	}
	e.set.Set(Settings{})
	if c.Offered["/update/new"]() {
		t.Error("offered without a channel")
	}
	caps := e.m.ComponentCaps()
	for path, id := range caps {
		if id != CapManage {
			t.Errorf("%s: %q", path, id)
		}
	}
	if len(caps) != 6 || len(c.Caps) != 3 || core.CapID("") == CapManage {
		t.Errorf("caps %v and %v", caps, c.Caps)
	}
}
