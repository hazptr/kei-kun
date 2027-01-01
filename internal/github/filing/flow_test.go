package filing

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

const longForm = `name: Crash
description: It crashed
title: "[Crash] "
labels: [bug, crash]
body:
  - type: markdown
    attributes: {value: Thanks.}
  - type: input
    id: version
    attributes: {label: Version, placeholder: "1.2.3"}
    validations: {required: true}
  - type: dropdown
    id: system
    attributes: {label: System, options: [Old, New, Newer], default: 1}
    validations: {required: true}
  - type: textarea
    id: steps
    attributes: {label: Steps, value: "1. "}
  - type: checkboxes
    id: terms
    attributes:
      label: Terms
      options:
        - {label: I searched, required: true}
        - {label: I looked twice}
  - type: input
    id: more
    attributes: {label: More}
`

// TestPages walks a form of two pages: what is left, defaults, what was entered shown again, and the message
// before sending.
func TestPages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.gh.repos[0].files["crash.yml"] = longForm
	e.ready("crash.yml", "bug.yml")

	pick := e.command(alice, "new", "")
	if len(pick.picks) != 2 || pick.text != "What do you want to do? Pick one from the list." || !slices.Equal(pick.rows, []string{"Pick one"}) {
		t.Fatalf("picker %+v", pick)
	}
	m := e.pick(alice, pick.buttons["select"], pick.picks[0]).modal
	if m.Title != "Crash (1/2)" {
		t.Errorf("title %q", m.Title)
	}
	if l, ok := m.Components[0].(discord.LabelComponent); !ok || l.Label != "Title" || l.Description != "One short line: what is wrong, or what do you want?" {
		t.Errorf("first field %+v", m.Components[0])
	}
	in := inputs(m)
	if got := in[0].(discord.TextInputComponent).Value; got != "[Crash] " { //nolint:errcheck,forcetypeassert // the title is
		t.Errorf("title starts %q", got)
	}
	system, ok := in[2].(discord.StringSelectMenuComponent)
	if !ok || !system.Options[1].Default || system.Options[0].Default {
		t.Fatalf("select %+v", in[2])
	}
	card := e.fill(alice, m, true, "[Crash] Boom", "1.0", []string{system.Options[2].Value}, "1. Open")
	if want := "**Not finished yet: 1 of 2 parts done.** Press the green button to go on."; card.text != want ||
		!slices.Equal(card.rows, []string{"Next questions", "Change part 1"}) || card.styles["Next questions"] != discord.ButtonStyleSuccess ||
		card.styles["Change part 1"] != discord.ButtonStyleSecondary {
		t.Errorf("card %+v, want %q", card, want)
	}
	m = e.press(alice, card.buttons["Next questions"]).modal
	terms, ok := inputs(m)[0].(discord.CheckboxGroupComponent)
	if !ok || *terms.MinValues != 1 {
		t.Fatalf("boxes %+v", inputs(m)[0])
	}
	card = e.fill(alice, m, true, []string{terms.Options[1].Value}, "")
	if want := "**Something is missing: Terms.** Press the green button and fill it in."; card.text != want ||
		!slices.Equal(card.rows, []string{"Fill it in", "Change part 1"}) || card.styles["Fill it in"] != discord.ButtonStyleSuccess {
		t.Errorf("card %+v, want %q", card, want)
	}
	again := inputs(e.press(alice, card.buttons["Change part 1"]).modal)
	system, ok = again[2].(discord.StringSelectMenuComponent)
	if text, isText := again[3].(discord.TextInputComponent); !ok || !system.Options[2].Default || system.Options[1].Default || !isText || text.Value != "1. Open" {
		t.Errorf("page 1 again %+v", again)
	}
	review := e.fill(alice, e.press(alice, card.buttons["Fill it in"]).modal, true, []string{terms.Options[0].Value}, "")
	for _, want := range []string{textUnsent + "\n", `\[Crash\] Boom`, "### System\n\nNewer", "- [x] I searched"} {
		if !strings.Contains(review.text, want) {
			t.Errorf("review lacks %q:\n%s", want, review.text)
		}
	}
	if strings.Contains(review.text, "<!--") || strings.Contains(review.text, "you confirm") || strings.Contains(review.text, "bug, crash") {
		t.Errorf("review %s", review.text)
	}
	if e.index.asked.Title != "Boom" {
		t.Errorf("searched for %q", e.index.asked.Title)
	}

	parts := e.press(alice, review.buttons["Change something"])
	if parts.text != "Which part do you want to change?" || !slices.Equal(parts.rows, []string{"1: Title | 2: Terms", "Back"}) {
		t.Errorf("parts %+v", parts)
	}
	if got := e.press(alice, parts.buttons["Back"]); got.text != review.text {
		t.Errorf("back at %q", got.text)
	}
	if got := e.press(alice, parts.buttons["2: Terms"]).modal; got == nil || got.Title != "Crash (2/2)" {
		t.Errorf("part 2 opens %+v", got)
	}
	e.press(alice, review.buttons["Send"])
	e.work()
	if len(e.gh.made) != 1 || !slices.Equal(e.gh.made[0].in.Labels, []string{"bug", "crash"}) {
		t.Errorf("made %+v", e.gh.made)
	}
}

// TestSteps is all a member needs: the command, the form, Send.
func TestSteps(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	m := e.command(alice, "new", "")
	review := e.fill(alice, m.modal, false, "Broken", "")
	const want = textUnsent + "\nBroken\n### What\n\n_No response_\n\n" +
		"Everyone on the internet can read your report. It is posted on GitHub by project-bot. Your name isn't shown.\n" +
		"**Everything right? Press the green Send button.**"
	if review.text != want || !slices.Equal(review.rows, []string{"Send | Change something"}) ||
		review.styles["Send"] != discord.ButtonStyleSuccess || review.styles["Change something"] != discord.ButtonStyleSecondary {
		t.Errorf("review %+v, want %q", review, want)
	}
	if got := e.press(alice, review.buttons["Change something"]); got.modal == nil || len(inputs(got.modal)) != 2 {
		t.Errorf("one window opens at once: %+v", got)
	}
	if got := e.press(alice, review.buttons["Send"]); got.text != textSending || len(got.buttons) != 0 {
		t.Errorf("sent: %+v", got)
	}
}

// TestLeftDraft: whoever starts again sees the report that isn't sent, and may delete it for the one wanted now.
func TestLeftDraft(t *testing.T) {
	t.Parallel()
	const anew = "Delete it and start a new one"
	e := newEnv(t)
	e.gh.repos[0].files["crash.yml"] = longForm
	e.ready("crash.yml", "bug.yml")
	half := e.fill(alice, e.command(alice, "new", "Crash").modal, false, "[Crash] Boom", "1.0", []string{}, "")
	if !strings.HasPrefix(half.text, "**Something is missing: System.**") || half.buttons[anew] != "" {
		t.Errorf("half %+v", half)
	}
	back := e.command(alice, "new", "Bug")
	if want := textLeft + "\n" + half.text; back.text != want || !slices.Equal(back.rows, []string{"Fill it in | " + anew}) ||
		back.styles[anew] != discord.ButtonStyleSecondary {
		t.Errorf("back at %+v, want %q", back, want)
	}
	bug := e.press(alice, back.buttons[anew]).modal
	if bug == nil || bug.Title != "Bug" || e.drafts() != 0 {
		t.Fatalf("starts %+v with %d drafts", bug, e.drafts())
	}
	e.fill(alice, bug, true, "Broken", "x")
	e.public = true
	back = e.press(alice, idPrefix+pathStart)
	e.public = false
	if !strings.HasPrefix(back.text, textLeft+"\nBroken\n") || !slices.Equal(back.rows, []string{"Send | Change something | " + anew}) ||
		back.kind != discord.InteractionResponseTypeCreateMessage {
		t.Errorf("from the button %+v", back)
	}

	// A start that is refused deletes nothing, and the button of an old message not a newer report.
	e.set.MemberAge = 10 * 365 * duration.Day
	if got := e.press(alice, back.buttons[anew]); !strings.HasPrefix(got.text, "You joined this server too recently. Try again <t:") || e.drafts() != 1 {
		t.Errorf("refused %+v with %d drafts", got, e.drafts())
	}
	e.set.MemberAge = 0
	if got := e.press(alice, back.buttons[anew]); len(got.picks) != 2 || e.drafts() != 0 {
		t.Errorf("picker %+v with %d drafts", got, e.drafts())
	}
	e.fill(alice, bug, true, "Newer", "x")
	if got := e.press(alice, back.buttons[anew]); !strings.HasPrefix(got.text, textLeft+"\nNewer\n") || e.drafts() != 1 {
		t.Errorf("an old message's: %+v with %d drafts", got, e.drafts())
	}

	// One whose form isn't offered any more is in nobody's way.
	e.set.Forms = e.set.Forms[:1]
	if got := e.command(alice, "new", ""); got.modal == nil {
		t.Errorf("form gone: %+v", got)
	}
}

// TestOldButtons: the buttons of messages from before lead on, on a draft from before with its boxes unticked.
func TestOldButtons(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	body := simpleForm + "  - type: checkboxes\n    attributes: {label: Terms, options: [{label: I searched, required: true}]}\n"
	e.gh.repos[0].files["bug.yml"] = body
	e.ready("bug.yml")
	e.write(alice, "Broken", "x")
	form, err := issueform.Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	e.sql(`UPDATE github_drafts SET answers = jsonb_set(answers, ARRAY[$1], '{"picked": []}')`, form.Keys()[1])
	d, err := e.s.draftOf(t.Context(), e.pool, alice)
	if err != nil || d == nil {
		t.Fatalf("draft %+v, %v", d, err)
	}
	review := e.press(alice, idPrefix+"/filing/next/"+d.id)
	if !strings.HasPrefix(review.text, textUnsent) || !strings.Contains(review.text, "**By pressing Send you confirm:**\n• I searched\n") {
		t.Fatalf("next: %+v", review)
	}
	if got := e.press(alice, idPrefix+"/filing/pass/"+d.id); got.text != review.text || len(got.buttons) != len(review.buttons) {
		t.Errorf("pass: %+v", got)
	}
	for _, id := range []string{"/filing/card/" + d.id, "/filing/open/" + d.id + "/0"} {
		if got := e.press(alice, idPrefix+id); got.modal == nil {
			t.Errorf("%s: %+v", id, got)
		}
	}
	if got := e.press(alice, idPrefix+"/filing/open/"+d.id+"/1"); got.text != "Which part do you want to change?" {
		t.Errorf("a page that is gone: %+v", got)
	}
	if got := e.press(alice, idPrefix+"/filing/this/"+d.id+"/7"); !strings.HasPrefix(got.text, "Good, somebody already reported that: ") {
		t.Errorf("this: %+v", got)
	}
	if got := e.pick(alice, idPrefix+"/filing/pick/1", refOf(appRepo, "bug.yml")); !strings.HasPrefix(got.text, textLeft) {
		t.Errorf("pick: %+v", got)
	}
	page := e.press(alice, idPrefix+"/filing/open/"+d.id+"/0").modal
	if got := e.fill(alice, page, true, "Broken", "y"); !strings.HasPrefix(got.text, textUnsent) {
		t.Errorf("page: %+v", got)
	}
	if got := e.press(alice, review.buttons["Send"]); !strings.HasPrefix(got.text, textChanged) {
		t.Errorf("send of an old message: %+v", got)
	}
	if got := e.press(alice, idPrefix+"/filing/drop/"+d.id); got.text != "Your report was deleted. Nothing was sent." || e.drafts() != 0 {
		t.Errorf("drop: %+v", got)
	}
	for _, id := range []string{"/filing/next/", "/filing/pass/", "/filing/card/"} {
		if got := e.press(alice, idPrefix+id+d.id); got.text != textGone {
			t.Errorf("%s of a draft that is gone: %+v", id, got)
		}
	}
}

func TestNamedForm(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.gh.repos[0].files["crash.yml"] = longForm
	e.ready("crash.yml", "bug.yml")
	choices := e.interact(4, alice, `{"type":1,"id":"4","name":"issue","options":[{"type":1,"name":"new","options":[{"type":3,"name":"form","value":"cra","focused":true}]}]}`, false)
	ref := choices.buttons["Crash · Example/App"]
	if len(choices.buttons) != 1 || ref == "" {
		t.Fatalf("choices %v", choices.buttons)
	}
	for _, typed := range []string{ref, "crash"} {
		if m := e.command(alice, "new", typed).modal; m == nil || m.Title != "Crash (1/2)" {
			t.Errorf("%s opens %+v", typed, m)
		}
	}
	if got := e.command(alice, "new", "nothing like it"); len(got.picks) != 2 {
		t.Errorf("unknown form: %+v", got)
	}
}

// TestShownIsSent: whatever changed since the message before sending is shown, and said, before it is sent.
func TestShownIsSent(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		change func(e *env)
		want   string // in what is shown instead
	}{
		{"form's label", func(e *env) {
			e.gh.edit(func() { e.gh.repos[0].files["bug.yml"] = strings.Replace(simpleForm, "What", "What happened", 1) })
			call[Forms](e, "POST "+PathRefresh, map[string]any{})
		}, "### What happened\n\n_No response_"},
		{"form's labels", func(e *env) {
			e.gh.edit(func() { e.gh.repos[0].files["bug.yml"] = simpleForm + "labels: new\n" })
			call[Forms](e, "POST "+PathRefresh, map[string]any{})
		}, ""},
		{"form's checkboxes", func(e *env) {
			e.gh.edit(func() {
				e.gh.repos[0].files["bug.yml"] = simpleForm + "  - type: checkboxes\n    attributes: {label: Terms, options: [{label: I searched, required: true}]}\n"
			})
			call[Forms](e, "POST "+PathRefresh, map[string]any{})
		}, "• I searched"},
		{"shows the member", func(e *env) { e.set.ShowReporter = true }, "Everyone also sees your name user10, your username user10, your Discord ID and a link to your profile."},
		{"form with a question more", func(e *env) {
			e.gh.edit(func() {
				e.gh.repos[0].files["bug.yml"] = simpleForm + "  - type: input\n    attributes: {label: Version}\n    validations: {required: true}\n"
			})
			call[Forms](e, "POST "+PathRefresh, map[string]any{})
		}, "\n**Something is missing: Version.** Press the green button and fill it in."},
		{"form with a part more", func(e *env) {
			e.gh.edit(func() {
				more := ""
				for i := range 4 {
					more += fmt.Sprintf("  - type: input\n    attributes: {label: More %d}\n", i)
				}
				e.gh.repos[0].files["bug.yml"] = simpleForm + more
			})
			call[Forms](e, "POST "+PathRefresh, map[string]any{})
		}, "\n**Not finished yet: 1 of 2 parts done.** Press the green button to go on."},
		{"account", func(e *env) {
			call[Account](e, "POST "+PathAccount, tokenBody(tokenC, 9002, "example/app"))
			e.step()
		}, "posted on GitHub by someone-else."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			first := e.write(alice, "Broken", "It broke")
			tt.change(e)
			second := e.press(alice, first.buttons["Send"])
			line := textChanged
			if second.buttons["Send"] == "" {
				line = "**Your report was NOT sent, because the questions changed.**"
			}
			if !strings.HasPrefix(second.text, line+"\n") || !strings.Contains(second.text, tt.want) {
				t.Fatalf("pressed Send: %q", second.text)
			}
			if got := e.states(); len(got) != 0 {
				t.Fatalf("sent %v without showing it", got)
			}
			if second.buttons["Send"] == "" {
				return
			}
			if got := e.press(alice, second.buttons["Send"]); got.text != textSending {
				t.Errorf("second Send: %q", got.text)
			}
		})
	}
}

// TestFormGrewTooLong: a report that no longer fits GitHub says first that it wasn't sent.
func TestFormGrewTooLong(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	first := e.write(alice, "Broken", strings.Repeat("x", 3900))
	e.gh.edit(func() {
		more := ""
		for i := range 16 {
			more += fmt.Sprintf("  - type: input\n    attributes: {label: \"<!-- %d -->\", value: %s}\n", i, strings.Repeat("a", 3950))
		}
		e.gh.repos[0].files["bug.yml"] = simpleForm + more
	})
	call[Forms](e, "POST "+PathRefresh, map[string]any{})
	const want = "**Your report was NOT sent, because the questions changed.**\nYour report is too long. Press Change something and make it shorter."
	if got := e.press(alice, first.buttons["Send"]); got.text != want || !slices.Equal(got.rows, []string{"Change something"}) {
		t.Errorf("sent: %+v", got)
	}
}

// TestNicknameChanged: a name that is shown is the one the member agreed to.
func TestNicknameChanged(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.set.ShowReporter = true
	e.nick = "One"
	first := e.write(alice, "Broken", "x")
	e.nick = "Two"
	again := e.press(alice, first.buttons["Send"])
	if !strings.HasPrefix(again.text, textChanged+"\n") || !strings.Contains(again.text, "your name Two, your username user10") {
		t.Fatalf("sent as another name: %q", again.text)
	}
	if got := e.press(alice, again.buttons["Send"]); got.text != textSending {
		t.Errorf("second Send: %q", got.text)
	}
}

// TestDoubleSubmit: presses at the same time file once, and none covers up the result.
func TestDoubleSubmit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	id := e.write(alice, "Broken", "It broke").buttons["Send"]
	texts := make([]shown, 8)
	var wg sync.WaitGroup
	for i := range texts {
		wg.Go(func() { texts[i] = e.press(alice, id) })
	}
	wg.Wait()
	sending := 0
	for _, s := range texts {
		if s.text == textSending {
			sending++
		} else if s.text != textWaits || s.kind != discord.InteractionResponseTypeCreateMessage {
			t.Errorf("another press: %+v", s)
		}
	}
	if sending != 1 {
		t.Errorf("%d presses submitted", sending)
	}
	e.workFor(time.Minute)
	e.wantMade("Broken")
	if got := e.press(alice, id); !strings.Contains(got.text, textSent) {
		t.Errorf("a late press: %q", got.text)
	}
}

// TestTwoMessages: once a report is sent from one message, the buttons of another about it say so.
func TestTwoMessages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.index.found = []Duplicate{{Number: 7, Title: "Old"}}
	a := e.write(alice, "Broken", "x")
	same := e.press(alice, a.buttons["Same as #7"])
	window := e.press(alice, a.buttons["Change something"]).modal
	b := e.command(alice, "new", "")
	if got := e.press(alice, b.buttons["Send"]); got.text != textSending {
		t.Fatalf("sent: %+v", got)
	}
	_, id, _ := strings.Cut(a.buttons["Change something"], pathCard)
	presses := map[string]func() shown{
		"Send":             func() shown { return e.press(alice, a.buttons["Send"]) },
		"Change something": func() shown { return e.press(alice, a.buttons["Change something"]) },
		"Same as #7":       func() shown { return e.press(alice, a.buttons["Same as #7"]) },
		"different":        func() shown { return e.press(alice, same.buttons["No, mine is different"]) },
		"the window":       func() shown { return e.fill(alice, window, true, "Broken", "y") },
		"Discard":          func() shown { return e.press(alice, idPrefix+pathDrop+id) },
	}
	for name, press := range presses {
		if got := press(); got.text != textWaits || len(got.buttons) != 0 {
			t.Errorf("%s while it waits: %+v", name, got)
		}
	}
	e.work()
	e.wantMade("Broken")
	for name, press := range presses {
		if got := press(); !strings.Contains(got.text, textSent) || got.kind != discord.InteractionResponseTypeUpdateMessage {
			t.Errorf("%s once it is sent: %+v", name, got)
		}
	}
}

// TestConcurrentLimit: submits at the same time don't get past a limit.
func TestConcurrentLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	const before = maxWaiting - 3
	e.sql(`INSERT INTO github_filings (guild_id, number, draft_id, user_id, repo_id, repo, file, form, account_id, title, body, labels, assignees,
	           issue_type, mark, repeat_hash, submitted_at, next_at)
	       SELECT $1, 100000+n, n::text, n, 11, 'Example/App', 'bug.yml', 'Bug', 9001, 'T'||n, 'b', '{}', '{}', '', decode(md5(n::text), 'hex'),
	              ''::bytea, $2, $2
	       FROM generate_series(1, $3::int) n`, int64(testGuild), e.clk.Now(), before)
	ids := make([]string, 8)
	for i := range ids {
		ids[i] = e.write(alice+snowflake.ID(i), fmt.Sprintf("Broken %d", i), "x").buttons["Send"]
	}
	var wg sync.WaitGroup
	got := make([]string, len(ids))
	for i := range ids {
		wg.Go(func() { got[i] = e.press(alice+snowflake.ID(i), ids[i]).text })
	}
	wg.Wait()
	full := "Too many reports are waiting right now. Yours is kept: try again in an hour."
	count := map[string]int{}
	for _, g := range got {
		count[g]++
	}
	if count[full] != 5 || count[textSending] != 3 {
		t.Errorf("answers %q", got)
	}
	if got := e.command(bob+100, "new", "").text; got != "Too many reports are waiting right now. Try again in an hour." {
		t.Errorf("/issue new: %q", got)
	}
}

func TestFlowRefusals(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		change func(e *env)
		want   string
	}{
		{"off", func(e *env) { e.set.Mode = ModeOff }, "Nobody can send reports right now. Try again later."},
		{"settings invalid", func(e *env) { e.s.Settings = nil }, "Nobody can send reports right now. Try again later."},
		{"nobody selected", func(e *env) { e.set.Mode = ModeTrusted }, "You can't send reports here right now."},
		{"not selected", func(e *env) { e.set.Mode, e.acc.only = ModeTrusted, []snowflake.ID{bob} }, "You can't send reports here right now."},
		{"past the limits, not selected", func(e *env) { e.set.Mode, e.acc.trusted = ModeTrusted, []snowflake.ID{alice} }, "You can't send reports here right now."},
		{"new account", func(e *env) { e.set.AccountAge = maxAge * 3 }, "Your Discord account is too new to send reports. Try again <t:"},
		{"new member", func(e *env) { e.set.MemberAge = maxAge * 3 }, "You joined this server too recently. Try again <t:"},
		{"form off", func(e *env) { e.set.Forms = nil }, "This kind of report isn't available any more. Please ask the staff."},
		{"limit", func(e *env) { e.set.MemberDaily = 1 }, "You have sent 1 report in 24 hours, that's the most. You can send another one <t:"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			e.file(alice, "First")
			preview := e.write(alice, "Second", "x")
			tt.change(e)
			if got := e.press(alice, preview.buttons["Send"]); !strings.HasPrefix(got.text, tt.want) || got.kind != discord.InteractionResponseTypeCreateMessage {
				t.Errorf("send: %+v", got)
			}
			e.sql(`DELETE FROM github_drafts`)
			if got := e.command(alice, "new", ""); !strings.HasPrefix(got.text, tt.want) {
				t.Errorf("/issue new: %q", got.text)
			}
			if got := e.states(); len(got) != 1 {
				t.Errorf("filings %v", got)
			}
		})
	}
}

// TestSelectedLimits: a selected member files within the limits like any other.
func TestSelectedLimits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.set.Mode, e.set.MemberDaily, e.acc.only = ModeTrusted, 1, []snowflake.ID{alice}
	e.file(alice, "First")
	if got := e.command(alice, "new", ""); !strings.Contains(got.text, "You have sent 1 report in 24 hours") {
		t.Errorf("/issue new: %q", got.text)
	}
}

// TestEveryoneFiles: in the mode on nobody needs to be selected.
func TestEveryoneFiles(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.acc.only = []snowflake.ID{bob}
	e.file(alice, "First")
	e.workFor(time.Minute)
	e.wantMade("First")
}

func TestTrustedPassLimits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.acc.trusted, e.acc.only = []snowflake.ID{alice}, []snowflake.ID{alice}
	e.set.Mode, e.set.MemberDaily, e.set.AccountAge = ModeTrusted, 1, maxAge*3
	e.disc.Caches.AddMember(member(alice))
	e.file(alice, "First")
	e.file(alice, "Second")
	e.workFor(time.Minute)
	e.wantMade("First", "Second")
}

func TestMemberLimitEnds(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.set.MemberDaily = 2
	e.file(alice, "A")
	e.clk.Advance(time.Hour)
	e.file(alice, "B")
	if got := e.command(alice, "new", ""); !strings.Contains(got.text, fmt.Sprintf("<t:%d:R>", e.clk.Now().Add(23*time.Hour).Unix())) {
		t.Errorf("refusal %q", got.text)
	}
	if got := e.command(bob, "new", ""); got.modal == nil {
		t.Errorf("another member: %+v", got)
	}
	e.clk.Advance(23 * time.Hour)
	e.file(alice, "C")
}

// TestRepeat: the same text isn't filed again for a week, whoever sends it, unless the first failed.
func TestRepeat(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.press(alice, e.write(alice, "Broken", "It broke").buttons["Send"])
	again := e.write(bob, " broken", "It  BROKE")
	if got := e.press(bob, again.buttons["Send"]); got.text != textWaits || got.kind != discord.InteractionResponseTypeUpdateMessage {
		t.Errorf("while it waits: %+v", got)
	}
	if e.drafts() != 0 || e.command(bob, "new", "").modal == nil {
		t.Error("the report refused is in the way of the next one")
	}
	e.work()
	again = e.write(bob, " broken", "It  BROKE")
	if got := e.press(bob, again.buttons["Send"]); got.text != "This was already reported: [Example/App#100](https://github.com/Example/App/issues/100) You don't have to do anything." {
		t.Errorf("once filed: %q", got.text)
	}
	e.sql(`UPDATE github_filings SET status = 'failed', issue = NULL`)
	again = e.write(bob, " broken", "It  BROKE")
	if got := e.press(bob, again.buttons["Send"]); got.text != textSending {
		t.Errorf("after a failure: %q", got.text)
	}
}

func TestDuplicates(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.set.Forms[0].ClosedWithin = duration.Day
	e.file(alice, "It @broke")
	e.work()
	e.index.found = []Duplicate{{Number: 100, Title: "the one filed"}, {Number: 7, Title: "*Old*", Closed: true}}
	got := e.write(bob, "it @BROKE", "Other words")
	const list = "\n**Is one of these the same as yours?**\nIf yes, press its button below. If not, just go on.\n" +
		"[#100](https://github.com/Example/App/issues/100) It @broke\n" +
		"[#7](https://github.com/Example/App/issues/7) \\*Old\\* (closed)\n\nEveryone on"
	if !strings.Contains(got.text, list) || !slices.Equal(got.rows, []string{"Same as #100", "Send | Change something"}) ||
		got.styles["Same as #100"] != discord.ButtonStyleSecondary {
		t.Fatalf("duplicates %+v", got)
	}
	same := e.press(bob, got.buttons["Same as #100"])
	if same.text != "Good, somebody already reported that: [Example/App#100](https://github.com/Example/App/issues/100)\nYou're done. You don't have to send yours." ||
		!slices.Equal(same.rows, []string{"No, mine is different"}) || same.styles["No, mine is different"] != discord.ButtonStyleSecondary {
		t.Errorf("same: %+v", same)
	}

	// The report is kept: for another press, and for one who meant another.
	if back := e.command(bob, "new", ""); !strings.HasPrefix(back.text, textLeft+"\n") || back.buttons["Delete it and start a new one"] == "" {
		t.Errorf("started again: %+v", back)
	}
	back := e.press(bob, same.buttons["No, mine is different"])
	if back.text != got.text || !strings.Contains(back.text, "Other words") {
		t.Errorf("different: %+v", back)
	}
	if s := e.press(bob, back.buttons["Send"]); s.text != textSending {
		t.Errorf("similar issues hold it up: %q", s.text)
	}

	e.index.found = []Duplicate{{Number: 7, Title: "Old", Closed: true}}
	got = e.write(bob, "Another", "More")
	if !strings.Contains(got.text, "\n**Is one of these the same as yours?**\nThey are closed already. If yours is different or it still happens, just go on.\n[#7]") ||
		!slices.Equal(got.rows, []string{"Send | Change something"}) {
		t.Errorf("closed ones only: %+v", got)
	}
}

// TestClosedDuplicates: closed issues are shown as far back as the form says, after the open ones, and
// one filed under the same title counts as closed when the bot closed it or the index knows it is.
func TestClosedDuplicates(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready("bug.yml")
	e.file(alice, "It broke")
	e.work()
	shows := func(what string, want ...string) {
		t.Helper()
		got := e.write(bob, "It broke", "x")
		lines := []string{}
		for line := range strings.SplitSeq(got.text, "\n") {
			if n := regexp.MustCompile(`#(\d+)\].*?( \(closed.*)?$`).FindStringSubmatch(line); n != nil {
				lines = append(lines, n[1]+n[2])
			}
		}
		if !slices.Equal(lines, want) {
			t.Errorf("%s: %q, want %q", what, lines, want)
		}
		e.sql(`DELETE FROM github_drafts`)
	}
	e.index.found = []Duplicate{{Number: 5, Title: "a"}}
	shows("open", "100", "5")
	if l := e.index.asked; l.ClosedAfter != nil || l.Title != "It broke" || !strings.Contains(l.Body, "\n\nx") || l.Limit != maxLook {
		t.Errorf("asked %+v", l)
	}

	// The index knows that the one filed is closed.
	e.sql(`INSERT INTO github_repos (guild_id, repo, repo_id, full_name, state)
		SELECT guild_id, 'example/app', repo_id, 'Example/App', 'ok' FROM github_filings`)
	e.sql(`INSERT INTO github_items (guild_id, repo, number, is_pr, title, state, state_reason, created_at, updated_at, closed_at)
		SELECT guild_id, 'example/app', 100, false, title, 'closed', 'completed', now(), now(), now() FROM github_filings`)
	shows("closed on GitHub", "5")
	e.set.Forms[0].ClosedWithin = 30 * duration.Day
	e.index.found = append(e.index.found, Duplicate{Number: 6, Title: "b", Closed: true}, Duplicate{Number: 7, Title: "c", Closed: true})
	shows("with closed ones", "5", "100 (closed)", "6 (closed)", "7 (closed)")
	if got, want := e.index.asked.ClosedAfter, e.clk.Now().Add(-30*duration.Day); got == nil || got.Sub(want).Abs() > time.Second {
		t.Errorf("closed after %v, want %v", got, want)
	}

	// Closed by the bot, which the index hasn't seen: it still has the issue as open.
	e.sql(`UPDATE github_items SET state = 'open', state_reason = '', closed_at = NULL`)
	e.sql(`UPDATE github_filings SET closed_at = now()`)
	e.index.found = append(e.index.found, Duplicate{Number: 100, Title: "It broke"})
	shows("closed by the bot", "5", "100 (closed)", "6 (closed)", "7 (closed)")
	e.set.Forms[0].ClosedWithin = 0
	e.index.found = []Duplicate{{Number: 100, Title: "It broke"}, {Number: 5, Title: "a"}}
	shows("closed by the bot, open only", "5")
	e.sql(`UPDATE github_filings SET title = 'Broke'`)
	shows("closed by the bot, under another title", "5")
	e.sql(`UPDATE github_filings SET removed_at = now(), body = NULL`)
	e.set.Forms[0].ClosedWithin = duration.Day
	shows("removed by the bot", "5")

	// Reopened since: the index is right.
	e.sql(`UPDATE github_filings SET title = 'It broke', removed_at = NULL`)
	e.sql(`UPDATE github_items SET updated_at = now() + interval '1 minute'`)
	shows("reopened", "100", "5")
	e.sql(`DELETE FROM github_repos`)
	shows("closed by the bot, not in the index", "5", "100 (closed)")
	e.index.found = e.index.found[1:]

	// Closed ones never take an open one's place.
	for n := range 4 {
		e.index.found = append(e.index.found, Duplicate{Number: 10 + n, Title: "d"})
	}
	shows("five open", "5", "10", "11", "12", "13")
}

// TestOthersDraft: a custom ID opens nobody else's draft.
func TestOthersDraft(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.index.found = []Duplicate{{Number: 7, Title: "Old"}}
	review := e.write(alice, "Mine", "secret")
	again := e.command(alice, "new", "")
	window := e.press(alice, review.buttons["Change something"]).modal
	if got := e.fill(bob, window, true, "Bob's", ""); got.text != textGone {
		t.Errorf("filled in by another member: %+v", got)
	}
	for name, id := range again.buttons {
		if got := e.press(bob, id); strings.Contains(got.text, "Mine") || strings.Contains(got.text, "secret") || got.modal != nil && name != "Delete it and start a new one" {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := e.press(alice, review.buttons["Send"]); got.text != textSending {
		t.Errorf("the owner's: %q", got.text)
	}
	if got := e.states(); len(got) != 1 || got["Mine"] == "" {
		t.Errorf("filed %v", got)
	}
}

func TestDraftExpires(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	preview := e.write(alice, "Old", "x")
	e.clk.Advance(draftFor)
	if got := e.press(alice, preview.buttons["Send"]); got.text != textGone {
		t.Errorf("submit: %q", got.text)
	}
	e.step()
	var n int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM github_drafts`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d drafts, %v", n, err)
	}
}

// TestFormChanged: answers move to the changed form by ID, else label, and choices by their text.
func TestFormChanged(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.gh.repos[0].files["crash.yml"] = longForm
	e.ready("crash.yml")
	m := e.command(alice, "new", "").modal
	system, ok := inputs(m)[2].(discord.StringSelectMenuComponent)
	if !ok {
		t.Fatal("no select")
	}
	card := e.fill(alice, m, false, "[Crash] Boom", "1.0", []string{system.Options[2].Value}, "1. Open")
	old := e.press(alice, card.buttons["Change part 1"]).modal
	e.gh.edit(func() {
		e.gh.repos[0].files["crash.yml"] = strings.NewReplacer("label: Version", "label: Which version", "[Old, New, Newer], default: 1", "[Newer, New]",
			"id: steps", "id: other").Replace(longForm)
	})
	call[Forms](e, "POST "+PathRefresh, map[string]any{})
	again := inputs(e.press(alice, card.buttons["Change part 1"]).modal)
	version, ok1 := again[1].(discord.TextInputComponent)
	system, ok2 := again[2].(discord.StringSelectMenuComponent)
	steps, ok3 := again[3].(discord.TextInputComponent)
	if !ok1 || !ok2 || !ok3 || version.Value != "1.0" || !system.Options[0].Default || system.Options[1].Default || steps.Value != "1. " {
		t.Errorf("page 1 after the change: %+v", again)
	}
	// A modal opened before the change still lands where it belongs.
	if got := e.fill(alice, old, true, "[Crash] Boom", "2.0", []string{system.Options[0].Value}, "lost"); got.buttons["Next questions"] == "" {
		t.Errorf("an old modal: %+v", got)
	}
	again = inputs(e.press(alice, card.buttons["Change part 1"]).modal)
	if version, ok := again[1].(discord.TextInputComponent); !ok || version.Value != "2.0" {
		t.Errorf("version %+v", again[1])
	}
}

func TestLongIssue(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	form := "name: Long\nbody:\n"
	for i := range 20 {
		form += fmt.Sprintf("  - type: textarea\n    attributes: {label: Part %d}\n", i)
	}
	e.gh.repos[0].files["long.yml"] = form
	e.ready("long.yml")
	long := strings.Repeat("a", 3990)
	got := e.fill(alice, e.command(alice, "new", "").modal, false, "Long", long, long, long, long)
	for page := 1; page < 4; page++ {
		m := e.press(alice, got.buttons["Next questions"]).modal
		if page < 3 {
			got = e.fill(alice, m, true, long, long, long, long, long)
			continue
		}
		if tooLong := e.fill(alice, m, true, long, long, long, long, long); tooLong.text != "Your report is too long. Press Change something and make it shorter." ||
			!slices.Equal(tooLong.rows, []string{"Change something"}) || tooLong.styles["Change something"] != discord.ButtonStyleSuccess {
			t.Fatalf("over the limit: %q", tooLong.text)
		}
		got = e.fill(alice, m, true, "", "", "", "", "")
	}
	got = e.fill(alice, e.press(alice, got.buttons["Next questions"]).modal, true, "")
	if got.files != 1 || !strings.Contains(got.text, "\n… the rest is in issue.md\n") {
		t.Errorf("preview with %d files: %.200q", got.files, got.text)
	}
	e.press(alice, got.buttons["Send"])
	e.work()
	if n := len(e.gh.made[0].in.Body); n < 14*3990 {
		t.Errorf("body of %d", n)
	}
}

func TestMine(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	if got := e.command(alice, "mine", ""); got.text != "You haven't sent any reports." {
		t.Errorf("none: %q", got.text)
	}
	e.file(alice, "A")
	e.work()
	e.file(alice, "B")
	e.file(bob, "C")
	e.set.Mode = ModeOff
	e.workFor(time.Minute)
	got := e.command(alice, "mine", "").text
	if !strings.HasPrefix(got, "Your reports\n") || !strings.Contains(got, "A: Sent: [Example/App#100]") || !strings.Contains(got, "B: Waiting. It will be sent by itself.") || strings.Contains(got, "C:") {
		t.Errorf("mine %q", got)
	}
}

// TestMineFits: a list of long titles is cut to the newest that Discord takes in a message.
func TestMineFits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	repo := strings.Repeat("o", 39) + "/" + strings.Repeat("r", 60)
	e.sql(`INSERT INTO github_filings (guild_id, number, draft_id, user_id, repo_id, repo, file, form, account_id, title, body, labels, assignees,
	           issue_type, mark, repeat_hash, submitted_at, next_at, status, issue, finished_at)
	       SELECT $1, n, n::text, $2, 11, $3, 'bug.yml', 'Bug', 9001, n || repeat('*', 200), 'b', '{}', '{}', '', decode(md5(n::text), 'hex'),
	              ''::bytea, $4, $4, 'filed', n, $4
	       FROM generate_series(101, 110) n`, int64(testGuild), int64(alice), repo, e.clk.Now())
	got := e.command(alice, "mine", "").text // look checks its length
	if !strings.Contains(got, "\n110\\*") || strings.Contains(got, "\n101\\*") || strings.HasSuffix(got, "\n") {
		t.Errorf("mine %q", got)
	}
	if n := strings.Count(got, "Sent: "); n < 5 {
		t.Errorf("%d rows", n)
	}
}

// TestFlowPseudo: every text of the flow is a message.
func TestFlowPseudo(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.set.Forms[0].ClosedWithin = duration.Day
	e.index.found = []Duplicate{{Number: 7, Title: "9"}, {Number: 8, Title: "9", Closed: true}}
	e.s.Locales = i18ntest.Fixed{Printer: i18ntest.Pseudo(t)}
	m := e.command(alice, "new", "").modal
	m.Title = ""
	found := e.interact(5, alice, fmt.Sprintf(`{"custom_id":%q,"components":[{"type":18,"id":1,"component":{"type":4,"id":2,"custom_id":"title","value":"1"}}]}`, m.CustomID), false)
	seen := append(make([]string, 0, 1+len(found.buttons)), found.text)
	for label := range found.buttons {
		seen = append(seen, label)
	}
	if len(found.buttons) == 0 {
		t.Fatalf("no buttons: %+v", found)
	}
	i18ntest.NoEnglish(t, strings.NewReplacer("\n1\n### What\n\n_No response_\n", "").Replace(strings.Join(seen, "\n")))
}

// TestPersonShown: an issue names a member as the server does.
func TestPersonShown(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	global, nick, none := "Global", "Nick", ""
	u := discord.User{ID: 10, Username: "user10", GlobalName: &global}
	for want, rm := range map[string]*discord.ResolvedMember{
		"Nick":   {Member: discord.Member{User: u, Nick: &nick}},
		"Global": {Member: discord.Member{User: u, Nick: &none}},
	} {
		if got := e.s.personOf(t.Context(), u, rm).shown; got != (issueform.Reporter{Name: want, Username: "user10", ID: 10}) {
			t.Errorf("shown as %+v, want %s", got, want)
		}
	}
}
