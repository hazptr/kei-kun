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

// TestPages walks a form of two pages: states, defaults, what was entered shown again, the preview.
func TestPages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.gh.repos[0].files["crash.yml"] = longForm
	e.ready("crash.yml", "bug.yml")

	pick := e.command(alice, "new", "")
	if len(pick.picks) != 2 {
		t.Fatalf("picker %+v", pick)
	}
	m := e.pick(alice, pick.buttons["select"], pick.picks[0]).modal
	if m.Title != "Crash (1/2)" {
		t.Errorf("title %q", m.Title)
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
	if want := "Page 1: done\nPage 2: open"; !strings.Contains(card.text, want) {
		t.Errorf("card %q, want %q", card.text, want)
	}
	m = e.press(alice, card.buttons["Continue"]).modal
	terms, ok := inputs(m)[0].(discord.CheckboxGroupComponent)
	if !ok || *terms.MinValues != 1 {
		t.Fatalf("boxes %+v", inputs(m)[0])
	}
	card = e.fill(alice, m, true, []string{terms.Options[1].Value}, "")
	if !strings.Contains(card.text, "Page 2: 1 missing") {
		t.Errorf("card %q", card.text)
	}
	again := inputs(e.press(alice, card.buttons["Page 1"]).modal)
	system, ok = again[2].(discord.StringSelectMenuComponent)
	if text, isText := again[3].(discord.TextInputComponent); !ok || !system.Options[2].Default || system.Options[1].Default || !isText || text.Value != "1. Open" {
		t.Errorf("page 1 again %+v", again)
	}
	preview := e.fill(alice, m, true, []string{terms.Options[0].Value}, "")
	for _, want := range []string{
		"Public on GitHub, posted by @project-bot.", "Your name: not shown.", `\[Crash\] Boom`, "### System\n\nNewer", "- [x] I searched",
		"Repository: Example/App", "Labels: bug, crash",
	} {
		if !strings.Contains(preview.text, want) {
			t.Errorf("preview lacks %q:\n%s", want, preview.text)
		}
	}
	if strings.Contains(preview.text, "<!--") || strings.Contains(preview.text, "not checked") {
		t.Errorf("preview %s", preview.text)
	}
	if e.index.asked.Title != "Boom" {
		t.Errorf("searched for %q", e.index.asked.Title)
	}
	// The draft is there when the member comes back.
	if back := e.command(alice, "new", ""); !strings.Contains(back.text, "Page 2: done") || back.buttons["Preview"] == "" {
		t.Errorf("back at %+v", back)
	}
	e.press(alice, preview.buttons["Submit"])
	e.work()
	if len(e.gh.made) != 1 || !slices.Equal(e.gh.made[0].in.Labels, []string{"bug", "crash"}) {
		t.Errorf("made %+v", e.gh.made)
	}
}

// TestSteps is the fewest a member needs: the command, the form, Submit.
func TestSteps(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	m := e.command(alice, "new", "")
	preview := e.fill(alice, m.modal, false, "Broken", "")
	if got := e.press(alice, preview.buttons["Submit"]); got.text != "Sending." || len(got.buttons) != 0 {
		t.Errorf("submitted: %+v", got)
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

// TestPreviewIsPublished: whatever changed since the preview is shown before it is filed.
func TestPreviewIsPublished(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		change func(e *env)
		want   string // in what is shown instead
	}{
		{"form's label", func(e *env) {
			e.gh.edit(func() { e.gh.repos[0].files["bug.yml"] = strings.Replace(simpleForm, "What", "What happened", 1) })
			call[Forms](e, "POST "+PathRefresh, map[string]any{})
		}, ""},
		{"form's labels", func(e *env) {
			e.gh.edit(func() { e.gh.repos[0].files["bug.yml"] = simpleForm + "labels: new\n" })
			call[Forms](e, "POST "+PathRefresh, map[string]any{})
		}, "Labels: new"},
		{"reporter's name", func(e *env) { e.set.ShowReporter = true }, "Shown to everyone: your name user10, username user10, Discord ID and a link to your profile."},
		{"account", func(e *env) {
			call[Account](e, "POST "+PathAccount, tokenBody(tokenC, 9002, "example/app"))
			e.step()
		}, "posted by @someone-else."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			first := e.write(alice, "Broken", "It broke")
			tt.change(e)
			second := e.press(alice, first.buttons["Submit"])
			if !strings.Contains(second.text, tt.want) || second.text == first.text {
				t.Fatalf("pressed Submit: %q", second.text)
			}
			if got := e.states(); len(got) != 0 {
				t.Fatalf("filed %v without showing it", got)
			}
			if tt.name == "form's label" { // the element is another one now
				second = e.fill(alice, e.press(alice, second.buttons["Continue"]+second.buttons["Edit"]).modal2(e, alice), true, "Broken", "It broke")
			}
			if got := e.press(alice, second.buttons["Submit"]); got.text != "Sending." {
				t.Errorf("second Submit: %q", got.text)
			}
		})
	}
}

// modal2 is the modal s opened, or the one its card's first page button opens.
func (s shown) modal2(e *env, user snowflake.ID) *discord.ModalCreate {
	if s.modal != nil {
		return s.modal
	}
	return e.press(user, s.buttons["Page 1"]).modal
}

// TestDoubleSubmit: presses at the same time file once, and none covers up the result.
func TestDoubleSubmit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	id := e.write(alice, "Broken", "It broke").buttons["Submit"]
	texts := make([]shown, 8)
	var wg sync.WaitGroup
	for i := range texts {
		wg.Go(func() { texts[i] = e.press(alice, id) })
	}
	wg.Wait()
	sending := 0
	for _, s := range texts {
		if s.text == "Sending." {
			sending++
		} else if s.kind != discord.InteractionResponseTypeDeferredUpdateMessage {
			t.Errorf("another press: %+v", s)
		}
	}
	if sending != 1 {
		t.Errorf("%d presses submitted", sending)
	}
	e.workFor(time.Minute)
	e.wantMade("Broken")
	if got := e.press(alice, id); !strings.Contains(got.text, "Filed: ") {
		t.Errorf("a late press: %q", got.text)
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
		ids[i] = e.write(alice+snowflake.ID(i), fmt.Sprintf("Broken %d", i), "x").buttons["Submit"]
	}
	var wg sync.WaitGroup
	got := make([]string, len(ids))
	for i := range ids {
		wg.Go(func() { got[i] = e.press(alice+snowflake.ID(i), ids[i]).text })
	}
	wg.Wait()
	slices.Sort(got)
	if n := slices.Index(got, "Sending."); n != 5 || got[0] != "Full. Try again later." {
		t.Errorf("answers %q", got)
	}
}

func TestFlowRefusals(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		change func(e *env)
		want   string
	}{
		{"off", func(e *env) { e.set.Mode = ModeOff }, "Off."},
		{"settings invalid", func(e *env) { e.s.Settings = nil }, "Off."},
		{"nobody selected", func(e *env) { e.set.Mode = ModeTrusted }, "Not allowed."},
		{"not selected", func(e *env) { e.set.Mode, e.acc.only = ModeTrusted, []snowflake.ID{bob} }, "Not allowed."},
		{"past the limits, not selected", func(e *env) { e.set.Mode, e.acc.trusted = ModeTrusted, []snowflake.ID{alice} }, "Not allowed."},
		{"new account", func(e *env) { e.set.AccountAge = maxAge * 3 }, "account is too new"},
		{"new member", func(e *env) { e.set.MemberAge = maxAge * 3 }, "joined too recently"},
		{"form off", func(e *env) { e.set.Forms = nil }, "No forms."},
		{"limit", func(e *env) { e.set.MemberDaily = 1 }, "Limit: 1 in 24 hours."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			e.file(alice, "First")
			preview := e.write(alice, "Second", "x")
			tt.change(e)
			want := tt.want
			if want == "No forms." {
				want = "Form not available."
			}
			if got := e.press(alice, preview.buttons["Submit"]); !strings.Contains(got.text, want) {
				t.Errorf("submit: %q", got.text)
			}
			e.press(alice, preview.buttons["Discard"])
			if got := e.command(alice, "new", ""); !strings.Contains(got.text, tt.want) {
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
	if got := e.command(alice, "new", ""); !strings.Contains(got.text, "Limit: 1 in 24 hours.") {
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
	e.press(alice, e.write(alice, "Broken", "It broke").buttons["Submit"])
	again := e.write(bob, " broken", "It  BROKE")
	if got := e.press(bob, again.buttons["Submit"]); got.text != "Already reported, waiting to be filed." || got.kind != discord.InteractionResponseTypeCreateMessage {
		t.Errorf("while it waits: %+v", got)
	}
	e.work()
	if got := e.press(bob, again.buttons["Submit"]); !strings.Contains(got.text, "/issues/100") {
		t.Errorf("once filed: %q", got.text)
	}
	e.sql(`UPDATE github_filings SET status = 'failed', issue = NULL`)
	if got := e.press(bob, again.buttons["Submit"]); got.text != "Sending." {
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
	if got.buttons["This one: #100"] == "" || got.buttons["This one: #7"] == "" || strings.Count(got.text, "#100") != 1 ||
		!strings.Contains(got.text, `\*Old\* (closed)`) {
		t.Fatalf("duplicates %+v", got)
	}
	preview := e.press(bob, got.buttons["File anyway"])
	if preview.buttons["Submit"] == "" {
		t.Fatalf("anyway: %+v", preview)
	}
	// Passed once, the same title isn't asked about again; another one is.
	card := e.press(bob, preview.buttons["Edit"])
	m := e.press(bob, card.buttons["Page 1"]).modal
	if got = e.fill(bob, m, true, "it @BROKE", "More"); got.buttons["Submit"] == "" {
		t.Errorf("asked again: %+v", got)
	}
	got = e.fill(bob, m, true, "Another", "More")
	if got.buttons["File anyway"] == "" {
		t.Fatalf("another title: %+v", got)
	}
	if got = e.press(bob, got.buttons["This one: #7"]); !strings.Contains(got.text, "Already reported: [Example/App#7]") {
		t.Errorf("this one: %q", got.text)
	}
	if got = e.command(bob, "new", ""); got.modal == nil {
		t.Errorf("the draft is still there: %+v", got)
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
	e.index.found = append(e.index.found, Duplicate{Number: 6, Title: "b", Closed: true, Reason: "not_planned"}, Duplicate{Number: 7, Title: "c", Closed: true, Reason: "duplicate"})
	shows("with closed ones", "5", "100 (closed as completed)", "6 (closed as not planned)", "7 (closed)")
	if got, want := e.index.asked.ClosedAfter, e.clk.Now().Add(-30*duration.Day); got == nil || got.Sub(want).Abs() > time.Second {
		t.Errorf("closed after %v, want %v", got, want)
	}

	// Closed by the bot, which the index hasn't seen: it still has the issue as open.
	e.sql(`UPDATE github_items SET state = 'open', state_reason = '', closed_at = NULL`)
	e.sql(`UPDATE github_filings SET closed_at = now()`)
	e.index.found = append(e.index.found, Duplicate{Number: 100, Title: "It broke"})
	shows("closed by the bot", "5", "100 (closed)", "6 (closed as not planned)", "7 (closed)")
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

func TestUnsearched(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.index.searched = false
	if got := e.write(alice, "It broke", "x"); !strings.Contains(got.text, "Duplicates: not checked. [Search](https://github.com/Example/App/issues?q=is%3Aissue+It+broke)") {
		t.Errorf("preview %q", got.text)
	}
	for _, title := range []string{strings.Repeat("ü ", 128), strings.Repeat("ü", 256)} {
		if u := searchURL("a/b", title); len(u) > maxLink {
			t.Errorf("link of %d", len(u))
		}
	}
}

// TestOthersDraft: a custom ID opens nobody else's draft.
func TestOthersDraft(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	preview := e.write(alice, "Mine", "secret")
	card := e.press(alice, preview.buttons["Edit"])
	title := e.press(alice, preview.buttons["Edit title"]).modal
	if got := e.fill(bob, title, true, "Bob's"); got.text != "Draft expired." {
		t.Errorf("title set by another member: %+v", got)
	}
	for _, id := range []string{preview.buttons["Submit"], preview.buttons["Edit title"], preview.buttons["Edit"], card.buttons["Page 1"], preview.buttons["Discard"]} {
		if got := e.press(bob, id); strings.Contains(got.text, "Mine") || got.modal != nil {
			t.Errorf("%s: %+v", id, got)
		}
	}
	if got := e.press(alice, preview.buttons["Submit"]); got.text != "Sending." {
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
	if got := e.press(alice, preview.buttons["Submit"]); got.text != "Draft expired." {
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
	old := e.press(alice, card.buttons["Page 1"]).modal
	e.gh.edit(func() {
		e.gh.repos[0].files["crash.yml"] = strings.NewReplacer("label: Version", "label: Which version", "[Old, New, Newer], default: 1", "[Newer, New]",
			"id: steps", "id: other").Replace(longForm)
	})
	call[Forms](e, "POST "+PathRefresh, map[string]any{})
	again := inputs(e.press(alice, card.buttons["Page 1"]).modal)
	version, ok1 := again[1].(discord.TextInputComponent)
	system, ok2 := again[2].(discord.StringSelectMenuComponent)
	steps, ok3 := again[3].(discord.TextInputComponent)
	if !ok1 || !ok2 || !ok3 || version.Value != "1.0" || !system.Options[0].Default || system.Options[1].Default || steps.Value != "1. " {
		t.Errorf("page 1 after the change: %+v", again)
	}
	// A modal opened before the change still lands where it belongs.
	if got := e.fill(alice, old, true, "[Crash] Boom", "2.0", []string{system.Options[0].Value}, "lost"); got.buttons["Continue"] == "" {
		t.Errorf("an old modal: %+v", got)
	}
	again = inputs(e.press(alice, card.buttons["Page 1"]).modal)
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
		m := e.press(alice, got.buttons["Continue"]).modal
		if page < 3 {
			got = e.fill(alice, m, true, long, long, long, long, long)
			continue
		}
		if tooLong := e.fill(alice, m, true, long, long, long, long, long); tooLong.text != "Too long." {
			t.Fatalf("over the limit: %q", tooLong.text)
		}
		got = e.fill(alice, m, true, "", "", "", "", "")
	}
	got = e.fill(alice, e.press(alice, got.buttons["Continue"]).modal, true, "")
	if got.files != 1 || !strings.Contains(got.text, "more characters in issue.md") {
		t.Errorf("preview with %d files: %.200q", got.files, got.text)
	}
	e.press(alice, got.buttons["Submit"])
	e.work()
	if n := len(e.gh.made[0].in.Body); n < 14*3990 {
		t.Errorf("body of %d", n)
	}
}

func TestMine(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	if got := e.command(alice, "mine", ""); got.text != "No issues." {
		t.Errorf("none: %q", got.text)
	}
	e.file(alice, "A")
	e.work()
	e.file(alice, "B")
	e.file(bob, "C")
	e.set.Mode = ModeOff
	e.workFor(time.Minute)
	got := e.command(alice, "mine", "").text
	if !strings.Contains(got, "A: Filed: [Example/App#100]") || !strings.Contains(got, "B: Waiting: filing is off.") || strings.Contains(got, "C:") {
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
	if n := strings.Count(got, "Filed: "); n < 5 {
		t.Errorf("%d rows", n)
	}
}

// TestFlowPseudo: every text of the flow is a message.
func TestFlowPseudo(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.set.Forms[0].ClosedWithin = duration.Day
	e.index.searched, e.index.found = false, []Duplicate{{Number: 7, Title: "9"}, {Number: 8, Title: "9", Closed: true}}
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
	i18ntest.NoEnglish(t, strings.NewReplacer("Example/App", "", "Bug", "").Replace(strings.Join(seen, "\n")))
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
