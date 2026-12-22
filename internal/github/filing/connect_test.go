package filing

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/secrets"
)

func TestConnect(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pic := &png{}
	e.s.Avatars = pic
	if a, _ := call[Account](e, "GET "+PathAccount, nil); a.State != StateNone || a.Identity != nil || a.Targets == nil {
		t.Fatalf("before: %+v", a)
	}
	c, summary := call[Checked](e, "POST "+PathCheck, tokenBody(tokenA, 0, " Example/App ", "example/docs"))
	if !c.OK || c.Identity.ID != botAccount || c.Identity.Login != "project-bot" || c.Previous != nil || c.ExpiresAt == nil ||
		summary != "" || !strings.HasPrefix(c.Identity.Avatar, "data:image/png;base64,") {
		t.Fatalf("check: %+v, summary %q", c, summary)
	}
	if u := pic.got.URL; u.Host != avatarHost || u.Query().Get("s") != avatarSize || pic.got.Header.Get("Authorization") != "" {
		t.Errorf("avatar request %s %v", u, pic.got.Header)
	}
	for _, r := range c.Targets {
		if r.Problem != "" || r.Opens != OpensYes || r.Role != RoleTriage || r.Writes || !r.Labels {
			t.Errorf("target %+v", r)
		}
	}
	if got := e.stored(secretToken); got != "" {
		t.Error("the check stored the token")
	}
	a, summary := call[Account](e, "POST "+PathAccount, tokenBody(tokenA, botAccount, "example/app", "example/docs"))
	if a.State != StateOK || len(a.Targets) != 2 || a.Targets[0].ID != appRepo || a.Targets[0].Name != "Example/App" ||
		*a.ConnectedBy != adminID || a.Identity.Avatar == "" || a.Revocation != nil {
		t.Errorf("account %+v", a)
	}
	if summary != "connect GitHub account @project-bot: Example/App, example/docs" {
		t.Errorf("summary %q", summary)
	}
	if e.stored(secretToken) != tokenA {
		t.Error("token not stored")
	}
	for _, b := range e.gh.bodies {
		if b != "" && b != "{}" {
			t.Errorf("sent body %q, want only the probe's", b)
		}
	}
}

// TestRefusals: each refusal of ADR 0026 §1 names its field and says what to change.
func TestRefusals(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	app := []string{"example/app"}
	e.gh.repos = append(e.gh.repos,
		&ghRepo{id: 21, name: "example/secret", private: true}, &ghRepo{id: 22, name: "example/old", archived: true},
		&ghRepo{id: 23, name: "example/quiet", issuesOff: true})
	e.gh.moved["example/was"] = "/repositories/11"
	e.gh.status["/repos/example/barred"] = http.StatusForbidden
	e.gh.tokens["github"+"_pat_app"] = &ghAccount{id: 5, login: "an-app", kind: "Bot"}
	e.gh.tokens["github"+"_pat_pending"] = &ghAccount{id: botAccount, login: "project-bot", refuses: true}
	for _, c := range []struct {
		name, token string
		targets     []string
		field, want string
	}{
		{"no token", "", app, "token", "Paste a token."},
		{"classic", "ghp" + "_abcdefghijklmnopqrstuvwxyz", app, "token", "Not a fine-grained token. Create one that starts with github_pat_."},
		{"line end", tokenA + "\n", app, "token", "Not a fine-grained token. Create one that starts with github_pat_."},
		{"GITHUB_TOKEN", "github" + "_pat_index", app, "token", "This is GITHUB_TOKEN. Create another token."},
		{"unknown", "github" + "_pat_gone", app, "token", "Refused by GitHub: revoked or expired. Create a new token."},
		{"an app", "github" + "_pat_app", app, "token", "Not a user account. Create the token as a user."},
		{"no targets", tokenA, nil, "targets", "Add a repository."},
		{"too many", tokenA, slices.Repeat(app, 11), "targets", "At most 10 repositories."},
		{"bad name", tokenA, []string{"example/app", "https://github.com/x"}, "targets.1", "Not a repository. Enter owner/name."},
		{"twice", tokenA, []string{"example/app", "EXAMPLE/app"}, "targets.1", "Listed twice."},
		{"owners", tokenA, []string{"example/app", "other/app"}, "targets.1", "Another owner. A token covers one owner."},
		{"not found", tokenA, []string{"example/none"}, "targets.0", "Not found. Correct the name, or make it public."},
		{"barred", tokenA, []string{"example/barred"}, "targets.0", "Access refused. Allow fine-grained tokens in the organisation's settings."},
		{"moved", tokenA, []string{"example/was"}, "targets.0", "Renamed or moved. Enter the new name."},
		{"private", tokenA, []string{"example/secret"}, "targets.0", "Private. Make it public."},
		{"archived", tokenA, []string{"example/old"}, "targets.0", "Archived. Unarchive it."},
		{"issues off", tokenA, []string{"example/quiet"}, "targets.0", "Issues off. Turn them on in its settings."},
		{"pending", "github" + "_pat_pending", app, "targets.0", "Can't open issues. Approve the token, or add this repository to it."},
	} {
		id := botAccount
		if c.name == "an app" {
			id = 5
		}
		status, code, texts := e.refused("POST "+PathAccount, tokenBody(c.token, id, c.targets...))
		if status != http.StatusUnprocessableEntity || code != "validation" || len(texts) != 2 || texts[c.field] != c.want {
			t.Errorf("%s: %d %s %q, want %s: %q", c.name, status, code, texts, c.field, c.want)
		}
	}
	if a, _ := call[Account](e, "GET "+PathAccount, nil); a.State != StateNone || e.stored(secretToken) != "" {
		t.Errorf("a refusal stored something: %+v", a)
	}
	// The check shows a target's problem in its row.
	c, _ := call[Checked](e, "POST "+PathCheck, tokenBody(tokenA, 0, "example/app", "example/old"))
	if c.OK || c.Targets[0].Problem != "" || c.Targets[1].Problem != "Archived. Unarchive it." {
		t.Errorf("check %+v", c)
	}
	// GitHub answering the probe in another way tells nothing, which stops nothing.
	e.gh.edit(func() { e.gh.issues = http.StatusBadRequest })
	if c, _ = call[Checked](e, "POST "+PathCheck, tokenBody(tokenA, 0, "example/app")); !c.OK || c.Targets[0].Opens != OpensUnknown {
		t.Errorf("check with an unclear probe %+v", c)
	}
	e.gh.edit(func() { e.gh.status["/user"] = http.StatusBadGateway })
	if status, code, _ := e.refused("POST "+PathCheck, tokenBody(tokenA, 0, "example/app")); status != http.StatusServiceUnavailable || code != CodeGitHubUnavailable {
		t.Errorf("GitHub down: %d %s", status, code)
	}
	for _, route := range []string{PathTest, PathTargets, PathRefresh, PathDisconnect} {
		body := map[string]any{}
		if route == PathTargets {
			body = map[string]any{"targets": app, "accountId": botAccount}
		}
		if status, code, _ := e.refused("POST "+route, body); status != http.StatusConflict || code != CodeNotConnected {
			t.Errorf("%s with no account: %d %s", route, status, code)
		}
	}
}

// TestOtherAccount: Connect with a token of another account than the one confirmed changes nothing.
func TestOtherAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.connect(tokenA, "example/app")
	c, _ := call[Checked](e, "POST "+PathCheck, tokenBody(tokenC, 0, "example/app"))
	if c.Previous == nil || c.Previous.ID != botAccount || c.Identity.Login != "someone-else" {
		t.Errorf("check %+v", c)
	}
	status, code, texts := e.refused("POST "+PathAccount, tokenBody(tokenC, botAccount, "example/app"))
	if status != http.StatusConflict || code != CodeAccountChanged || texts[""] != "The token belongs to @someone-else. Check it again." {
		t.Errorf("%d %s %q", status, code, texts)
	}
	if e.stored(secretToken) != tokenA || e.stored(secretOld) != "" {
		t.Error("the stored token changed")
	}
}

func TestTargets(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	before := e.connect(tokenA, "example/app")
	e.step()
	e.clk.add(time.Hour)
	a, summary := call[Account](e, "POST "+PathTargets, map[string]any{"targets": []string{"example/docs", "example/app"}, "accountId": botAccount})
	if len(a.Targets) != 2 || a.Targets[0].ID != docsRepo || !a.ConnectedAt.Equal(*before.ConnectedAt) || a.Revocation != nil {
		t.Errorf("account %+v", a)
	}
	if summary != "set repositories of GitHub account @project-bot: example/docs, Example/App" {
		t.Errorf("summary %q", summary)
	}
	if f, _ := call[Forms](e, "GET "+PathForms, nil); len(f.Items) != 1 || f.ReadAt != nil {
		t.Errorf("the kept target's forms went: %+v", f)
	}
	// The filing group names forms, never a target.
	e.set.Forms = []FormRef{{Form: "other/app/bug.yml"}}
	e.step()
	if a, _ = call[Account](e, "GET "+PathAccount, nil); len(a.Targets) != 2 {
		t.Errorf("targets %+v after a settings change", a.Targets)
	}
	if h := e.s.Health(t.Context()); !slices.Contains(h.Problems, "other/app/bug.yml: not a connected repository") {
		t.Errorf("problems %q", h.Problems)
	}
}

// TestRecheck: the hourly check finds what changed on GitHub.
func TestRecheck(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.connect(tokenA, "example/app", "example/docs")
	e.step()
	e.gh.requests()
	e.clk.add(checkEvery)
	e.gh.edit(func() { e.gh.repos[1].id = 99; e.gh.repos[0].role = "push" })
	e.step()
	for _, r := range e.gh.requests() {
		if strings.HasPrefix(r, "POST") {
			t.Errorf("a scheduled check sent %s", r)
		}
	}
	a, _ := call[Account](e, "GET "+PathAccount, nil)
	if a.Targets[0].Problem != "" || !a.Targets[0].Writes ||
		a.Targets[1].Problem != "Another repository has this name now. Save the repositories again." || a.Targets[1].ID != docsRepo {
		t.Errorf("targets %+v", a.Targets)
	}
	if h := e.s.Health(t.Context()); !slices.Contains(h.Problems, "example/docs: replaced") || !h.Connected {
		t.Errorf("health %+v", h)
	}
	// A target the test found refused stays so: the hourly check can't see it.
	e.gh.edit(func() { e.gh.repos[1].id = docsRepo; e.gh.tokens[tokenA].refuses = true })
	c, summary := call[Checked](e, "POST "+PathTest, map[string]any{})
	if c.OK || c.Targets[0].Opens != OpensNo || summary != "test GitHub account @project-bot" {
		t.Errorf("test %+v, %q", c, summary)
	}
	e.gh.edit(func() { e.gh.tokens[tokenA].refuses = false })
	e.clk.add(checkEvery)
	e.step()
	if a, _ = call[Account](e, "GET "+PathAccount, nil); a.Targets[0].Problem == "" {
		t.Error("the hourly check cleared what it can't see")
	}
	if c, _ = call[Checked](e, "POST "+PathTest, map[string]any{}); !c.OK {
		t.Errorf("test %+v", c)
	}
	// GitHub not answering changes nothing until health says so.
	e.gh.edit(func() { e.gh.status["/user"] = http.StatusBadGateway })
	for range failingAfter {
		e.clk.add(checkEvery)
		e.step()
	}
	if a, _ = call[Account](e, "GET "+PathAccount, nil); a.State != StateOK || a.Targets[0].Problem != "" {
		t.Errorf("account %+v", a)
	}
	if h := e.s.Health(t.Context()); !slices.Contains(h.Problems, "GitHub account check failing: HTTP 502") {
		t.Errorf("problems %q", h.Problems)
	}
	e.gh.edit(func() { delete(e.gh.status, "/user"); delete(e.gh.tokens, tokenA) })
	e.clk.add(checkEvery)
	e.step()
	if a, _ = call[Account](e, "GET "+PathAccount, nil); a.State != StateRejected {
		t.Errorf("state %s after a 401", a.State)
	}
	if h := e.s.Health(t.Context()); !slices.Contains(h.Problems, "GitHub account token rejected") {
		t.Errorf("problems %q", h.Problems)
	}
	_, _, texts := e.refused("POST "+PathTest, map[string]any{})
	if texts["token"] != "Refused by GitHub: revoked or expired. Create a new token." {
		t.Errorf("test of a rejected token: %q", texts)
	}
}

// TestReplace: the same token again revokes nothing; another one has the old one revoked, once
// the request running with it is over, and a restart in between carries on.
func TestReplace(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.connect(tokenA, "example/app")
	if a := e.connect(tokenA, "example/app"); a.Revocation != nil || e.stored(secretOld) != "" {
		t.Fatalf("the same token again: %+v", a.Revocation)
	}
	e.step()
	if len(e.gh.revoked) != 0 {
		t.Fatal("the same token again was revoked")
	}
	a := e.connect(tokenB, "example/app")
	if a.Revocation == nil || a.Revocation.State != RevocationStateRunning || e.stored(secretToken) != tokenB || e.stored(secretOld) != tokenA {
		t.Fatalf("another token: %+v", a.Revocation)
	}
	if status, code, _ := e.refused("POST "+PathAccount, tokenBody(tokenA, botAccount, "example/app")); status != http.StatusConflict || code != CodeRevoking {
		t.Errorf("the dying token again: %d %s", status, code)
	}
	if status, code, _ := e.refused("POST "+PathDisconnect, Disconnect{Revoke: true}); status != http.StatusConflict || code != CodeRevoking {
		t.Errorf("disconnect with revoke meanwhile: %d %s", status, code)
	}
	e.gh.edit(func() { e.gh.keep = true })
	if next := e.step(); next.After(e.clk.now().Add(revokeFirst)) || !slices.Equal(e.gh.revoked, []string{tokenA}) {
		t.Errorf("next %s, revoked %q", next, e.gh.revoked)
	}
	e.due, e.s = schedule{}, e.service("discord secret") // a restart
	e.gh.edit(func() { e.gh.keep = false })
	e.step()
	a, _ = call[Account](e, "GET "+PathAccount, nil)
	if a.Revocation == nil || a.Revocation.State != RevocationStateDone || e.stored(secretOld) != "" || e.stored(secretToken) != tokenB {
		t.Errorf("after: %+v", a.Revocation)
	}
	e.clk.add(revokedShown)
	if a, _ = call[Account](e, "GET "+PathAccount, nil); a.Revocation != nil {
		t.Errorf("a day later: %+v", a.Revocation)
	}
}

// TestRevokeWaits: a request running with the old token ends before it is revoked.
func TestRevokeWaits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.connect(tokenA, "example/app")
	e.connect(tokenB, "example/app")
	started, release := make(chan struct{}), make(chan struct{})
	e.gh.edit(func() {
		e.gh.hold = func(r *http.Request) {
			if r.URL.Path == "/repos/example/slow" {
				close(started)
				<-release
			}
		}
		e.gh.reqs = nil
	})
	sent := make(chan error, 1)
	go func() {
		_, err := e.s.Client.repo(t.Context(), secrets.NewValue(tokenA), "example/slow")
		sent <- err
	}()
	<-started
	stepped := make(chan error, 1)
	go func() {
		_, err := e.s.step(context.WithoutCancel(t.Context()), &e.due)
		stepped <- err
	}()
	select {
	case err := <-stepped:
		t.Fatalf("the job didn't wait for the running request: %v", err)
	case <-time.After(20 * time.Millisecond): // long enough for a revoke that doesn't wait
	}
	if reqs := e.gh.requests(); len(reqs) != 1 {
		t.Errorf("requests while one runs: %q", reqs)
	}
	close(release)
	if err := <-sent; !isStatus(err, http.StatusNotFound) {
		t.Errorf("the running request: %v", err)
	}
	if err := <-stepped; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.gh.revoked, []string{tokenA}) {
		t.Errorf("revoked %q", e.gh.revoked)
	}
}

func TestDisconnect(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.connect(tokenA, "example/app")
	e.step()
	a, summary := call[Account](e, "POST "+PathDisconnect, Disconnect{})
	if a.State != StateNone || a.Revocation != nil || summary != "disconnect GitHub account @project-bot" || e.stored(secretToken) != "" {
		t.Errorf("%+v %q", a, summary)
	}
	if f, _ := call[Forms](e, "GET "+PathForms, nil); len(f.Items) != 0 {
		t.Errorf("forms after: %+v", f)
	}
	e.gh.keep = true
	e.connect(tokenA, "example/app")
	a, summary = call[Account](e, "POST "+PathDisconnect, Disconnect{Revoke: true})
	if a.Revocation == nil || a.Revocation.State != RevocationStateRunning || summary != "disconnect GitHub account @project-bot, revoke token" {
		t.Errorf("%+v %q", a, summary)
	}
	for range 40 {
		e.step()
		e.clk.add(30 * time.Second)
	}
	a, _ = call[Account](e, "GET "+PathAccount, nil)
	if a.Revocation == nil || a.Revocation.State != RevocationStateFailed || e.stored(secretOld) != "" || len(e.gh.revoked) != 1 {
		t.Errorf("after %s: %+v, asked %d times", revokeFor, a.Revocation, len(e.gh.revoked))
	}
	if h := e.s.Health(t.Context()); h.Connected || len(h.Fields) != 1 || h.Fields[0].Value != "@project-bot: not revoked" {
		t.Errorf("health %+v", h)
	}
}

// TestUnreadable: with another Discord token the account says so at once, once in the mod log, and
// connecting again works.
func TestUnreadable(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.connect(tokenA, "example/app")
	e.step()
	e.due, e.s = schedule{}, e.service("another secret")
	e.step()
	e.step()
	if a, _ := call[Account](e, "GET "+PathAccount, nil); a.State != StateUnreadable {
		t.Errorf("state %s", a.State)
	}
	want := []string{"Stored token of @project-bot can't be read: the bot's Discord token changed. Connect the account again."}
	if got := e.posts.texts(); !slices.Equal(got, want) {
		t.Errorf("posts %q", got)
	}
	if h := e.s.Health(t.Context()); !slices.Contains(h.Problems, "Reconnect the GitHub account") {
		t.Errorf("problems %q", h.Problems)
	}
	if status, code, texts := e.refused("POST "+PathTest, map[string]any{}); status != http.StatusConflict || code != CodeNotConnected ||
		texts[""] != "Stored token can't be read. Connect the account again." {
		t.Errorf("test: %d %s %q", status, code, texts)
	}
	a := e.connect(tokenB, "example/app")
	if a.State != StateOK || a.Revocation == nil || a.Revocation.State != RevocationStateFailed {
		t.Errorf("connected again: %+v", a)
	}
}

func TestExpiryNotices(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	end := e.clk.now().Add(30 * 24 * time.Hour)
	e.gh.tokens[tokenA].expires = end.Format("2006-01-02 15:04:05 UTC")
	e.connect(tokenA, "example/app")
	var days []int
	for d := range 31 {
		e.step()
		if n := len(e.posts.texts()); n > 0 {
			days = append(days, 30-d)
			if n > 1 {
				t.Errorf("day %d: %d posts", d, n)
			}
			if h := e.s.Health(t.Context()); len(h.Problems) != 1 || !strings.HasPrefix(h.Problems[0], "GitHub account token expires 2027-01-21") {
				t.Errorf("day %d: problems %q", d, h.Problems)
			}
		}
		e.clk.add(24 * time.Hour)
	}
	if !slices.Equal(days, []int{21, 7, 1}) {
		t.Errorf("notices %v days before the end", days)
	}
}

func TestRateLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := e.connect(tokenA, "example/app")
	e.s.Client.mu.Lock()
	e.s.Client.blocked = e.clk.now().Add(20 * time.Minute)
	e.s.Client.mu.Unlock()
	status, code, texts := e.refused("POST "+PathTest, map[string]any{})
	if status != http.StatusServiceUnavailable || code != CodeGitHubUnavailable || texts[""] != "GitHub asked to wait. Try again in 20 minutes." {
		t.Errorf("%d %s %q", status, code, texts)
	}
	e.due.connection, e.due.check = *a.ConnectedAt, time.Time{}
	if next := e.step(); !next.Equal(e.s.Client.blocked) {
		t.Errorf("next %s, want the limit's end %s", next, e.s.Client.blocked)
	}
}
