package filing

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/github/issueform"
)

func TestFileOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.file(alice, "Broken")
	e.workFor(time.Minute)
	e.wantMade("Broken")
	e.wantState("Broken", "filed")
	made := e.gh.made[0]
	if first, _, _ := strings.Cut(made.in.Body, "\n"); !strings.HasPrefix(first, "<!-- filing:") {
		t.Errorf("body starts %q", first)
	}
	if posts := e.posts.texts(); len(posts) != 1 || !strings.Contains(posts[0], "<@1215000000000000010> filed [Example/App#100]") {
		t.Errorf("mod log %q", posts)
	}
	edits := e.rest.Edits()
	if len(edits) != 1 || !strings.Contains((*edits[0].Embeds)[0].Description, textSent+"[Example/App#100]") {
		t.Errorf("card %+v", edits)
	}
	if dms := e.dms.texts(); len(dms) != 0 {
		t.Errorf("DMs %q although the card said it", dms)
	}
	e.workFor(time.Hour)
	if posts := e.posts.texts(); len(posts) != 0 || len(e.rest.Edits()) != 1 {
		t.Errorf("told again: %q", posts)
	}
}

// TestUnclear: an answer that doesn't say whether the issue exists has it looked for, and only an issue
// that was never created is sent again.
func TestUnclear(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		plan  []string
		made  int
		state string
	}{
		{"created, connection lost", []string{"lost"}, 1, "filed"},
		{"created, unreadable answer", []string{"garbled"}, 1, "filed"},
		{"created, answer without a number", []string{"numberless"}, 1, "filed"},
		{"created, 500", []string{"500"}, 1, "filed"},
		{"not created, connection lost", []string{"cut"}, 1, "filed"},
		{"not created, 502", []string{"!502"}, 1, "filed"},
		{"not created, 408", []string{"!408"}, 1, "filed"},
		{"200 instead of 201", []string{"!200"}, 1, "filed"},
		{"not created twice", []string{"!502", "cut"}, 0, "failed unclear"},
		{"second created, lost", []string{"cut", "lost"}, 1, "filed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			e.gh.edit(func() { e.gh.plan = tt.plan })
			e.file(alice, "Broken")
			e.workFor(13 * time.Minute) // while the member's card can still say it
			if got := e.gh.titles(); len(got) != tt.made {
				t.Errorf("issues %q, want %d", got, tt.made)
			}
			e.wantState("Broken", tt.state)
			if dms, edits := e.dms.texts(), e.rest.Edits(); len(dms) != 0 || len(edits) == 0 {
				t.Errorf("DMs %q, %d edits", dms, len(edits))
			}
		})
	}
}

// TestCrash: whenever the bot stops while an issue is being filed, the next start files it once.
func TestCrash(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		plan string // what GitHub does with the request the crash interrupts
	}{
		{"GitHub never got the request", "cut"},
		{"GitHub created the issue", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			e.file(alice, "Broken")
			ctx, crash := context.WithCancel(t.Context())
			e.gh.edit(func() {
				e.gh.plan = []string{tt.plan}
				e.gh.hold = func(r *http.Request) {
					if r.Method == http.MethodPost {
						crash()
					}
				}
			})
			if _, err := e.s.sendStep(ctx, &e.send); !errors.Is(err, context.Canceled) {
				t.Fatalf("step: %v", err)
			}
			e.wantState("Broken", "sending")
			e.gh.edit(func() { e.gh.hold = nil })
			// The fake may still be serving the request it was asked before the crash.
			for range 200 {
				var plan int
				e.gh.edit(func() { plan = len(e.gh.plan) })
				if plan == 0 {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			e.clk.Advance(20 * time.Minute)
			e.restart()
			e.workFor(time.Hour)
			e.wantMade("Broken")
			e.wantState("Broken", "filed")
			if dms := e.dms.texts(); len(dms) != 1 || !strings.Contains(dms[0], textSent) {
				t.Errorf("DMs %q, want the link", dms)
			}
		})
	}
}

// TestUnstoredOutcome: the database fails after GitHub created the issue.
func TestUnstoredOutcome(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.file(alice, "Broken")
	e.sql(`ALTER TABLE github_filings ADD CONSTRAINT broken CHECK (status <> 'filed')`)
	if _, err := e.s.sendStep(t.Context(), &e.send); err == nil {
		t.Fatal("no error")
	}
	e.sql(`ALTER TABLE github_filings DROP CONSTRAINT broken`)
	e.restart()
	e.workFor(time.Hour)
	e.wantMade("Broken")
	e.wantState("Broken", "filed")
}

// TestSearchDecides: only a read of the whole list says that an issue isn't there.
func TestSearchDecides(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.gh.edit(func() { e.gh.plan = []string{"lost"} })
	e.file(alice, "Broken")
	e.work()
	e.gh.edit(func() { e.gh.status["/repositories/11/issues"] = http.StatusBadGateway })
	e.workFor(3 * time.Hour)
	e.wantState("Broken", "unclear")
	e.wantMade("Broken")
	e.gh.edit(func() { clear(e.gh.status); e.gh.null = true })
	e.workFor(3 * time.Hour)
	e.wantState("Broken", "unclear")
	e.gh.edit(func() { e.gh.null = false })
	e.workFor(10 * time.Minute)
	e.wantState("Broken", "filed")
	e.wantMade("Broken")
}

// TestListedLate: GitHub's list may be minutes behind.
func TestListedLate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.gh.edit(func() { e.gh.plan, e.gh.lag = []string{"lost"}, 4*time.Minute })
	e.file(alice, "Broken")
	e.workFor(time.Hour)
	e.wantState("Broken", "filed")
	e.wantMade("Broken")
}

// TestAttempts: only the attempt that started a request may start it or say how it ended, so two bots
// over one database, as during an update, don't both send or overwrite each other.
func TestAttempts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.file(alice, "Broken")
	ctx, now := t.Context(), e.clk.Now()
	f, ok, err := nextQueued(ctx, e.pool, testGuild, now)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	start := func(n int32, want bool) {
		t.Helper()
		a := f.attempt
		a.n = n
		if got, err := startSending(ctx, e.pool, testGuild, a, now, now); err != nil || got != want {
			t.Errorf("start attempt %d: %t, %v", n, got, err)
		}
	}
	start(0, true)
	start(0, false)
	start(1, false) // it is being sent
	first := attempt{number: f.number, status: statusSending, n: 1}
	if ok, err := requeue(ctx, e.pool, testGuild, first, reasonGitHub, now); err != nil || !ok {
		t.Fatal(ok, err)
	}
	start(0, false)
	start(1, true)
	if ok, err := finishFiled(ctx, e.pool, testGuild, first, 7, nil, now); err != nil || ok {
		t.Errorf("the first attempt ended the second: %t, %v", ok, err)
	}
	second := attempt{number: f.number, status: statusSending, n: 2}
	if ok, err := markUnclear(ctx, e.pool, testGuild, second, now); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := finishFailed(ctx, e.pool, testGuild, second, reasonRefused, now); err != nil || ok {
		t.Errorf("a late answer ended a filing that is looked for: %t, %v", ok, err)
	}
}

// TestChangedMeanwhile: what is checked before the request is checked again as it is committed, and
// the connection can't change while the request runs.
func TestChangedMeanwhile(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.file(alice, "Broken")
	e.gh.edit(func() {
		e.gh.hold = func(r *http.Request) {
			if r.Method == http.MethodGet {
				e.set.Mode = ModeOff
			}
		}
	})
	e.work()
	e.wantMade()
	e.wantState("Broken", "queued off")
	e.set.Mode = ModeOn
	e.gh.edit(func() {
		e.gh.hold = func(*http.Request) {
			if len(e.s.changing) == 0 {
				t.Error("the connection may change during a request")
			}
		}
	})
	e.workFor(time.Minute)
	e.wantMade("Broken")
}

// TestUnclearCounts: an issue that may exist uses up the server's limits.
func TestUnclearCounts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.set.ServerHourly = 1
	e.gh.edit(func() { e.gh.plan = []string{"lost"}; e.gh.status["/repositories/11/issues"] = http.StatusBadGateway })
	e.file(alice, "A")
	e.file(alice, "B")
	e.workFor(10 * time.Minute)
	e.wantState("A", "unclear")
	e.wantState("B", "queued limit")
}

// TestSearchPages: the issue is found behind more than a page of newer ones.
func TestSearchPages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.gh.edit(func() { e.gh.plan = []string{"lost"} })
	e.file(alice, "Broken")
	e.work()
	e.gh.edit(func() {
		for range 3 * searchPage {
			i := e.gh.made[0]
			i.number, i.created, i.in.Body = 200+len(e.gh.made), e.clk.Now().Add(time.Second), "other"
			e.gh.made = append(e.gh.made, i)
		}
	})
	e.workFor(time.Hour)
	e.wantState("Broken", "filed")
	if n := len(e.gh.titles()); n != 1+3*searchPage {
		t.Errorf("%d issues", n)
	}
}

// TestSearchEndless: a list too long to read says nothing.
func TestSearchEndless(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.gh.edit(func() { e.gh.plan = []string{"lost"} })
	e.file(alice, "Broken")
	e.work()
	e.gh.edit(func() {
		i := e.gh.made[0]
		i.in.Body = "other"
		e.gh.made = append(e.gh.made, slices.Repeat([]ghIssue{i}, searchPage*searchPages)...)
	})
	e.workFor(20 * time.Minute)
	e.wantState("Broken", "unclear")
}

// TestForgedMark: only an issue of the account's own whose first line is the mark is the filing's.
func TestForgedMark(t *testing.T) {
	t.Parallel()
	mark := issueform.Mark{1, 2, 3}
	line := mark.Line()
	w := sought{account: botAccount, mark: mark}
	issue := func(fn func(*wireIssue)) *wireIssue {
		i := &wireIssue{Number: 5, Body: line + "\ntext"}
		i.User.ID = botAccount
		fn(i)
		return i
	}
	for _, tt := range []struct {
		name string
		edit func(*wireIssue)
		want bool
	}{
		{"its own", func(*wireIssue) {}, true},
		{"CRLF", func(i *wireIssue) { i.Body = line + "\r\ntext" }, true},
		{"another author", func(i *wireIssue) { i.User.ID = 1 }, false},
		{"a pull request", func(i *wireIssue) { i.PullRequest = &struct{}{} }, false},
		{"further down", func(i *wireIssue) { i.Body = "text\n" + line }, false},
		{"with more on the line", func(i *wireIssue) { i.Body = line + " x\ntext" }, false},
		{"another mark", func(i *wireIssue) { i.Body = issueform.Mark{9}.Line() + "\ntext" }, false},
		{"no number", func(i *wireIssue) { i.Number = 0 }, false},
	} {
		if got := issue(tt.edit).is(&w); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestCopiedMark: an issue that is another filing's already isn't taken for this one.
func TestCopiedMark(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.file(alice, "First")
	e.work()
	e.wantState("First", "filed")
	e.gh.edit(func() { e.gh.plan = []string{"cut"} })
	e.file(alice, "Second")
	e.clk.Advance(writeEvery)
	e.work()
	e.wantState("Second", "unclear")
	// Someone who can edit issues put the second's mark into the first.
	e.sql(`UPDATE github_filings SET search_from = 'epoch' WHERE title = 'Second'`)
	var mark []byte
	if err := e.pool.QueryRow(t.Context(), `SELECT mark FROM github_filings WHERE title = 'Second'`).Scan(&mark); err != nil {
		t.Fatal(err)
	}
	e.gh.edit(func() { e.gh.made[0].in.Body = issueform.Mark(mark).Line() + "\n" })
	e.workFor(time.Hour)
	e.wantMade("First", "Second")
	e.wantState("Second", "filed")
}

// TestAnswers: an answer that rules an issue out queues or ends the filing, and nothing is looked for.
func TestAnswers(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		plan, says string
		state      string // at once
		then       string // after an hour
	}{
		{"!422", "", "failed refused", "failed refused"},
		{"!400", "", "failed refused", "failed refused"},
		{"!307", "", "queued target", "filed"},
		{"!403", "", "queued target", "queued target"},
		{"!404", "", "queued target", "queued target"},
		{"!429", "", "queued github", "filed"},
		{"!403", "You have exceeded a secondary rate limit", "queued github", "filed"},
		{"!401", "", "queued account", "queued account"},
	} {
		t.Run(tt.plan+tt.says, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			e.gh.edit(func() { e.gh.plan, e.gh.says = []string{tt.plan}, tt.says })
			e.file(alice, "Broken")
			e.work()
			e.wantState("Broken", tt.state)
			e.workFor(time.Hour)
			e.wantState("Broken", tt.then)
			for _, r := range e.gh.requests() {
				if strings.HasPrefix(r, "GET /repositories/11/issues ") {
					t.Errorf("looked for an issue that can't exist: %s", r)
				}
			}
		})
	}
}

// TestHeld: what keeps the queue waiting is stored and shown, nothing is sent meanwhile, and the queue
// goes on once it is over.
func TestHeld(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		hold  func(e *env)
		free  func(e *env)
		state string
	}{
		{"off", func(e *env) { e.set.Mode = ModeOff }, func(e *env) { e.set.Mode = ModeOn }, "queued off"},
		{"repository archived", func(e *env) { e.gh.repos[0].archived = true }, func(e *env) { e.gh.repos[0].archived = false }, "queued target"},
		{"GitHub down", func(e *env) { e.gh.status["/repos/Example/App"] = 503 }, func(e *env) { clear(e.gh.status) }, "queued github"},
		{"account refused", func(e *env) { delete(e.gh.tokens, tokenA) }, func(e *env) { e.connect(tokenB, "example/app") }, "queued account"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			e.file(alice, "Broken")
			e.gh.edit(func() { tt.hold(e) })
			e.gh.requests()
			e.workFor(10 * time.Minute)
			if reqs := e.gh.requests(); tt.name == "off" && len(reqs) != 0 {
				t.Errorf("asked GitHub although filing is off: %q", reqs)
			}
			e.wantState("Broken", tt.state)
			e.wantMade()
			edits := e.rest.Edits()
			if len(edits) != 1 || *edits[0].Content != textSaved {
				t.Errorf("card %+v", edits)
			}
			if tt.name == "account refused" {
				tt.free(e)
			} else {
				e.gh.edit(func() { tt.free(e) })
			}
			e.workFor(time.Hour)
			e.wantState("Broken", "filed")
			e.wantMade("Broken")
		})
	}
}

// TestDropped: what can't be sent any more fails and says why.
func TestDropped(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		change func(e *env)
		state  string
		says   string
	}{
		{"form switched off", func(e *env) { e.set.Forms = nil }, "failed form_off", "**Your report was NOT sent:** this kind of report isn't available any more. Please tell the staff."},
		{"repository removed", func(e *env) { e.connect(tokenA, "example/docs") }, "failed target_gone", "**Your report was NOT sent:** it couldn't be posted on GitHub. Please tell the staff."},
		{"another account", func(e *env) {
			call[Account](e, "POST "+PathAccount, tokenBody(tokenC, 9002, "example/app"))
		}, "failed other_account", "**Your report was NOT sent:** it couldn't be posted on GitHub. Please tell the staff."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			e.file(alice, "Broken")
			tt.change(e)
			e.workFor(time.Hour)
			e.wantState("Broken", tt.state)
			e.wantMade()
			if edits := e.rest.Edits(); len(edits) != 1 || !strings.Contains((*edits[0].Embeds)[0].Description, tt.says) {
				t.Errorf("card %+v", edits)
			}
		})
	}
}

func TestServerLimits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.acc.trusted = append(e.acc.trusted, alice)
	e.set.ServerHourly, e.set.ServerDaily = 2, 3
	for _, title := range []string{"A", "B", "C", "D"} {
		e.file(alice, title)
	}
	e.workFor(30 * time.Minute)
	e.wantMade("A", "B")
	e.wantState("C", "queued limit")
	if posts := e.posts.texts(); len(posts) != 3 || !strings.Contains(posts[2], "2 issues in an hour") {
		t.Errorf("mod log %q", posts)
	}
	e.workFor(time.Hour)
	e.wantMade("A", "B", "C")
	e.workFor(20 * time.Hour)
	e.wantMade("A", "B", "C")
	e.workFor(5 * time.Hour)
	e.wantMade("A", "B", "C", "D")
	limits := 0
	for _, p := range e.posts.texts() {
		if strings.Contains(p, "Server limit") {
			limits++
		}
	}
	if limits != 1 {
		t.Errorf("%d more posts about limits, want one", limits)
	}
}

func TestSpacing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	for _, title := range []string{"A", "B", "C"} {
		e.file(alice, title)
	}
	e.workFor(time.Minute)
	e.wantMade("A", "B", "C")
	for i := 1; i < len(e.gh.made); i++ {
		if d := e.gh.made[i].created.Sub(e.gh.made[i-1].created); d < writeEvery {
			t.Errorf("issue %d came %v after the last", i, d)
		}
	}
}

// TestGuessedPause: limits that name no time double from a minute to an hour.
func TestGuessedPause(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.gh.edit(func() { e.gh.status["/repos/Example/App"] = http.StatusTooManyRequests })
	e.file(alice, "Broken")
	for i, want := range []time.Duration{1, 2, 4, 8, 16, 32, 60, 60} {
		e.work()
		limit, ok := errors.AsType[*limitError](e.s.Client.allowed())
		if !ok || limit.until.Sub(e.clk.Now()) != want*time.Minute {
			t.Errorf("wait %d is %v, want %d min", i, limit, want)
		}
		e.clk.Advance(want * time.Minute)
	}
	e.gh.edit(func() { clear(e.gh.status) })
	e.workFor(time.Minute)
	e.wantState("Broken", "filed")
}

func TestExpiry(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.file(alice, "Broken")
	e.set.Mode = ModeOff
	e.work()
	e.clk.Advance(waitFor)
	e.dms.state = cases.DMSkipped
	e.work()
	e.wantState("Broken", "expired off")
	if dms := e.dms.texts(); len(dms) != 1 || !strings.Contains(dms[0], "**Your report was NOT sent:** it had to wait for more than 14 days. Please tell the staff.") {
		t.Errorf("DMs %q", dms)
	}
	e.dms.state, e.dms.refused = cases.DMFailed, true
	e.clk.Advance(tellAgain)
	e.work()
	e.clk.Advance(tellAgain)
	e.work()
	if dms := e.dms.texts(); len(dms) != 1 {
		t.Errorf("DMs %q, want one more and then none", dms)
	}
	e.clk.Advance(bodyFor)
	e.step()
	var body *string
	if err := e.pool.QueryRow(t.Context(), `SELECT body FROM github_filings`).Scan(&body); err != nil || body != nil {
		t.Errorf("body %v, %v", body, err)
	}
}

// TestDMRetried: a DM Discord didn't take is sent again, also after a restart, unless the member takes
// none; it isn't tried forever.
func TestDMRetried(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		refused bool
		fails   time.Duration
		first   int // the DMs tried while they fail
		then    int
		told    told
	}{
		{"an error", false, 90 * time.Second, 2, 1, toldDM},
		{"closed DMs", true, time.Hour, 1, 0, toldClosed},
		{"an error that lasts", false, 48 * time.Hour, maxTells, 0, toldFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			e.file(alice, "Broken")
			e.restart()
			e.dms.state, e.dms.refused = cases.DMFailed, tt.refused
			e.work()
			e.restart()
			e.work() // woken, but not due
			e.workFor(tt.fails)
			if dms := e.dms.texts(); len(dms) != tt.first {
				t.Errorf("%d DMs, want %d", len(dms), tt.first)
			}
			e.dms.state, e.dms.refused = cases.DMSent, false
			e.workFor(24 * time.Hour)
			if dms := e.dms.texts(); len(dms) != tt.then || tt.then == 1 && !strings.Contains(dms[0], textSent) {
				t.Errorf("DMs %q, want %d", dms, tt.then)
			}
			var got told
			if err := e.pool.QueryRow(t.Context(), `SELECT told FROM github_filings`).Scan(&got); err != nil || got != tt.told {
				t.Errorf("told %q, %v, want %q", got, err, tt.told)
			}
		})
	}
}

// TestRepositoryFails: a repository GitHub keeps answering an error for holds its own issues and no
// others, and health names it.
func TestRepositoryFails(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusUnavailableForLegalReasons, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready2()
			e.acc.trusted = append(e.acc.trusted, alice)
			e.gh.edit(func() { e.gh.status["/repos/Example/App"] = status })
			for _, title := range []string{"A", "B", "C"} {
				e.submit(alice, "bug", title)
			}
			e.gh.requests()
			e.submit(alice, "docs", "Docs")
			e.workFor(time.Minute)
			e.wantMade("Docs")
			e.wantState("A", "queued github")
			e.wantState("C", "queued github")
			asked := func() (n int) {
				for _, r := range e.gh.requests() {
					if strings.HasPrefix(r, "GET /repos/Example/App ") {
						n++
					}
				}
				return n
			}
			if n := asked(); n != 1 {
				t.Errorf("asked %d times for a repository with three issues", n)
			}
			if got := e.submit(alice, "bug", "D").text; got != textSaved {
				t.Errorf("another issue for it: %q", got)
			}
			if got := e.submit(alice, "docs", "Docs 2").text; got != textSending {
				t.Errorf("another issue for the other: %q", got)
			}
			e.workFor(12 * time.Hour)
			e.wantMade("Docs", "Docs 2")
			for _, p := range []string{"Example/App: GitHub isn't answering", "Issues waiting for over an hour"} {
				if got := e.problems(); !slices.Contains(got, p) || len(got) != 2 {
					t.Errorf("problems %q, want %q", got, p)
				}
			}
			e.gh.edit(func() { clear(e.gh.status) })
			e.workFor(time.Hour)
			if n := len(e.gh.titles()); n != 6 {
				t.Errorf("%d issues once it answers", n)
			}
			if got := e.problems(); len(got) != 0 {
				t.Errorf("problems once it answers %q", got)
			}
		})
	}
}

// TestConnectForgetsSilence: a repository GitHub didn't answer for doesn't make an issue wait once an account
// is connected again.
func TestConnectForgetsSilence(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.gh.edit(func() { e.gh.status["/repos/Example/App"] = http.StatusUnavailableForLegalReasons })
	e.submit(alice, "bug", "First")
	e.work()
	if got := e.submit(alice, "bug", "Second").text; got != textSaved {
		t.Errorf("while it doesn't answer: %q", got)
	}
	e.gh.edit(func() { clear(e.gh.status) })
	e.connect(tokenB, "example/app")
	if got := e.submit(alice, "bug", "Third").text; got != textSending {
		t.Errorf("connected again: %q", got)
	}
}

// TestSubmittedWhileHeld: an issue submitted while the queue waits says so at once, and nothing
// edits the card to the same.
func TestSubmittedWhileHeld(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		hold func(e *env)
	}{
		{"rate limit", func(e *env) {
			e.s.Client.mu.Lock()
			defer e.s.Client.mu.Unlock()
			e.s.Client.blocked = e.clk.Now().Add(time.Hour)
		}},
		{"connections break", func(e *env) {
			e.gh.edit(func() {
				e.gh.hold = func(*http.Request) { panic(http.ErrAbortHandler) } //nolint:forbidigo // how a handler breaks its connection
			})
		}},
		{"server limit", func(e *env) { e.set.ServerHourly = 1 }},
		{"token refused", func(e *env) { e.gh.edit(func() { delete(e.gh.tokens, tokenA) }) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready2()
			e.submit(alice, "bug", "First")
			e.work()
			tt.hold(e)
			e.submit(alice, "bug", "Second")
			e.workFor(20 * time.Second)
			edits := len(e.rest.Edits())
			if got := e.submit(bob, "docs", "Third").text; got != textSaved {
				t.Errorf("submit: %q", got)
			}
			if got := e.command(bob, "mine", "").text; !strings.Contains(got, "Third: "+mineWaiting) {
				t.Errorf("mine: %q", got)
			}
			e.work()
			if n := len(e.rest.Edits()); n != edits {
				t.Errorf("%d more edits", n-edits)
			}
			// One committed as the hold began doesn't know of it yet.
			e.sql(`UPDATE github_filings SET reason = '' WHERE title = 'Third'`)
			e.work()
			if got := e.command(bob, "mine", "").text; !strings.Contains(got, "Third: "+mineWaiting) {
				t.Errorf("mine once the job ran: %q", got)
			}
		})
	}
}

// TestSubmitFindsHold: the first issue a full server limit holds says so, before the job has looked.
func TestSubmitFindsHold(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready2()
	e.submit(alice, "bug", "First")
	e.work()
	e.restart()
	e.set.ServerHourly = 1
	if got := e.submit(bob, "docs", "Second").text; got != textSaved {
		t.Errorf("submit: %q", got)
	}
}

// TestCheckingShown: while GitHub is searched the card says that the report is saved, and /issue mine that it waits.
func TestCheckingShown(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.gh.edit(func() { e.gh.plan = []string{"cut"} })
	e.file(alice, "Broken")
	e.work()
	if edits := e.rest.Edits(); len(edits) != 1 || *edits[0].Content != textSaved {
		t.Errorf("card %+v", edits)
	}
	if got := e.command(alice, "mine", "").text; !strings.Contains(got, "Broken: "+mineWaiting) {
		t.Errorf("mine: %q", got)
	}
}

// TestKept: old texts and drafts go although nothing is sent, as in Shadow, and without an account.
func TestKept(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.file(alice, "Broken")
	e.work()
	e.write(alice, "Draft", "x")
	call[Account](e, "POST "+PathDisconnect, map[string]any{})
	left := func() (n int) {
		t.Helper()
		err := e.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM github_drafts) + 10 * (SELECT count(body) FROM github_filings)`).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, tt := range []struct {
		after time.Duration
		want  int
	}{{draftFor - time.Hour, 11}, {time.Hour, 10}, {bodyFor - draftFor, 0}} {
		e.clk.Advance(tt.after)
		e.step()
		if n := left(); n != tt.want {
			t.Errorf("%v later: %d kept, want %d", tt.after, n, tt.want)
		}
	}
}

// TestCardLost: a card that can't be edited any more is replaced by a DM.
func TestCardLost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.file(alice, "Broken")
	e.rest.Fail(discordtest.MethodUpdateInteractionResponse, errors.New("unknown webhook"))
	e.work()
	if dms := e.dms.texts(); len(dms) != 1 || !strings.Contains(dms[0], textSent) {
		t.Errorf("DMs %q", dms)
	}
	e.file(alice, "Later")
	e.set.Mode = ModeOff
	e.clk.Advance(cardFor)
	e.set.Mode = ModeOn
	edits := len(e.rest.Edits())
	e.work()
	if dms := e.dms.texts(); len(dms) != 1 || len(e.rest.Edits()) != edits {
		t.Errorf("DMs %q for a card too old", dms)
	}
}

// TestDroppedLabels: labels GitHub leaves out are in health while the account's role is too low to set
// them, and gone from it once the role is enough; dropped under such a role they never are.
func TestDroppedLabels(t *testing.T) {
	t.Parallel()
	for _, role := range []string{"pull", "triage"} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.gh.repos[0].files["bug.yml"] = "labels: [Bug, new]\n" + simpleForm
			e.gh.repos[0].role = role
			e.ready()
			e.gh.edit(func() { e.gh.unlabels = true })
			e.file(alice, "Broken")
			e.work()
			var dropped int
			if err := e.pool.QueryRow(t.Context(), `SELECT cardinality(dropped) FROM github_filings`).Scan(&dropped); err != nil || dropped == 0 {
				t.Fatalf("%d labels dropped, %v", dropped, err)
			}
			got := e.problems()
			if role == "triage" {
				if len(got) != 0 {
					t.Errorf("problems %q", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], "1 issue without labels in the last day") {
				t.Errorf("problems %q", got)
			}
			e.gh.edit(func() { e.gh.repos[0].role = "triage" })
			e.clk.Advance(checkEvery)
			e.step()
			if got := e.problems(); len(got) != 0 {
				t.Errorf("problems with Triage %q", got)
			}
		})
	}
}

// TestRunSend: the job files what is submitted while it runs, without waiting for its timer.
func TestRunSend(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- e.s.runSend(ctx) }()
	e.file(alice, "Broken")
	for range 1000 {
		if len(e.gh.titles()) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.wantMade("Broken")
	stop()
	if err := <-done; err != nil {
		t.Errorf("job ended with %v", err)
	}
}
