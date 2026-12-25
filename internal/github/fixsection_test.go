package github

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// getFixes answers GET /fixes?query; the status of a refusal.
func (h *fixHarness) getFixes(query string) (webapi.Page[Fix], int) {
	h.t.Helper()
	return h.getFixesAs(webapi.Viewer{Member: core.Member{UserID: owner, GuildOwnerID: owner}}, query)
}

func (h *fixHarness) getFixesAs(v webapi.Viewer, query string) (webapi.Page[Fix], int) {
	h.t.Helper()
	s, err := webapi.Collect(h.m)
	if err != nil {
		h.t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(ep webapi.Endpoint) bool { return ep.Path == PathFixes && ep.Method == http.MethodGet })
	if i < 0 || s.Endpoints[i].Cap != capSettingsView {
		h.t.Fatalf("endpoint %d", i)
	}
	rec := httptest.NewRecorder()
	var page webapi.Page[Fix]
	if err := s.Endpoints[i].Serve(rec, httptest.NewRequestWithContext(webapi.WithViewer(h.ctx, v), http.MethodGet, "/x?"+query, http.NoBody)); err != nil {
		var ae *webapi.Error
		if !errors.As(err, &ae) {
			h.t.Fatal(err)
		}
		return page, ae.Status
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		h.t.Fatal(err)
	}
	return page, http.StatusOK
}

// TestFixesPage: the closings, newest first, with what came of each and of each channel; filtered and
// paged.
func TestFixesPage(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	if page, _ := h.getFixes(""); page.Items == nil || len(page.Items) != 0 {
		t.Errorf("empty: %+v", page)
	}
	msg := h.say(hintThread, fixA, "#1 #3")
	h.say(hintUnlisted, fixA, "#1")
	h.say(hintChan, fixB, "#4")
	h.fixed()
	h.fixes(0)
	h.closeIssue(3, "not_planned", "")
	h.closeIssue(4, "completed", "commit")
	h.fixes(0)
	page, _ := h.getFixes("")
	if len(page.Items) != 3 || page.Next != "" {
		t.Fatalf("page = %+v", page)
	}
	got := make([]string, 0, len(page.Items))
	for i := range page.Items {
		got = append(got, "#"+strconv.Itoa(page.Items[i].Number)+" "+string(page.Items[i].Status))
	}
	if want := []string{"#4 waiting", "#3 not_planned", "#1 out"}; !slices.Equal(got, want) {
		t.Errorf("items = %q, want %q", got, want)
	}
	f := page.Items[2]
	if f.Repo != appRepo || f.Title != "Example Scans: pages blank" || f.URL != "https://github.com/example-org/app/issues/1" ||
		f.PublishedAt == nil || !slices.Equal(f.Extensions, []FixExtension{{"Example Scans", "1.6.9"}}) || f.Total != 1 {
		t.Errorf("#1 = %+v", f)
	}
	want := FixChannel{ID: hintThread, Name: "Question", Jump: "https://discord.com/channels/42/9011/" + msg.String(), Result: FixResultSent}
	if len(f.Channels) != 1 || f.Channels[0] != want {
		t.Errorf("channels = %+v, want %+v", f.Channels, want)
	}
	if w := page.Items[0]; w.PublishedAt != nil || w.Extensions == nil || w.Channels[0].Result != FixResultNone {
		t.Errorf("#4 = %+v", w)
	}

	for query, want := range map[string]int{"status=waiting": 4, "status=out": 1, "status=not_planned": 3, "status=removed": 0} {
		page, _ := h.getFixes(query)
		if n := len(page.Items); (want == 0) != (n == 0) || n > 1 || n == 1 && page.Items[0].Number != want {
			t.Errorf("%s = %+v", query, page.Items)
		}
	}
	var paged []int
	next := ""
	for {
		page, status := h.getFixes("limit=1&before=" + next)
		if status != http.StatusOK || len(page.Items) != 1 || len(paged) > 3 {
			t.Fatalf("page after %v: %d %+v", paged, status, page)
		}
		paged = append(paged, page.Items[0].Number)
		if next = page.Next; next == "" {
			break
		}
	}
	if !slices.Equal(paged, []int{4, 3, 1}) {
		t.Errorf("paged = %v", paged)
	}
	for _, bad := range []string{"status=", "status=nope", "status=out&status=removed", "q=x", "before=x", "limit=0"} {
		if _, status := h.getFixes(bad); status != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, status)
		}
	}
}

// TestFixesPageMany: a fix with many channels lists the first and counts the rest.
func TestFixesPageMany(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1")
	h.closeIssue(1, "completed", "pr")
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO github_mentions (guild_id, repo, number, channel_id, created_at, mentioned_at)
		SELECT $1, $2, 1, n, $3, $3 FROM generate_series(1, $4::int) AS n`, testGuild, appRepo, h.clk.now(), maxFixChannels+4); err != nil {
		t.Fatal(err)
	}
	h.fixes(0)
	page, _ := h.getFixes("")
	if f := page.Items[0]; len(f.Channels) != maxFixChannels || f.Total != maxFixChannels+5 || f.Channels[0].ID != hintChan || f.Channels[1].Name != "" {
		t.Errorf("%d channels of %d: %+v", len(f.Channels), f.Total, f.Channels[:2])
	}
}

// TestFixedReplyText pins the message's forms (ADR 0027 §3).
func TestFixedReplyText(t *testing.T) {
	t.Parallel()
	const repo = "example-org/app"
	scans := FixedLine{Repo: repo, Number: 123, Title: "Reader shows no pages", Extensions: []FixedExtension{{Name: "Example Scans", Version: "1.6.9"}}}
	comics := FixedLine{Repo: repo, Number: 130, Title: "Add a language filter", Extensions: []FixedExtension{{Name: "Sample Comics", Version: "1.6.4"}}}
	added := FixedLine{Repo: repo, Number: 140, Title: "Add New Source", Extensions: []FixedExtension{{Name: "New Source", Version: "1.6.1", New: true}}}
	old := FixedLine{Repo: repo, Number: 150, Title: "Site shut down", Removed: true, Extensions: []FixedExtension{{Name: "Old Example"}}}
	both := old
	both.Extensions = []FixedExtension{{Name: "Old Example"}, {Name: "Older Example"}}
	two := scans
	two.Extensions = []FixedExtension{scans.Extensions[0], comics.Extensions[0]}
	issue := func(n, title string) string {
		return "[#" + n + "](https://github.com/example-org/app/issues/" + n + ") " + title
	}
	for _, tt := range []struct {
		name  string
		lines []FixedLine
		pings []snowflake.ID
		want  string
	}{
		{"one", []FixedLine{scans}, []snowflake.ID{7}, "<@7> Out now in **Example Scans 1.6.9**: " + issue("123", "Reader shows no pages") + "\nUpdate the extension."},
		{"one of two extensions", []FixedLine{two}, nil, "Out now in **Example Scans 1.6.9**, **Sample Comics 1.6.4**: " + issue("123", "Reader shows no pages") + "\nUpdate the extensions."},
		{"added", []FixedLine{added}, nil, "Out now in **New Source 1.6.1**: " + issue("140", "Add New Source")},
		{"removed", []FixedLine{old}, []snowflake.ID{7}, "<@7> **Old Example** was removed: " + issue("150", "Site shut down")},
		{"two removed", []FixedLine{both}, nil, "**Old Example**, **Older Example** were removed: " + issue("150", "Site shut down")},
		{"several", []FixedLine{old, scans, comics}, []snowflake.ID{7, 8}, "<@7> <@8> Out now:\n**Example Scans 1.6.9**: " + issue("123", "Reader shows no pages") +
			"\n**Sample Comics 1.6.4**: " + issue("130", "Add a language filter") + "\nUpdate the extensions.\n**Old Example** was removed: " + issue("150", "Site shut down")},
		{"twice the same extension", []FixedLine{scans, scans}, nil, "Out now:\n**Example Scans 1.6.9**: " + issue("123", "Reader shows no pages") +
			"\n**Example Scans 1.6.9**: " + issue("123", "Reader shows no pages") + "\nUpdate the extension."},
		{"only removals", []FixedLine{old, old}, nil, "**Old Example** was removed: " + issue("150", "Site shut down") + "\n**Old Example** was removed: " + issue("150", "Site shut down")},
	} {
		if got := FixedReply(tt.lines, tt.pings).Content; got != tt.want {
			t.Errorf("%s:\n got %q\nwant %q", tt.name, got, tt.want)
		}
	}
	hostile := FixedLine{Repo: repo, Number: 1, Title: "@everyone <@123>\n# [x](https://evil.example) **b**", Extensions: []FixedExtension{{Name: "@here <@&456>", Version: "<@9>"}}}
	mc := FixedReply([]FixedLine{hostile}, nil)
	if mention.MatchString(mc.Content) || strings.Contains(mc.Content, "@everyone") || strings.Contains(mc.Content, "@here") ||
		strings.Contains(mc.Content, "\n#") || strings.Contains(mc.Content, "](https://evil") || len(mc.AllowedMentions.Users)+len(mc.AllowedMentions.Parse) != 0 {
		t.Errorf("hostile text = %q", mc.Content)
	}
}

// TestFixedReplyFits: the longest lines never pass Discord's limit; what doesn't fit waits for the next
// message.
func TestFixedReplyFits(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	s := h.set.Current()
	ms := make([]dueMention, maxFixLines)
	long := strings.Repeat("*", 500)
	for i := range ms {
		h.client.Caches.AddMember(discord.Member{GuildID: testGuild, User: discord.User{ID: fixA + snowflake.ID(i)}})
		ms[i] = dueMention{
			fix:      fix{refKey: refKey{appRepo, i + 1}, reason: FixStatusOut, title: long, packages: []fixPackage{{Name: long, Version: long}, {Name: long, Version: long}, {Name: long, Version: long}}},
			repoName: strings.Repeat("o", 39) + "/" + strings.Repeat("r", 100), asker: fixA + snowflake.ID(i), askedAt: h.clk.now().Add(-time.Hour),
		}
	}
	mc, kept, pings := h.m.fixedMessage(&s, ms)
	if n := len([]rune(mc.Content)); n > maxContent || len(kept) == 0 || len(kept) == len(ms) || len(pings) != min(len(kept), maxPings) {
		t.Errorf("%d characters, %d issues, %d pings", n, len(kept), len(pings))
	}
	if _, kept, _ = h.m.fixedMessage(&s, ms[:1]); len(kept) != 1 {
		t.Error("one issue doesn't fit")
	}
	if mc, _, _ := h.m.fixedMessage(&s, ms[:1]); len([]rune(mc.Content)) > maxContent {
		t.Errorf("one issue has %d characters", len([]rune(mc.Content)))
	}
}

// TestFixesPageHidden: a channel or thread the viewer can't see is its ID alone.
func TestFixesPageHidden(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.say(hintThread, fixA, "#1")
	h.closeIssue(1, "completed", "pr")
	h.fixes(0)
	name := func(v webapi.Viewer) string {
		page, _ := h.getFixesAs(v, "")
		c := page.Items[0].Channels[0]
		if c.ID != hintThread {
			t.Fatalf("channel %+v", c)
		}
		return c.Name
	}
	if got := name(webapi.Viewer{Member: core.Member{UserID: owner, GuildOwnerID: owner}}); got != "Question" {
		t.Errorf("the owner reads %q", got)
	}
	if got := name(webapi.Viewer{UserID: fixB, Member: core.Member{UserID: fixB}}); got != "" {
		t.Errorf("a viewer without access reads %q", got)
	}
}
