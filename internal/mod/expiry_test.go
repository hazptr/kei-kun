package mod

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

// antispamCase is the case anti-spam opens for a ban of memberID.
func (e testEnv) antispamCase(ctx context.Context) error {
	_, err := e.svc.Create(ctx, e.pool, cases.New{
		GuildID: discordtest.GuildID, Action: "ban", TargetID: memberID, ModeratorID: discordtest.SelfID, Source: cases.SourceAntispam,
	})
	return err
}

// TestLook: every cell of ADR 0025 §3's table, before the end and at it, with the row's case open
// and, where a stop can leave it so, not.
func TestLook(t *testing.T) {
	t.Parallel()
	const ours = "Tempban 1 · By someone: spam"
	for _, tt := range []struct {
		name    string
		ban     string // the ban's reason; "" none
		unread  bool
		newer   bool // the bot banned them since
		audit   bool // a case read from the audit log since, which doesn't count
		started bool
		noCase  bool
		unsure  bool   // the ban may still be on its way
		early   string // state after a look before the end
		due     string // after one at the end
		lines   []string
	}{
		{name: "ours", ban: ours, early: "banned pending tempban:open", due: "free done tempban:over/2 unban(expiry)"},
		{name: "ours without a case", ban: ours, noCase: true, early: "banned pending tempban:open", due: "free done tempban:over/2 unban(expiry)"},
		{
			name: "ours and a newer case", ban: ours, newer: true, early: "banned cancelled tempban:permanent/0 ban(antispam)",
			due: "banned cancelled tempban:permanent/0 ban(antispam)", lines: []string{permanentLine(1)},
		},
		{
			name: "ours without a case and a newer one", ban: ours, newer: true, noCase: true, early: "banned cancelled ban(antispam)",
			due:   "banned cancelled ban(antispam)",
			lines: []string{fmt.Sprintf("Temporary ban now permanent: <@%d> (`%d`).", memberID, memberID)},
		},
		{
			name: "ours and an audit case", ban: ours, audit: true, early: "banned pending tempban:open ban(audit)",
			due: "free done tempban:over/3 ban(audit) unban(expiry)",
		},
		{
			name: "another", ban: "by hand", early: "banned cancelled tempban:permanent/0", due: "banned cancelled tempban:permanent/0",
			lines: []string{permanentLine(1)},
		},
		{name: "another, never ours", ban: "by hand", noCase: true, early: "banned cancelled", due: "banned cancelled"},
		{
			name: "another and a newer case", ban: "by hand", newer: true, early: "banned cancelled tempban:permanent/0 ban(antispam)",
			due: "banned cancelled tempban:permanent/0 ban(antispam)", lines: []string{permanentLine(1)},
		},
		{name: "none", early: "free cancelled tempban:lifted/0", due: "free cancelled tempban:lifted/0"},
		{name: "none, never ours", noCase: true, early: "free cancelled", due: "free cancelled"},
		{name: "none yet", noCase: true, unsure: true, early: "free pending", due: "free cancelled"},
		{name: "none, started", started: true, due: "free done tempban:over/2 unban(expiry)"},
		{name: "unreadable", ban: ours, unread: true, early: "banned pending tempban:open", due: "banned pending tempban:open"},
		{name: "unreadable, started", unread: true, started: true, due: "free pending tempban:open"},
	} {
		for _, due := range []bool{false, true} {
			want, when := tt.early, "early"
			if due {
				want, when = tt.due, "due"
			}
			if want == "" {
				continue
			}
			t.Run(tt.name+"/"+when, func(t *testing.T) {
				t.Parallel()
				e := newBanEnv(t)
				e.tempban(t, time.Hour)
				sql := `UPDATE scheduled_actions SET wake_at = now() - interval '100 years'`
				if tt.started {
					sql += `, started_at = now()`
				}
				if tt.noCase {
					sql += `, case_id = NULL`
				}
				if _, err := e.pool.Exec(t.Context(), sql); err != nil {
					t.Fatal(err)
				}
				if tt.noCase {
					if _, err := e.pool.Exec(t.Context(), `DELETE FROM cases`); err != nil {
						t.Fatal(err)
					}
					if _, err := e.pool.Exec(t.Context(), `UPDATE case_counters SET last_number = 0`); err != nil {
						t.Fatal(err)
					}
				}
				if tt.newer {
					if err := e.antispamCase(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				if tt.audit {
					if err := e.antispamCase(t.Context()); err != nil {
						t.Fatal(err)
					}
					if _, err := e.pool.Exec(t.Context(), `UPDATE cases SET source = 'audit', audit_entry_id = 9 WHERE action = 'ban'`); err != nil {
						t.Fatal(err)
					}
				}
				e.rest.Unban(memberID)
				if tt.ban != "" {
					e.rest.SetBan(memberID, tt.ban)
				}
				if tt.unread {
					e.rest.Fail(discordtest.MethodGetBan, discordtest.RESTError(http.StatusServiceUnavailable, 0))
				}
				next := testNow().Add(time.Hour)
				switch {
				case due:
					e.clock.Advance(time.Hour)
				case tt.unsure:
					next = testNow().Add(firstLook)
				case tt.noCase:
					e.clock.Advance(firstLook)
				}
				e.looks(t)
				e.wantState(t, want)
				if got := e.logLines(t); !slices.Equal(got, tt.lines) {
					t.Errorf("mod log %q, want %q", got, tt.lines)
				}
				for _, r := range e.rows(t) {
					if r.state == "pending" && !tt.unread && !r.wakeAt.Equal(next) {
						t.Errorf("next look %v, want %v", r.wakeAt, next)
					}
				}
			})
		}
	}
}

// TestUnbanAtEnd: what the bot's own unban looks like: its case, the audit log, the closed case's
// post, and no DM.
func TestUnbanAtEnd(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	e.tempban(t, time.Hour)
	e.posts.Flush(t.Context())
	e.clock.Advance(time.Hour)
	e.looks(t)
	e.posts.Flush(t.Context())
	const reason = "Temporary ban ended: case 1"
	c := e.getCase(t, 2)
	if c.Action != "unban" || c.Source != cases.SourceExpiry || c.ModeratorID != discordtest.SelfID || c.Reason != reason || c.DM != cases.DMNone {
		t.Errorf("case %+v", c)
	}
	calls := e.rest.Calls()
	i := slices.IndexFunc(calls, func(c discordtest.Call) bool { return c.Method == discordtest.MethodDeleteBan })
	if i < 0 || calls[i].Reason != reason || !calls[i].HasDeadline {
		t.Errorf("unban %+v", calls)
	}
	if n := len(e.dms(memberID)); n != 1 {
		t.Errorf("%d DMs, want the ban's only", n)
	}
	if p := e.modLogPosts(t); len(p) != 2 || !reflect.DeepEqual(p[1], []discord.Embed{cases.Embed(c)}) {
		t.Errorf("mod log %+v", p)
	}
	updated := e.rest.Updated()
	if len(updated) != 1 {
		t.Fatalf("edits %+v, want the closed case's", updated)
	}
	if ended, _ := field((*updated[0].Update.Embeds)[0], "Ended"); ended != "Over, case 2" {
		t.Errorf("closed case's post says %q", ended)
	}
	if wait := e.looks(t); wait != lookEvery {
		t.Errorf("sleeps %v with nothing left, want %v", wait, lookEvery)
	}
}

// crash is a stop at a point.
type crash struct{}

// crashing runs fn, which stops at the n-th point it reaches (from 0; never for -1), and returns the
// points it reached.
func (e banEnv) crashing(n int, fn func()) (reached []string) {
	e.p.set(func(point string) error {
		reached = append(reached, point)
		if len(reached) == n+1 {
			panic(crash{}) //nolint:forbidigo // the stop
		}
		return nil
	})
	defer e.p.set(nil)
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(crash); !ok {
				panic(r) //nolint:forbidigo // not ours
			}
		}
	}()
	fn()
	return reached
}

// TestStops: every ban action, and the end of a temporary ban, stopped between each two steps
// (ADR 0025 §12): what is left once the bot is back and the end has come is the state of the last
// step taken. A temporary ban is never left standing, a permanent one never lifted.
func TestStops(t *testing.T) {
	t.Parallel()
	type outcome struct{ from, state string } // from this point on, "" from the start
	ran := func(o Options, prepare func(m *Module) prepareFunc) func(t *testing.T, e banEnv) {
		return func(t *testing.T, e banEnv) {
			t.Helper()
			if _, err := e.run(t.Context(), t, prepare(e.mod), o); err != nil {
				t.Error(err)
			}
		}
	}
	existing := func(t *testing.T, e banEnv) { t.Helper(); e.tempban(t, time.Hour) }
	const ended = "free done tempban:over/2 unban(expiry)"
	for _, tt := range []struct {
		name  string
		setup func(t *testing.T, e banEnv)
		op    func(t *testing.T, e banEnv)
		want  []outcome
	}{
		{
			"tempban", nil, ran(Options{Duration: "1h"}, func(m *Module) prepareFunc { return m.PrepareTempban }),
			[]outcome{{"", "free"}, {before + "SendDM", "free cancelled"}, {after + "AddBan", ended}},
		},
		{
			"end", func(t *testing.T, e banEnv) { t.Helper(); e.tempban(t, time.Hour); e.clock.Advance(time.Hour) },
			func(t *testing.T, e banEnv) { t.Helper(); e.looks(t) },
			[]outcome{{"", ended}},
		},
		{
			"move the end", existing, ran(Options{Duration: "2h"}, func(m *Module) prepareFunc { return m.PrepareTempban }),
			[]outcome{{"", ended}, {before + "RefreshPost", "free done tempban:changed/2 tempban:over/3 unban(expiry)"}},
		},
		{
			"make permanent", existing, ran(Options{}, func(m *Module) prepareFunc { return m.PrepareBan }),
			[]outcome{{"", ended}, {before + "RefreshPost", "banned cancelled tempban:permanent/2 ban"}},
		},
		{
			"unban", existing, ran(Options{}, func(m *Module) prepareFunc { return m.PrepareUnban }),
			[]outcome{
				{"", ended},
				{after + "DeleteBan", "free cancelled tempban:lifted/0"},
				{before + "RefreshPost", "free cancelled tempban:lifted/2 unban"},
			},
		},
		{
			"ban", nil, ran(Options{}, func(m *Module) prepareFunc { return m.PrepareBan }),
			[]outcome{{"", "free"}, {after + "AddBan", "banned"}, {after + "Create", "banned ban"}},
		},
		{
			"softban", nil, ran(Options{}, func(m *Module) prepareFunc { return m.PrepareSoftban }),
			[]outcome{{"", "free"}, {after + "AddBan", "banned"}, {after + "DeleteBan", "free"}, {after + "Create", "free softban"}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			start := func(t *testing.T) banEnv {
				t.Helper()
				e := newBanEnv(t)
				if tt.setup != nil {
					tt.setup(t, e)
				}
				return e
			}
			e := start(t)
			all := e.crashing(-1, func() { tt.op(t, e) })
			for _, w := range tt.want[1:] {
				if !slices.Contains(all, w.from) {
					t.Fatalf("no point %q in %q", w.from, all)
				}
			}
			for n, point := range all {
				t.Run(fmt.Sprintf("%d %s", n, point), func(t *testing.T) {
					t.Parallel()
					want := ""
					for _, w := range tt.want {
						if w.from == "" || slices.Index(all, w.from) <= n {
							want = w.state
						}
					}
					e := start(t)
					if got := e.crashing(n, func() { tt.op(t, e) }); !slices.Equal(got, all[:n+1]) {
						t.Fatalf("reached %q, want %q", got, all[:n+1])
					}
					if unlock, ok := e.mod.locks.TryLock(memberID); !ok {
						t.Error("a stop holds the ban lock")
					} else {
						unlock()
					}
					e = e.restarted()
					for range 4 { // the first look, and both ends
						e.clock.Advance(time.Hour)
						e.looks(t)
					}
					e.wantState(t, want)
				})
			}
		})
	}
}

// TestSoftbanAfterStop: a /softban after a /tempban stopped at each point, before any look: it
// settles what is left first, so it never lifts the temporary ban or leaves its row behind.
func TestSoftbanAfterStop(t *testing.T) {
	t.Parallel()
	tempban := func(t *testing.T, e banEnv) func() {
		t.Helper()
		return func() {
			if _, err := e.run(t.Context(), t, e.mod.PrepareTempban, Options{Duration: "1h"}); err != nil {
				t.Error(err)
			}
		}
	}
	e := newBanEnv(t)
	all := e.crashing(-1, tempban(t, e))
	placed := slices.Index(all, after+"AddBan")
	for n, point := range all {
		t.Run(fmt.Sprintf("%d %s", n, point), func(t *testing.T) {
			t.Parallel()
			e := newBanEnv(t)
			e.crashing(n, tempban(t, e))
			e = e.restarted()
			want, final := "Case 1: softban, DM sent.", "softban"
			if n >= placed {
				want, final = "Already banned.", "tempban:over/2 unban(expiry)"
			} else if len(e.rows(t)) > 0 {
				e.must(t, e.mod.PrepareSoftban, Options{}, "Checking an earlier ban. Try again in a minute.")
				e.clock.Advance(firstLook)
			}
			e.must(t, e.mod.PrepareSoftban, Options{}, want)
			e.clock.Advance(time.Hour)
			e.looks(t)
			if got := e.state(t); !strings.HasPrefix(got, "free") || strings.Contains(got, "pending") || !strings.HasSuffix(got, final) {
				t.Errorf("state %q, want free … %s", got, final)
			}
		})
	}
}

// TestLateBan: Discord carries a temporary ban out after it gave no answer and whatever a moderator
// or an audit entry had the bot do meanwhile: it still ends on time.
func TestLateBan(t *testing.T) {
	t.Parallel()
	const checking = "Checking an earlier ban. Try again in a minute."
	for name, meanwhile := range map[string]func(t *testing.T, e banEnv){
		"nothing": func(*testing.T, banEnv) {},
		"tempban": func(t *testing.T, e banEnv) {
			t.Helper()
			e.must(t, e.mod.PrepareTempban, Options{Duration: "1h"}, checking)
		},
		"ban":     func(t *testing.T, e banEnv) { t.Helper(); e.must(t, e.mod.PrepareBan, Options{}, checking) },
		"softban": func(t *testing.T, e banEnv) { t.Helper(); e.must(t, e.mod.PrepareSoftban, Options{}, checking) },
		"unban":   func(t *testing.T, e banEnv) { t.Helper(); e.must(t, e.mod.PrepareUnban, Options{}, checking) },
		"audit entry": func(t *testing.T, e banEnv) {
			t.Helper()
			e.host.OnEvent(e.banEntry(discord.AuditLogEventMemberBanRemove, staffID))
			e.looks(t)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newBanEnv(t)
			e.p.set(func(point string) error {
				if point == before+"AddBan" {
					return errors.New("connection reset")
				}
				return nil
			})
			e.must(t, e.mod.PrepareTempban, Options{Duration: "1h"}, "No answer from Discord. Checking. DM already sent.")
			e.p.set(nil)
			e.clock.Advance(firstLook / 2)
			meanwhile(t, e)
			e.rest.SetBan(memberID, "Tempban 1 · By someone: spam")
			e.clock.Advance(firstLook / 2)
			e.looks(t)
			e.wantState(t, "banned pending tempban:open")
			e.clock.Advance(time.Hour)
			e.looks(t)
			e.wantState(t, "free done tempban:over/2 unban(expiry)")
		})
	}
}

// TestSoftbanOnTop: a finished softban of the honeypot's while the ban is on its way leaves no ban, so
// ours still ends.
func TestSoftbanOnTop(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	e.p.set(func(point string) error {
		if point != before+"AddBan" {
			return nil
		}
		e.p.set(nil)
		_, err := e.svc.Create(t.Context(), e.pool, cases.New{
			GuildID: discordtest.GuildID, Action: "softban", TargetID: memberID, ModeratorID: discordtest.SelfID, Source: cases.SourceAntispam,
		})
		return err
	})
	e.must(t, e.mod.PrepareTempban, Options{Duration: "1h"}, "Case 2: temporary ban, DM sent.")
	e.clock.Advance(time.Hour)
	e.looks(t)
	e.wantState(t, "free done softban(antispam) tempban:over/3 unban(expiry)")
}

// TestAntispamOnTop: anti-spam banning the member and opening its case at each point of a temporary
// ban's life. Its ban stands from then on; only one arriving once the look at the end has read the
// cases, and before its unban, is lifted with ours.
func TestAntispamOnTop(t *testing.T) {
	t.Parallel()
	life := func(t *testing.T, e banEnv, at func(phase, point string) error) {
		t.Helper()
		phase := "ban"
		e.p.set(func(point string) error { return at(phase, point) })
		if _, err := e.run(t.Context(), t, e.mod.PrepareTempban, Options{Duration: "1h"}); err != nil {
			t.Error(err)
		}
		phase = "early"
		if _, err := e.pool.Exec(t.Context(), `UPDATE scheduled_actions SET wake_at = $1 WHERE state = 'pending'`, e.clock.Now()); err != nil {
			t.Error(err)
		}
		e.looks(t)
		phase = "end"
		e.clock.Advance(time.Hour)
		e.looks(t)
		e.p.set(nil)
	}
	type at struct{ phase, point string }
	var all []at
	life(t, newBanEnv(t), func(phase, point string) error { all = append(all, at{phase, point}); return nil })
	end := slices.IndexFunc(all, func(a at) bool { return a.phase == "end" })
	read := end + slices.Index(all[end:], at{"end", after + "BanSince"})
	lifted := end + slices.Index(all[end:], at{"end", after + "DeleteBan"})
	if end < 0 || read < end || lifted < read {
		t.Fatalf("points %v", all)
	}
	for n, a := range all {
		t.Run(fmt.Sprintf("%d %s %s", n, a.phase, a.point), func(t *testing.T) {
			t.Parallel()
			e := newBanEnv(t)
			reached, opening := 0, chan error(nil)
			life(t, e, func(_, point string) error {
				reached++
				if reached == n+1 {
					if _, banned := e.rest.Banned(memberID); !banned {
						e.rest.SetBan(memberID, "anti-spam")
					}
					opening = make(chan error, 1)
					go func() { opening <- e.antispamCase(context.WithoutCancel(t.Context())) }()
				}
				// Our transaction holds the case numbers: its case is there once ours has ended.
				if opening == nil || point == after+"Create" || point == before+"Close" || point == after+"Close" {
					return nil
				}
				if err := <-opening; err != nil {
					t.Error(err)
				}
				opening = nil
				return nil
			})
			e.clock.Advance(time.Hour)
			e.looks(t)
			got := e.state(t)
			wantBan := "banned"
			if n >= read && n < lifted {
				wantBan = "free"
			}
			if !strings.HasPrefix(got, wantBan+" ") || strings.Contains(got, "pending") || strings.Contains(got, ":open") {
				t.Errorf("state %q, want %s and everything ended", got, wantBan)
			}
		})
	}
}

// TestLiftRefused: Discord refusing the unban clears started_at, so an unban by hand before the
// next look isn't taken for the bot's; no answer keeps it, and the next look tells.
func TestLiftRefused(t *testing.T) {
	t.Parallel()
	perms := refusal(rest.JSONErrorCodeLackPermissionsToPerformAction)
	for _, tt := range []struct {
		name    string
		point   string
		err     error
		started bool
		hand    bool // unbanned by hand before the next look
		want    string
	}{
		{"refused, then by hand", before + "DeleteBan", perms, false, true, "free cancelled tempban:lifted/0"},
		{"refused, then lifted", before + "DeleteBan", perms, false, false, "free done tempban:over/2 unban(expiry)"},
		{"no answer, landed", after + "DeleteBan", errors.New("connection reset"), true, false, "free done tempban:over/2 unban(expiry)"},
		{"no answer, didn't", before + "DeleteBan", errors.New("connection reset"), true, false, "free done tempban:over/2 unban(expiry)"},
		{"gone since the read", before + "DeleteBan", discordtest.ErrUnknownBan, true, true, "free done tempban:over/2 unban(expiry)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newBanEnv(t)
			e.tempban(t, time.Hour)
			e.clock.Advance(time.Hour)
			e.p.set(func(point string) error {
				if point != tt.point {
					return nil
				}
				e.p.set(nil)
				return tt.err
			})
			wait := e.looks(t)
			if !errors.Is(tt.err, discordtest.ErrUnknownBan) {
				if r := e.pending(t); r.started != tt.started || r.attempts != 1 || wait != time.Minute {
					t.Errorf("row %+v, next look in %v; want started %v, one failure, a minute", r, wait, tt.started)
				}
			}
			if tt.hand {
				e.rest.Unban(memberID)
			}
			e.clock.Advance(time.Minute)
			e.looks(t)
			e.wantState(t, tt.want)
		})
	}
}

// TestBackoff: failed looks come back after 1, 2, 4 … 60 minutes without end; the third in a row
// degrades health and writes one line to the mod log; one that works clears it all.
func TestBackoff(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	e.tempban(t, time.Hour)
	e.clock.Advance(time.Hour)
	down := true
	e.rest.FailWhere(discordtest.MethodDeleteBan, refusal(rest.JSONErrorCodeLackPermissionsToPerformAction),
		func(discordtest.Call) bool { return down })
	line := fmt.Sprintf("Unban failing: <@%d> (`%d`), case 1, missing permissions.", memberID, memberID)
	for i, minutes := range []int{1, 2, 4, 8, 16, 32, 60, 60, 60} {
		e.looks(t)
		r := e.pending(t)
		if want := e.clock.Now().Add(time.Duration(minutes) * time.Minute); !r.wakeAt.Equal(want) || r.attempts != i+1 {
			t.Errorf("failure %d: next look %v (%d failures), want %v", i+1, r.wakeAt, r.attempts, want)
		}
		wantHealth, wantLines := core.StateOK, []string{}
		if i+1 >= failingAfter {
			wantHealth, wantLines = core.StateDegraded, []string{line}
		}
		if h := e.mod.Health(t.Context()); h.Worst() != wantHealth || (healthtest.Problems(&h) == "1 temporary ban couldn't be ended. The mod log says why") != (wantHealth == core.StateDegraded) {
			t.Errorf("failure %d: health %+v", i+1, h)
		}
		if got := e.logLines(t); !slices.Equal(got, wantLines) {
			t.Errorf("failure %d: mod log %q, want %q", i+1, got, wantLines)
		}
		e.clock.Advance(time.Duration(minutes)*time.Minute - time.Second)
		calls := len(e.rest.Calls())
		e.looks(t)
		if len(e.rest.Calls()) != calls {
			t.Errorf("failure %d: looked again too early", i+1)
		}
		e.clock.Advance(time.Second)
	}
	down = false
	e.looks(t)
	e.wantState(t, "free done tempban:over/2 unban(expiry)")
	if h := e.mod.Health(t.Context()); h.Worst() != core.StateOK || healthtest.Figure(&h, "Temporary bans") != "0" {
		t.Errorf("health %+v", h)
	}
}

// TestFailuresBeforeEnd: a look that works again forgets the failures, and a failed one never puts
// the look at the end off.
func TestFailuresBeforeEnd(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	e.tempban(t, 10*time.Minute)
	down := true
	e.rest.FailWhere(discordtest.MethodGetBan, errors.New("connection reset"), func(discordtest.Call) bool { return down })
	e.mod.wake(t.Context(), memberID)
	for range 4 { // at 0, 1, 3 and 7 minutes; the next would be at 15
		e.clock.Advance(e.looks(t))
	}
	if r := e.pending(t); r.attempts != 3 && r.attempts != 4 {
		t.Errorf("row %+v", r)
	}
	for range 10 {
		if e.pending(t).wakeAt.Equal(testNow().Add(10 * time.Minute)) {
			break
		}
		e.clock.Advance(e.looks(t))
	}
	if r := e.pending(t); !r.wakeAt.Equal(testNow().Add(10*time.Minute)) || r.attempts != 4 {
		t.Errorf("row %+v, want the next look at the end", r)
	}
	down = false
	e.mod.wake(t.Context(), memberID)
	e.looks(t)
	if r := e.pending(t); r.attempts != 0 || !r.wakeAt.Equal(testNow().Add(10*time.Minute)) {
		t.Errorf("row %+v, want no failures and a look at the end", r)
	}
}

func TestRetryAt(t *testing.T) {
	t.Parallel()
	now := testNow()
	past, far := now.Add(-time.Hour), now.Add(1000*time.Hour)
	for _, tt := range []struct {
		failed int
		end    time.Time
		want   time.Duration
	}{
		{0, past, time.Minute},
		{1, past, 2 * time.Minute},
		{5, past, 32 * time.Minute},
		{6, past, time.Hour},
		{1 << 30, past, time.Hour},
		{3, far, 8 * time.Minute},
		{3, now.Add(5 * time.Minute), 5 * time.Minute},
		{0, now, time.Minute},
	} {
		if got := retryAt(now, tt.failed, tt.end).Sub(now); got != tt.want {
			t.Errorf("%d failures, end in %v: %v, want %v", tt.failed, tt.end.Sub(now), got, tt.want)
		}
	}
}

// TestStopDuringLook: a look the bot's stop cuts short isn't a failure.
func TestStopDuringLook(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	e.tempban(t, time.Hour)
	e.clock.Advance(time.Hour)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.rest.FailWhere(discordtest.MethodGetBan, context.Canceled, func(discordtest.Call) bool { cancel(); return true })
	if err := e.mod.unbanLoop(ctx); err != nil {
		t.Errorf("loop: %v", err)
	}
	if r := e.pending(t); r.attempts != 0 || r.started {
		t.Errorf("row %+v, want it as it was", r)
	}
}

// banEntry is an audit log entry about memberID.
func (e testEnv) banEntry(action discord.AuditLogEvent, by snowflake.ID) bot.Event {
	return discordtest.AuditLogEntry(e.client, discordtest.GuildID, discord.AuditLogEntry{ID: 1, ActionType: action, UserID: by, TargetID: ptr(memberID)})
}

// TestLostWake: an audit entry arriving during a look, after it read the ban, isn't lost to the
// look's own next time: the loop looks again at once and sees what changed.
func TestLostWake(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	e.tempban(t, time.Hour)
	e.mod.wake(t.Context(), memberID)
	e.p.set(func(point string) error {
		if point == after+"GetBan" {
			e.p.set(nil)
			e.rest.Unban(memberID)
			e.host.OnEvent(e.banEntry(discord.AuditLogEventMemberBanRemove, staffID))
		}
		return nil
	})
	if wait, err := e.mod.unbanStep(t.Context()); wait != 0 || err != nil {
		t.Fatalf("step: %v %v", wait, err)
	}
	if r := e.pending(t); r.wakeAt.After(e.clock.Now()) {
		t.Errorf("next look %v: the entry was lost", r.wakeAt)
	}
	e.looks(t)
	e.wantState(t, "free cancelled tempban:lifted/0")
}

// TestAuditWakes: bans and unbans in this server's audit log, whoever did them, have the user's row
// looked at at once; nothing else does.
func TestAuditWakes(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	e.tempban(t, time.Hour)
	end := testNow().Add(time.Hour)
	entry := func(guild snowflake.ID, action discord.AuditLogEvent, target *snowflake.ID) bot.Event {
		return discordtest.AuditLogEntry(e.client, guild, discord.AuditLogEntry{ID: 1, ActionType: action, UserID: staffID, TargetID: target})
	}
	for _, tt := range []struct {
		name string
		ev   bot.Event
		wake bool
	}{
		{"kick", entry(discordtest.GuildID, discord.AuditLogEventMemberKick, ptr(memberID)), false},
		{"no target", entry(discordtest.GuildID, discord.AuditLogEventMemberBanAdd, nil), false},
		{"another user", entry(discordtest.GuildID, discord.AuditLogEventMemberBanAdd, ptr(staffID)), false},
		{"unban", e.banEntry(discord.AuditLogEventMemberBanRemove, staffID), true},
		{"ban", e.banEntry(discord.AuditLogEventMemberBanAdd, discordtest.SelfID), true},
	} {
		select {
		case <-e.mod.woken:
		default:
		}
		e.host.OnEvent(tt.ev)
		if got := !e.pending(t).wakeAt.Equal(end); got != tt.wake || len(e.mod.woken) == 1 != tt.wake {
			t.Errorf("%s: woken %v (signal %d), want %v", tt.name, got, len(e.mod.woken), tt.wake)
		}
		e.looks(t)
	}
	e.wantState(t, "banned pending tempban:open")
}

// TestHandlersNeverCallDiscord is the seam test of ADR 0014 §2: every event the module subscribes
// to is handled without a REST call; the look it asks for is the loop's.
func TestHandlersNeverCallDiscord(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	e.tempban(t, time.Hour)
	evs := []bot.Event{
		e.banEntry(discord.AuditLogEventMemberBanAdd, staffID), e.banEntry(discord.AuditLogEventMemberBanRemove, staffID),
		e.banEntry(discord.AuditLogEventMemberKick, staffID),
	}
	subs := &core.Subscriptions{}
	e.mod.Listen(subs)
	subscribed, sent := map[reflect.Type]bool{}, map[reflect.Type]bool{}
	for _, sub := range subs.List() {
		subscribed[sub.Event] = true
	}
	for _, ev := range evs {
		sent[reflect.TypeOf(ev)] = true
	}
	if !reflect.DeepEqual(subscribed, sent) { // a new subscription fails here until this test sends it
		t.Fatalf("subscribed to %v, the test sends %v", subscribed, sent)
	}
	e.posts.Flush(t.Context())
	done := e.rest.Forbid(t)
	for _, ev := range evs {
		e.host.OnEvent(ev)
	}
	done()
}

// fixedLimit is a pending global rate limit.
type fixedLimit struct{ until time.Time }

func (l fixedLimit) Until() time.Time { return l.until }

// TestLoopWaits: for the bot's ID and for a global rate limit, at most a minute at a time.
func TestLoopWaits(t *testing.T) {
	t.Parallel()
	e := newBanEnvWith(t, envOpts{global: fixedLimit{testNow().Add(90 * time.Second)}})
	e.tempban(t, time.Minute)
	calls := len(e.rest.Calls())
	if wait := e.looks(t); wait != lookEvery {
		t.Errorf("waits %v for a limit of 90 s", wait)
	}
	e.clock.Advance(time.Minute)
	if wait := e.looks(t); wait != 30*time.Second || len(e.rest.Calls()) != calls {
		t.Errorf("waits %v, %d calls; want 30 s and none", wait, len(e.rest.Calls())-calls)
	}
	deps := e.deps
	deps.Self = noSelf{}
	if wait, err := New(deps).unbanStep(t.Context()); wait != identityWait || err != nil {
		t.Errorf("without its ID: %v %v", wait, err)
	}
	e.clock.Advance(30 * time.Second)
	e.looks(t)
	e.wantState(t, "free done tempban:over/2 unban(expiry)")
}

type noSelf struct{}

func (noSelf) ID() snowflake.ID { return 0 }

// TestLoop: the job itself: what fell due while the bot was down ends at start, and a signal wakes
// it from its sleep.
func TestLoop(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	e.tempban(t, time.Hour)
	e.clock.Advance(48 * time.Hour)
	e = e.restarted()
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- e.mod.Jobs()[0].Run(ctx) }()
	until := func(what, state string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for e.state(t) != state {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %q, want %q", what, e.state(t), state)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	until("after the downtime", "free done tempban:over/2 unban(expiry)")
	e.must(t, e.mod.PrepareTempban, Options{Duration: "1h"}, "Case 3: temporary ban, DM sent.")
	e.rest.Unban(memberID)
	if err := e.mod.onAudit(t.Context(), discordtest.AuditLogEntry(e.client, discordtest.GuildID, discord.AuditLogEntry{
		ActionType: discord.AuditLogEventMemberBanRemove, TargetID: ptr(memberID),
	})); err != nil {
		t.Fatal(err)
	}
	until("after a signal", "free done cancelled tempban:over/2 unban(expiry) tempban:lifted/0")
	cancel()
	if err := <-ended; err != nil {
		t.Errorf("job ended with %v", err)
	}
}

// TestManyEndTogether: bans ending at once are lifted one after another, those before their end
// left alone.
func TestManyEndTogether(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	const n = 30
	for i := range n + 1 {
		d := "1h"
		if i == n {
			d = "2h"
		}
		p, refusal, err := e.mod.PrepareTempban(t.Context(), staff(), Target{ID: snowflake.ID(1000 + i)}, Options{Duration: d})
		if err != nil || refused(refusal) {
			t.Fatal(refusal, err)
		}
		if out, _, err := p.Run(t.Context()); err != nil || out.Case != i+1 {
			t.Fatal(out, err)
		}
	}
	e.clock.Advance(time.Hour)
	for range n {
		if wait, err := e.mod.unbanStep(t.Context()); wait != 0 || err != nil {
			t.Fatal(wait, err)
		}
	}
	if wait := e.looks(t); wait != lookEvery {
		t.Errorf("sleeps %v", wait)
	}
	for i := range n + 1 {
		if _, banned := e.rest.Banned(snowflake.ID(1000 + i)); banned != (i == n) {
			t.Errorf("user %d banned: %v", i, banned)
		}
	}
}

// TestHealth: the temporary bans, those whose end keeps failing, a count that can't be read, and what
// keeps native cases from being opened.
func TestHealth(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	e.tempban(t, time.Hour)
	one := e.mod.Health(t.Context())
	e.rest.FailWhere(discordtest.MethodDeleteBan, refusal(rest.JSONErrorCodeLackPermissionsToPerformAction),
		func(discordtest.Call) bool { return true })
	for range failingAfter {
		e.clock.Advance(time.Hour)
		e.looks(t)
	}
	failing := e.mod.Health(t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	down := e.mod.Health(ctx)

	n := newNativeEnv(t, envOpts{})
	n.mod.native.failed.Store(failingAfter)
	unread := n.mod.Health(t.Context())
	n.client.Caches.AddRole(discord.Role{
		ID: botRole, GuildID: discordtest.GuildID, Position: 10, Permissions: botPermissions &^ discord.PermissionViewAuditLog,
	})
	blind := n.mod.Health(t.Context())
	n.set.off.Store(true)
	off := n.mod.Health(t.Context())
	n.set.off.Store(false)
	if _, err := n.pool.Exec(t.Context(), `WITH a AS (
			INSERT INTO mod_channel_actions (guild_id, channel_id, action, moderator_id, source, state)
			VALUES ($1, $2, 'unlock', $3, 'bot', 'running') RETURNING id)
		INSERT INTO mod_channel_locks (guild_id, channel_id, state, action_id, attempts, last_error, next_try_at)
		SELECT $1, $2, 'lifting', id, $4, 'permissions', now() FROM a`,
		discordtest.GuildID, general, staffID, failingAfter); err != nil {
		t.Fatal(err)
	}
	locked := n.mod.Health(t.Context())
	// Not dropped: that locks the actions too, and would deadlock with the lock work reading both.
	if _, err := n.pool.Exec(t.Context(), `ALTER TABLE mod_channel_locks RENAME TO gone`); err != nil {
		t.Fatal(err)
	}
	healthtest.Golden(t, []healthtest.Case{
		{Name: "one ban", Health: one},
		{Name: "its end fails", Health: failing},
		{Name: "database down", Health: down},
		{Name: "audit log not read", Health: unread},
		{Name: "without View Audit Log", Health: blind},
		{Name: "without it, native cases off", Health: off},
		{Name: "without it, and an unlock fails", Health: locked},
		{Name: "without it, and the locks not counted", Health: n.mod.Health(t.Context())},
	})
}
