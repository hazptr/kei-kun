package cases_test

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// TestClose: an open temporary ban ends once, keeping what else its extra holds; its post shows how
// instead of the expiry. Other cases don't end.
func TestClose(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	target := snowflake.ID(77)
	end := ts(time.Now().Add(time.Hour))
	ban := func(action string) cases.Case {
		return e.create(t, cases.New{
			GuildID: 1, Action: action, TargetID: target, ModeratorID: 5, ExpiresAt: &end,
			Extra: map[string]any{"k": "v"},
		})
	}
	first, timeout := ban("tempban"), ban("timeout")
	e.post(t, first)
	e.posts.Flush(t.Context())
	first = e.get(t, first.Number)

	closed, ok, err := e.svc.Close(t.Context(), e.pool, first.ID, cases.End{How: cases.EndPermanent, Case: 47})
	want := cases.End{How: cases.EndPermanent, Case: 47}
	if err != nil || !ok || closed.Active || closed.End != want || !reflect.DeepEqual(closed.Extra, map[string]any{"k": "v"}) {
		t.Fatalf("closed %+v, %v, %v", closed, ok, err)
	}
	if got := e.get(t, first.Number); !reflect.DeepEqual(got, closed) {
		t.Errorf("stored %+v, want %+v", got, closed)
	}
	if got, ok, err := e.svc.ByID(t.Context(), e.pool, first.ID); err != nil || !ok || !reflect.DeepEqual(got, closed) {
		t.Errorf("by ID %+v, %v, %v", got, ok, err)
	}
	e.svc.RefreshPost(t.Context(), closed)
	e.posts.Flush(t.Context())
	embeds := editedEmbeds(t, e, modLog, closed.LogMessageID)
	names := make([]string, 0, len(embeds[0].Fields))
	for _, f := range embeds[0].Fields {
		names = append(names, f.Name+": "+f.Value)
	}
	if !slices.Contains(names, "Ended: Permanent, case 47") || slices.ContainsFunc(names, func(n string) bool {
		return n[:7] == "Expires" || n[:6] == "Active"
	}) {
		t.Errorf("post's fields %q", names)
	}

	for name, id := range map[string]int64{"closed already": first.ID, "a timeout": timeout.ID, "no case": 999} {
		if c, ok, err := e.svc.Close(t.Context(), e.pool, id, cases.End{How: cases.EndLifted}); ok || err != nil {
			t.Errorf("%s: %+v, %v, %v", name, c, ok, err)
		}
	}
	if got := e.get(t, first.Number); got.End != want {
		t.Errorf("end %+v after a second Close", got.End)
	}
	if _, ok, err := e.svc.ByID(t.Context(), e.pool, 999); ok || err != nil {
		t.Errorf("no case by ID: %v, %v", ok, err)
	}
}

// TestCloseWithoutCase: an end no case brought names none.
func TestCloseWithoutCase(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.create(t, cases.New{GuildID: discordtest.GuildID, Action: "tempban", TargetID: 77, ModeratorID: 5})
	closed, ok, err := e.svc.Close(t.Context(), e.pool, c.ID, cases.End{How: cases.EndLifted})
	if err != nil || !ok || closed.End != (cases.End{How: cases.EndLifted}) {
		t.Fatalf("%+v, %v, %v", closed, ok, err)
	}
	if f := fields(closed); !slices.Contains(f, "Ended=Lifted") {
		t.Errorf("fields %q", f)
	}
}

// TestBanSince: the first ban of the user in the guild after the time, from any source
// but the audit log.
func TestBanSince(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ban := func(action, source string, guild, target snowflake.ID) cases.Case {
		return e.create(t, cases.New{GuildID: guild, Action: action, TargetID: target, ModeratorID: 5, Source: source})
	}
	since := ban("ban", cases.SourceBot, discordtest.GuildID, 77).CreatedAt // at that moment: not after it
	want := func(number int) {
		t.Helper()
		c, ok, err := e.svc.BanSince(t.Context(), e.pool, discordtest.GuildID, 77, since)
		if err != nil || ok != (number != 0) || c.Number != number {
			t.Errorf("%+v, %v, %v; want case %d", c, ok, err, number)
		}
	}
	want(0)
	ban("tempban", cases.SourceBot, discordtest.GuildID, 77)
	ban("unban", cases.SourceExpiry, discordtest.GuildID, 77)
	ban("ban", cases.SourceBot, discordtest.GuildID, 78)
	ban("ban", cases.SourceBot, discordtest.GuildID+1, 77)
	if _, err := e.pool.Exec(t.Context(), `UPDATE cases SET source = 'audit', audit_entry_id = 9 WHERE id = $1`,
		ban("ban", cases.SourceBot, discordtest.GuildID, 77).ID); err != nil {
		t.Fatal(err)
	}
	want(0)
	ban("softban", cases.SourceAntispam, discordtest.GuildID, 77) // leaves no ban
	want(0)
	first := ban("ban", cases.SourceAntispam, discordtest.GuildID, 77)
	ban("ban", cases.SourceDashboard, discordtest.GuildID, 77)
	want(first.Number)
}

// TestSourceExpiry: a case the bot's own unban opens is stored, filtered and labelled as one.
func TestSourceExpiry(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.create(t, cases.New{GuildID: discordtest.GuildID, Action: "unban", TargetID: 77, ModeratorID: 5, Source: cases.SourceExpiry})
	if !slices.Contains(cases.Sources(), cases.SourceExpiry) || !slices.Contains(fields(c), "Source=Expiry") {
		t.Errorf("sources %q, fields %q", cases.Sources(), fields(c))
	}
	got, err := e.svc.Search(t.Context(), e.pool, discordtest.GuildID, cases.Filter{Sources: []string{cases.SourceExpiry}, Limit: 10})
	if err != nil || len(got) != 1 || got[0].Number != c.Number {
		t.Errorf("search %+v, %v", got, err)
	}
}
