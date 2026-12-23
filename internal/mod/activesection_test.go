package mod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// read is a GET's answer as staffViewer, or as v.
func read[T any](t *testing.T, e testEnv, path, query string, v *webapi.Viewer) T {
	t.Helper()
	got := e.send(t, change{path: path, query: query, viewer: v})
	if got.status != http.StatusOK || got.err != nil {
		t.Fatalf("%s?%s: %+v", path, query, got)
	}
	var out T
	if err := json.Unmarshal([]byte(got.body), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// viewerWith is staffViewer with these capabilities only.
func viewerWith(caps ...core.CapID) *webapi.Viewer {
	v := staffViewer()
	v.Caps = caps
	return &v
}

// cacheTimedOut has the gateway cache list id as timed out until until.
func (e testEnv) cacheTimedOut(id snowflake.ID, until *time.Time, roles ...snowflake.ID) {
	e.client.Caches.AddMember(discord.Member{
		User: discord.User{ID: id}, GuildID: discordtest.GuildID, RoleIDs: roles, CommunicationDisabledUntil: until,
	})
}

// timeoutCase opens a timeout case about target ending at end.
func (e testEnv) timeoutCase(t *testing.T, target snowflake.ID, end time.Time, reason string) int {
	t.Helper()
	c, err := e.svc.Create(t.Context(), e.pool, cases.New{
		GuildID: discordtest.GuildID, Action: "timeout", TargetID: target, ModeratorID: staffID, Reason: reason, ExpiresAt: &end,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c.Number
}

// TestActiveTimeouts: who is timed out by the member cache, the first to end first, each with the case
// that gave it its end, and Lift for whom the viewer's untimeout would take.
func TestActiveTimeouts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	at := func(d time.Duration) *time.Time { return ptr(testNow().Add(d)) }
	const native, moved, protected, over, free = 2001, 2002, 2003, 2004, 2005
	e.cacheTimedOut(memberID, at(2*time.Hour))
	e.cacheTimedOut(native, at(time.Hour))
	e.cacheTimedOut(moved, at(3*time.Hour), midRole)
	e.cacheTimedOut(protected, at(4*time.Hour), staffRole)
	e.cacheTimedOut(over, at(0))
	e.cacheTimedOut(free, nil)
	e.timeoutCase(t, memberID, *at(time.Hour), "first")
	own := e.timeoutCase(t, memberID, at(2*time.Hour).Add(400*time.Microsecond), "second\nline")
	e.timeoutCase(t, memberID, *at(30 * time.Minute), "an earlier one, recorded late")
	e.timeoutCase(t, moved, *at(5 * time.Hour), "another end")

	got := read[ActiveTimeouts](t, e, PathActiveTimeouts, "", nil)
	lines := make([]string, 0, len(got.Items))
	for _, i := range got.Items {
		number, by := 0, snowflake.ID(0)
		if i.Case != nil {
			number, by = *i.Case, *i.ModeratorID
		}
		lines = append(lines, fmt.Sprintf("%d %s case=%d by=%d %q lift=%t", i.UserID, i.EndsAt.Sub(testNow()), number, by, i.Reason, i.CanLift))
		if got.People[i.UserID].Name == "" {
			t.Errorf("%d unnamed", i.UserID)
		}
	}
	want := []string{
		`2001 1h0m0s case=0 by=0 "" lift=true`,
		fmt.Sprintf(`%d 2h0m0s case=%d by=%d "second line" lift=true`, memberID, own, staffID),
		`2002 3h0m0s case=0 by=0 "" lift=false`,
		`2003 4h0m0s case=0 by=0 "" lift=false`,
	}
	if !slices.Equal(lines, want) || got.Total != 4 || got.People[staffID].Name == "" {
		t.Errorf("total %d:\n%s\nwant\n%s", got.Total, strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	for _, i := range read[ActiveTimeouts](t, e, PathActiveTimeouts, "", viewerWith(CapCasesView)).Items {
		if i.CanLift {
			t.Errorf("%d: Lift without the capability", i.UserID)
		}
	}
	one := read[ActiveTimeouts](t, e, PathActiveTimeouts, "member="+memberID.String(), nil)
	if len(one.Items) != 1 || one.Items[0].UserID != memberID || one.Total != 1 {
		t.Errorf("one member: %+v", one)
	}
	for _, id := range []string{"2005", "2004", "999"} {
		if none := e.send(t, change{path: PathActiveTimeouts, query: "member=" + id}); none.body != `{"items":[],"total":0,"people":{}}` {
			t.Errorf("member %s: %+v", id, none)
		}
	}
}

// TestActiveParams: a parameter that isn't one, or can't be read, is refused.
func TestActiveParams(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, tt := range []struct{ path, query, want string }{
		{PathActiveTimeouts, "member=x", "400 bad_request"},
		{PathActiveTimeouts, "member=1&member=2", "400 bad_request"},
		{PathActiveTimeouts, "limit=3", "400 bad_request"},
		{PathActiveBans, "member=0", "400 bad_request"},
		{PathActiveBans, "user=1", "400 bad_request"},
		{PathActiveBans, "limit=0", "400 bad_request"},
		{PathActiveBans, "before=a&before=b", "400 bad_request"},
		{PathActiveBans, "before=x", "400 bad_cursor"},
		{PathActiveBans, "before=" + webapi.Cursor(unbanCursor{ID: 4}), "400 bad_cursor"},
	} {
		if got := e.send(t, change{path: tt.path, query: tt.query}).problem(t); !strings.HasPrefix(got, tt.want+":") {
			t.Errorf("%s?%s: %s, want %s", tt.path, tt.query, got, tt.want)
		}
	}
}

// TestActiveBans: the temporary bans by their end, a page at a time, each with its case's reason as it is
// now, and what became of the last try to lift it; one that ended is gone.
func TestActiveBans(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ban := func(id snowflake.ID, duration string) {
		t.Helper()
		e.discordMember(id)
		body := fmt.Sprintf(`{"duration":%q,"reason":"spam"}`, duration)
		if got := e.send(t, change{path: PathTempban, value: id.String(), body: body}); got.status != http.StatusOK {
			t.Fatalf("%+v", got)
		}
	}
	for i, d := range []string{"3h", "1h", "2h", "2h"} {
		ban(snowflake.ID(3001+i), d)
	}
	if got := e.send(t, change{path: PathCaseReason, value: "2", body: `{"reason":"raid","baseReason":"spam"}`}); got.status != http.StatusOK {
		t.Fatalf("%+v", got)
	}
	var ids []snowflake.ID
	var first ActiveBan
	next := ""
	for page := range 3 {
		q := "limit=2"
		if next != "" {
			q += "&before=" + next
		}
		got := read[ActiveBans](t, e, PathActiveBans, q, nil)
		if page == 0 {
			first = got.Items[0]
		}
		for _, i := range got.Items {
			ids = append(ids, i.UserID)
			if got.People[i.UserID].Name == "" || got.People[staffID].Name == "" {
				t.Errorf("people %+v", got.People)
			}
		}
		if next = got.Next; next == "" {
			break
		}
	}
	if want := []snowflake.ID{3002, 3003, 3004, 3001}; !slices.Equal(ids, want) || next != "" {
		t.Errorf("bans %v, want %v", ids, want)
	}
	if first.Case == nil || *first.Case != 2 || first.Reason != "raid" || first.ModeratorID == nil || *first.ModeratorID != staffID ||
		!first.EndsAt.Equal(testNow().Add(time.Hour)) || !first.CanUnban || first.Cause != "" {
		t.Errorf("first %+v", first)
	}
	if one := read[ActiveBans](t, e, PathActiveBans, "member=3001", viewerWith(CapCasesView)); len(one.Items) != 1 ||
		one.Items[0].UserID != 3001 || one.Items[0].CanUnban {
		t.Errorf("one member, no capability: %+v", one)
	}
	if got := e.send(t, change{path: PathUnban, value: "3001", body: `{}`}); got.status != http.StatusOK {
		t.Fatalf("%+v", got)
	}
	if none := e.send(t, change{path: PathActiveBans, query: "member=3001"}); none.body != `{"items":[],"next":"","people":{}}` {
		t.Errorf("after the unban: %+v", none)
	}
}

// TestActiveBanCause: why the last try failed is a word the page knows, never the error's text.
func TestActiveBanCause(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"refused", refusal(rest.JSONErrorCodeLackPermissionsToPerformAction), "permissions"},
		{"rate limited", discordError(http.StatusTooManyRequests, 0), "rate_limited"},
		{"server error", discordError(http.StatusBadGateway, 0), "no_answer"},
		{"other", errors.New("password=hunter2"), "other"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newBanEnv(t)
			e.discordMember(memberID)
			if got := e.send(t, memberRoutes()[ActionTempban]); got.status != http.StatusOK {
				t.Fatalf("%+v", got)
			}
			e.clock.add(2 * time.Hour)
			e.rest.Fail(discordtest.MethodDeleteBan, tt.err)
			e.looks(t)
			if got := read[ActiveBans](t, e.testEnv, PathActiveBans, "", nil); len(got.Items) != 1 || got.Items[0].Cause != tt.want {
				t.Errorf("%+v, want %s", got.Items, tt.want)
			}
			// As an earlier version left it.
			if _, err := e.pool.Exec(t.Context(), `UPDATE scheduled_actions SET last_error = 'unban 5: dial tcp 10.0.0.1'`); err != nil {
				t.Fatal(err)
			}
			if got := e.send(t, change{path: PathActiveBans}); !strings.Contains(got.body, `"cause":"other"`) || strings.Contains(got.body, "10.0.0.1") {
				t.Errorf("%s", got.body)
			}
		})
	}
}

// TestActiveBanWithoutCase: a ban whose case isn't open yet shows what it will be opened with.
func TestActiveBanWithoutCase(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, err := insertUnban(t.Context(), e.pool, discordtest.GuildID, memberID,
		unbanPayload{Reason: "spam", Moderator: staffID, Source: cases.SourceDashboard}, testNow().Add(time.Hour), testNow()); err != nil {
		t.Fatal(err)
	}
	got := read[ActiveBans](t, e, PathActiveBans, "", nil)
	if len(got.Items) != 1 || got.Items[0].Case != nil || got.Items[0].Reason != "spam" || *got.Items[0].ModeratorID != staffID {
		t.Errorf("%+v", got.Items)
	}
}

// TestManyTimeouts: 300 timed out of 50,000 cached members: MaxTimeouts of them, the first to end, in
// one read of the database and well under a request's time.
func TestManyTimeouts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const members, timedOut = 50_000, 300
	for i := range members {
		m := discord.Member{User: discord.User{ID: snowflake.ID(1_000_000 + i)}, GuildID: discordtest.GuildID, RoleIDs: []snowflake.ID{bareMod}}
		if i%(members/timedOut) == 0 && i/(members/timedOut) < timedOut {
			m.CommunicationDisabledUntil = ptr(testNow().Add(time.Duration(members-i) * time.Second))
			m.RoleIDs = nil
		}
		e.client.Caches.AddMember(m)
	}
	reads := 0
	readDB := e.mod.section.Read
	e.mod.section.Read = func(ctx context.Context, fn func(q db.DBTX) error) error { reads++; return readDB(ctx, fn) }
	start := time.Now()
	got := read[ActiveTimeouts](t, e, PathActiveTimeouts, "", nil)
	took := time.Since(start)
	t.Logf("took %v", took)
	if got.Total != timedOut || len(got.Items) != MaxTimeouts || reads != 1 || took > 5*time.Second {
		t.Errorf("%d of %d in %d reads and %v", len(got.Items), got.Total, reads, took)
	}
	if !slices.IsSortedFunc(got.Items, func(a, b ActiveTimeout) int { return a.EndsAt.Compare(b.EndsAt) }) || !got.Items[0].CanLift {
		t.Errorf("first %+v", got.Items[0])
	}
}
