package levels

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// annSettings are enabled() announcing in mode, every award exactly 100 XP (level 1
// from nothing), announce_channel chanB.
func annSettings(mode AnnounceMode) Settings {
	s := enabled()
	s.Announce, s.AnnounceChannel = mode, chanB
	s.XPMin, s.XPMax = 100, 100
	return s
}

// annEnv runs a harness's jobs inside a synctest bubble.
type annEnv struct {
	*harness
	stop func()
}

func newAnnEnv(t *testing.T, s Settings) *annEnv {
	t.Helper()
	return newAnnEnvIn(t, s, i18ntest.Catalog(t).Printer())
}

func newAnnEnvIn(t *testing.T, s Settings, p *i18n.Printer) *annEnv {
	t.Helper()
	h := newHarnessIn(t, s, time.Now, maxHeld, p)
	e := &annEnv{harness: h, stop: startJobs(t, h.m)}
	synctest.Wait() // the first flush, at once: nothing held
	return e
}

// flush waits for the next flush and the sends it queued.
func (e *annEnv) flush() {
	time.Sleep(flushEvery)
	synctest.Wait()
}

// sent is the announcements sent: their channel and lines.
func (e *annEnv) sent() []sentAnn {
	created := e.rest.Created()
	out := make([]sentAnn, 0, len(created))
	for _, c := range created {
		out = append(out, sentAnn{ch: c.ChannelID, lines: strings.Split(c.Message.Content, "\n"), mc: c.Message})
	}
	return out
}

type sentAnn struct {
	ch    snowflake.ID
	lines []string
	mc    *discord.MessageCreate
}

func line(user snowflake.ID, level int) string {
	return fmt.Sprintf("<@%d> reached level %d!", user, level)
}

func (e *annEnv) counts() (announced, dropped, would int64) {
	return e.m.announced.Load(), e.m.announceDropped.Load(), e.m.wouldAnnounce.Load()
}

// TestAnnounceOff: with announce off a level-up sends and counts nothing, and health shows no
// announcement fields.
func TestAnnounceOff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newAnnEnv(t, annSettings(AnnounceOff))
		defer e.stop()
		e.say(t, member1, chanA)
		e.flush()
		if _, xp, _ := e.db.state(); xp[member1] != 100 {
			t.Fatalf("stored XP = %d, want 100 (level 1)", xp[member1])
		}
		if s := e.sent(); len(s) != 0 {
			t.Errorf("sent %+v, want nothing", s)
		}
		if a, d, w := e.counts(); a+d+w != 0 {
			t.Errorf("counts %d, %d, %d; want none", a, d, w)
		}
		if h := e.m.Health(t.Context()); strings.Contains(healthtest.Text(&h), "Announce") {
			t.Errorf("health while off names announcements:\n%s", healthtest.Text(&h))
		}
	})
}

// TestAnnounceChannelUnused: a stored channel that is gone is a problem only while levels are
// announced there.
func TestAnnounceChannelUnused(t *testing.T) {
	t.Parallel()
	for mode, want := range map[AnnounceMode]bool{AnnounceOff: false, AnnounceHere: false, AnnounceChannel: true} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := annSettings(mode)
				s.AnnounceChannel = 999
				e := newAnnEnv(t, s)
				defer e.stop()
				if h := e.m.Health(t.Context()); strings.Contains(healthtest.Text(&h), "levels/announce_channel") != want {
					t.Errorf("health names the missing channel: %t, want %t:\n%s", !want, want, healthtest.Text(&h))
				}
			})
		})
	}
}

// TestAnnounceHere: here mode posts in the channel of the member's last award, a thread included,
// one message per channel.
func TestAnnounceHere(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newAnnEnv(t, annSettings(AnnounceHere))
		defer e.stop()
		e.say(t, member1, chanA)
		e.say(t, member2, threadB)
		e.flush()
		got := e.sent()
		slices.SortFunc(got, func(a, b sentAnn) int { return int(a.ch - b.ch) })
		if len(got) != 2 || got[0].ch != chanA || got[1].ch != threadB ||
			!slices.Equal(got[0].lines, []string{line(member1, 1)}) || !slices.Equal(got[1].lines, []string{line(member2, 1)}) {
			t.Fatalf("sent %+v, want member 1 in chanA and member 2 in the thread", got)
		}
		if a, d, _ := e.counts(); a != 2 || d != 0 {
			t.Errorf("announced %d, dropped %d; want 2, 0", a, d)
		}
	})
}

// TestAnnounceChannel: channel mode posts every level-up in announce_channel, whatever channel
// the award came from, as one message.
func TestAnnounceChannel(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newAnnEnv(t, annSettings(AnnounceChannel))
		defer e.stop()
		e.say(t, member1, chanA)
		e.say(t, member2, threadB)
		e.flush()
		got := e.sent()
		if len(got) != 1 || got[0].ch != chanB || !slices.Equal(got[0].lines, []string{line(member1, 1), line(member2, 1)}) {
			t.Fatalf("sent %+v, want both in chanB in one message", got)
		}
	})
}

// TestAnnounceTwoLevelsOnce: a member crossing two levels in one flush is announced once, at the
// level reached; one whose award crosses nothing isn't announced.
func TestAnnounceTwoLevelsOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := annSettings(AnnounceHere)
		s.XPMin, s.XPMax = 1000, 1000
		e := newAnnEnv(t, s)
		defer e.stop()
		e.db.setXP(member1, 90)       // level 0 → 1090: level 4
		e.db.setXP(member2, Cum(5)+5) // level 5 → 2155: level 6
		e.db.setXP(member3, Cum(10))
		e.say(t, member1, chanA)
		e.say(t, member2, chanA)
		e.flush()
		got := e.sent()
		if len(got) != 1 || !slices.Equal(got[0].lines, []string{line(member1, 4), line(member2, 6)}) {
			t.Fatalf("sent %+v, want member 1 at level 4 and member 2 at 6, once each", got)
		}
		// 1000 XP within level 10's 1,100 crosses nothing.
		time.Sleep(s.Cooldown)
		e.say(t, member3, chanB)
		e.flush()
		if n := len(e.sent()); n != 1 {
			t.Errorf("%d messages after a member crossing no level, want still 1", n)
		}
	})
}

// TestAnnounceTenLines: several members leveling up in one channel are one message of at most
// 10 lines; the rest are dropped and counted.
func TestAnnounceTenLines(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newAnnEnv(t, annSettings(AnnounceHere))
		defer e.stop()
		users := make([]snowflake.ID, 12)
		for i := range users {
			users[i] = member1 + snowflake.ID(i)
			e.say(t, users[i], chanA)
		}
		e.flush()
		got := e.sent()
		if len(got) != 1 || len(got[0].lines) != announceLines {
			t.Fatalf("sent %+v, want one message of 10 lines", got)
		}
		for i, l := range got[0].lines {
			if l != line(users[i], 1) {
				t.Errorf("line %d = %q, want %q", i, l, line(users[i], 1))
			}
		}
		if a, d, _ := e.counts(); a != 10 || d != 2 {
			t.Errorf("announced %d, dropped %d; want 10, 2", a, d)
		}
		if got := slices.Clone(got[0].mc.AllowedMentions.Users); !slices.Equal(got, users[:10]) {
			t.Errorf("allowed users %v, want the 10 announced", got)
		}
	})
}

// TestAnnounceChannelLimit: one message per channel per 10 s: a second batch of level-ups for a
// channel within it is dropped and counted; another channel, or the same after 10 s, is sent.
func TestAnnounceChannelLimit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newAnnEnv(t, annSettings(AnnounceHere))
		defer e.stop()
		ctx := t.Context()
		e.m.announce(ctx, []levelUp{{user: member1, ch: chanA, level: 1}})
		time.Sleep(announceEvery - time.Millisecond)
		e.m.announce(ctx, []levelUp{{user: member2, ch: chanA, level: 1}, {user: member3, ch: chanB, level: 2}})
		synctest.Wait()
		if a, d, _ := e.counts(); a != 2 || d != 1 {
			t.Errorf("announced %d, dropped %d; want 2, 1 (member 2 over chanA's limit)", a, d)
		}
		time.Sleep(time.Millisecond)
		e.m.announce(ctx, []levelUp{{user: member2, ch: chanA, level: 1}})
		synctest.Wait()
		if a, _, _ := e.counts(); a != 3 {
			t.Errorf("announced %d after 10 s, want 3", a)
		}
		if h := e.m.Health(ctx); healthtest.Figure(&h, "Announced") != "3" || healthtest.Figure(&h, "Announcements dropped") != "1" {
			t.Errorf("health %s, want Announced 3, Announcements dropped 1", healthtest.Text(&h))
		}
	})
}

// TestAnnounceLimitsBound: the channel limit holds at most maxLimited channels, the expired ones
// evicted first, else the oldest; the paused channels the same.
func TestAnnounceLimitsBound(t *testing.T) {
	t.Parallel()
	l := newAnnounceLimits()
	t0 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for i := range maxLimited {
		if !l.allow(snowflake.ID(i+1), t0.Add(time.Duration(i)*time.Millisecond)) {
			t.Fatalf("channel %d refused", i+1)
		}
	}
	if !l.allow(snowflake.ID(maxLimited+1), t0.Add(time.Second)) || len(l.last) != maxLimited {
		t.Fatalf("a new channel at the bound: %d held, want %d", len(l.last), maxLimited)
	}
	if _, ok := l.last[1]; ok {
		t.Error("the oldest channel kept at the bound")
	}
	// 10.5 s on, the channels counted in the first 500 ms have expired: 499 left of the first
	// ones (channel 1 went), the one at 1 s and the new one.
	if !l.allow(snowflake.ID(maxLimited+2), t0.Add(announceEvery+500*time.Millisecond)) || len(l.last) != 501 {
		t.Errorf("after the window, %d held, want the 501 not expired", len(l.last))
	}
	for i := range maxPaused + 1 {
		l.pause(snowflake.ID(i+1), t0.Add(time.Duration(i)*time.Millisecond))
	}
	if len(l.paused) != maxPaused || l.isPaused(1, t0.Add(time.Second)) || !l.isPaused(2, t0.Add(time.Second)) {
		t.Errorf("%d paused, channel 1 paused %v; want %d, the soonest ending evicted", len(l.paused),
			l.isPaused(1, t0.Add(time.Second)), maxPaused)
	}
}

// TestAnnounceMentions: the message pings only the announced members: no parse, no roles, no
// replied user, so @everyone or a role in a translation can't ping.
func TestAnnounceMentions(t *testing.T) {
	t.Parallel()
	ups := []levelUp{{user: member1, level: 3}, {user: member2, level: 12}}
	text := func(core.Msg) string { return "@everyone <@&1215000000000000020>" }
	mc := announcement(text, AnnounceAll, ups)
	am := mc.AllowedMentions
	if am == nil || !slices.Equal(am.Users, []snowflake.ID{member1, member2}) || len(am.Roles) != 0 || len(am.Parse) != 0 ||
		am.RepliedUser {
		t.Fatalf("allowed mentions %+v, want the two members only", am)
	}
	b, err := json.Marshal(mc)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		AllowedMentions struct {
			Parse []string `json:"parse"`
			Users []string `json:"users"`
			Roles []string `json:"roles"`
		} `json:"allowed_mentions"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatal(err)
	}
	if w := wire.AllowedMentions; len(w.Parse) != 0 || len(w.Roles) != 0 ||
		!slices.Equal(w.Users, []string{member1.String(), member2.String()}) {
		t.Errorf("wire allowed_mentions %+v (%s), want users only", w, b)
	}
}

// TestAnnounceLocale: the message renders in the server's locale: English, and en-XA with no
// English left but the mention.
func TestAnnounceLocale(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		p    *i18n.Printer
	}{{"en", i18ntest.Catalog(t).Printer()}, {"en-XA", i18ntest.Pseudo(t)}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newAnnEnvIn(t, annSettings(AnnounceHere), tt.p)
				defer e.stop()
				e.db.setXP(member1, Cum(13)-50) // level 12; the award reaches 13
				e.say(t, member1, chanA)
				e.flush()
				got := e.sent()
				if len(got) != 1 || len(got[0].lines) != 1 {
					t.Fatalf("sent %+v, want one line", got)
				}
				text := got[0].lines[0]
				mention := discord.UserMention(member1)
				if !strings.Contains(text, mention) || !strings.Contains(text, "13") {
					t.Errorf("line %q, want the mention and level 13", text)
				}
				if tt.name == "en" {
					if text != line(member1, 13) {
						t.Errorf("line %q, want %q", text, line(member1, 13))
					}
					return
				}
				i18ntest.NoEnglish(t, text)
			})
		})
	}
}

// TestAnnounceModuleShadow: in module Shadow (ADR 0020 §1) an announcement is logged and counted
// as would, never sent, health naming no silent switch (the host shows the mode).
func TestAnnounceModuleShadow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarnessIn(t, annSettings(AnnounceHere), time.Now, maxHeld, i18ntest.Catalog(t).Printer())
		h.m.EnterShadow()
		e := &annEnv{harness: h, stop: startJobs(t, h.m)}
		synctest.Wait()
		defer e.stop()
		done := e.rest.Forbid(t)
		e.say(t, member1, chanA)
		e.flush()
		done()
		if a, d, w := e.counts(); a != 0 || d != 0 || w != 1 {
			t.Errorf("counts %d, %d, %d; want 0, 0, 1 would", a, d, w)
		}
		if n := len(e.logs.At(slog.LevelInfo, "would announce")); n != 1 {
			t.Errorf("%d would announce logs, want 1", n)
		}
		if got := e.would.Take(); len(got) != 1 || got[0].Kind != shadowlog.KindLevelUp || got[0].Channel != chanA ||
			!slices.Equal(got[0].Users, []snowflake.ID{member1}) || len(got[0].Detail.Levels) != 1 || got[0].Detail.Levels[0] < 1 {
			t.Errorf("shadow log %+v", got)
		}
		if hl := e.m.Health(t.Context()); len(hl.Silent) != 0 || healthtest.Figure(&hl, "Would announce") != "1" {
			t.Errorf("health %+v, want Would announce 1 and nothing silent", hl)
		}
	})
}

// TestAnnounceOnlyEarned: only XP the flush adds announces. XP another writer set (/xp, the
// import, and resync which writes no XP at all) never does: a member whose stored XP jumped by
// thousands and then earns an award within their level is not announced. Level-ups the last
// flush in Drain finds are not announced, nor those of a kept batch that had landed.
func TestAnnounceOnlyEarned(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newAnnEnv(t, annSettings(AnnounceHere))
		e.say(t, member1, chanA)
		e.db.setXP(member1, Cum(10)) // /xp set mid-batch: level 10, its award inside level 10
		e.flush()
		// A batch whose commit landed but reported an error: kept, then found landed.
		e.db.fail(faultCommit)
		e.say(t, member2, chanA)
		e.flush()
		e.flush()
		_, xp, landed := e.db.state()
		if xp[member2] != 100 || len(landed) != 2 {
			t.Fatalf("member 2 at %d, landed %v; want 100 XP and both batches landed once", xp[member2], landed)
		}
		// Drain's own level-up.
		e.say(t, member3, chanA)
		e.stop()
		if err := e.m.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, xp, _ = e.db.state(); xp[member3] != 100 {
			t.Fatalf("member 3 at %d after Drain, want 100", xp[member3])
		}
		if got := e.sent(); len(got) != 0 {
			t.Errorf("sent %+v, want nothing", got)
		}
		if a, d, w := e.counts(); a+d+w != 0 {
			t.Errorf("counts %d, %d, %d; want none", a, d, w)
		}
	})
}

// TestAnnounceSettleWrites: a kept batch the next run writes (its commit never landed) announces
// its level-ups then.
func TestAnnounceSettleWrites(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newAnnEnv(t, annSettings(AnnounceHere))
		defer e.stop()
		e.db.fail(faultBefore)
		e.say(t, member1, chanA)
		e.flush()
		if len(e.sent()) != 0 {
			t.Fatal("announced a batch that failed")
		}
		e.flush()
		if got := e.sent(); len(got) != 1 || !slices.Equal(got[0].lines, []string{line(member1, 1)}) {
			t.Errorf("sent %+v, want member 1 once the batch is written", got)
		}
	})
}

// TestAnnounceChannelMissing: in channel mode a channel the cache lacks sends nothing, counts the
// drop and degrades health; so does one Discord answers Unknown Channel, until a send there
// succeeds.
func TestAnnounceChannelMissing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := annSettings(AnnounceChannel)
		s.AnnounceChannel = uncached
		e := newAnnEnv(t, s)
		defer e.stop()
		ctx := t.Context()
		if h := e.m.Health(ctx); h.Worst() != core.StateDegraded || healthtest.Problems(&h) != "Announcement channel deleted. Choose another" {
			t.Errorf("health %+v, want Degraded, Announcement channel missing", h)
		}
		e.say(t, member1, chanA)
		e.flush()
		if got := e.sent(); len(got) != 0 {
			t.Fatalf("sent %+v to an uncached channel", got)
		}
		if _, d, _ := e.counts(); d != 1 {
			t.Errorf("dropped %d, want 1", d)
		}
		e.set.Change(func(s *Settings) { s.AnnounceChannel = chanB })
		if h := e.m.Health(ctx); h.Worst() != core.StateOK {
			t.Errorf("health %+v with a cached channel, want OK", h)
		}
		var sends atomic.Int32
		e.rest.FailWhere(discordtest.MethodCreateMessage, discordtest.RESTError(http.StatusNotFound, rest.JSONErrorCodeUnknownChannel),
			func(discordtest.Call) bool { return sends.Add(1) == 1 })
		e.say(t, member2, chanA)
		e.flush()
		if h := e.m.Health(ctx); h.Worst() != core.StateDegraded || healthtest.Problems(&h) != "Announcement channel deleted. Choose another" {
			t.Errorf("health %+v after Unknown Channel, want Degraded, Announcement channel missing", h)
		}
		if n := len(e.logs.At(slog.LevelWarn, "announcement channel unknown")); n != 1 {
			t.Errorf("%d warnings, want 1", n)
		}
		e.say(t, member3, chanA)
		e.flush()
		if a, d, _ := e.counts(); a != 1 || d != 2 {
			t.Errorf("announced %d, dropped %d; want 1, 2", a, d)
		}
		if h := e.m.Health(ctx); h.Worst() != core.StateOK {
			t.Errorf("health %+v after a send succeeded, want OK", h)
		}
	})
}

// TestAnnouncePermissionsPause: a send refused for permissions pauses that channel for an hour,
// shown in health; level-ups there meanwhile are dropped without a call; other channels go on.
func TestAnnouncePermissionsPause(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newAnnEnv(t, annSettings(AnnounceHere))
		defer e.stop()
		ctx := t.Context()
		var refuse atomic.Bool
		refuse.Store(true)
		e.rest.FailWhere(discordtest.MethodCreateMessage, discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction),
			func(c discordtest.Call) bool { return refuse.Load() && c.ChannelID == chanA })
		e.say(t, member1, chanA)
		e.flush()
		want := "channel " + chanA.String() + ": Missing permissions"
		if h := e.m.Health(ctx); h.Worst() != core.StateDegraded || healthtest.Problems(&h) != want {
			t.Errorf("health %+v, want Degraded, %s", h, want)
		}
		if n := len(e.logs.At(slog.LevelWarn, "announcements paused: missing permissions")); n != 1 {
			t.Errorf("%d warnings, want 1", n)
		}
		refuse.Store(false)
		time.Sleep(time.Minute)
		e.say(t, member2, chanA)
		e.say(t, member3, chanB)
		e.flush()
		calls := e.rest.Created()
		if len(calls) != 2 || calls[1].ChannelID != chanB {
			t.Fatalf("calls %+v, want the refused one and chanB's", calls)
		}
		if a, d, _ := e.counts(); a != 1 || d != 2 {
			t.Errorf("announced %d, dropped %d; want 1, 2", a, d)
		}
		time.Sleep(pauseFor)
		if h := e.m.Health(ctx); h.Worst() != core.StateOK {
			t.Errorf("health %+v after the pause, want OK", h)
		}
		e.m.announce(ctx, []levelUp{{user: member2, ch: chanA, level: 2}})
		synctest.Wait()
		if a, _, _ := e.counts(); a != 2 {
			t.Errorf("announced %d after the pause, want 2", a)
		}
	})
}

// TestAnnounceMaxAge: an announcement held over a minute (a global rate limit) expires: never
// sent, counted as dropped.
func TestAnnounceMaxAge(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newAnnEnv(t, annSettings(AnnounceHere))
		defer e.stop()
		e.global.set(time.Now().Add(announceMaxAge + flushEvery + time.Second))
		e.say(t, member1, chanA)
		e.flush()
		if st := e.m.queue.Stats(); st.Bytes == 0 {
			t.Fatalf("queue %+v, want the announcement waiting", st)
		}
		time.Sleep(announceMaxAge + 2*time.Second)
		synctest.Wait()
		if got := e.sent(); len(got) != 0 {
			t.Fatalf("sent %+v, want the late announcement expired", got)
		}
		if a, d, _ := e.counts(); a != 0 || d != 1 || e.m.queue.Stats().Expired != 1 {
			t.Errorf("announced %d, dropped %d, expired %d; want 0, 1, 1", a, d, e.m.queue.Stats().Expired)
		}
	})
}

// TestLevelUps: the batch's own delta decides: a member whose XP before the batch (stored less the
// delta) is at a lower level is announced at the new one; at the cap the XP before is a lower
// bound that crosses nothing; rows the statement didn't return are skipped.
func TestLevelUps(t *testing.T) {
	t.Parallel()
	rows := []row{
		{user: 1, ch: chanA, xp: 20},   // 90 → 110: level 1
		{user: 2, ch: chanA, xp: 20},   // 110 → 130: none
		{user: 3, ch: chanB, xp: 1000}, // 90 → 1090: level 4
		{user: 4, ch: chanA},           // messages only
		{user: 5, ch: chanA, xp: 25},   // at the cap
		{user: 6, ch: chanA, xp: 20},   // not returned
	}
	got := []stored{{5, MaxXP}, {3, 1090}, {4, 300}, {2, 130}, {1, 110}}
	want := []levelUp{{user: 1, ch: chanA, level: 1}, {user: 3, ch: chanB, level: 4}}
	if ups := levelUps(rows, got); !slices.Equal(ups, want) {
		t.Errorf("levelUps = %+v, want %+v", ups, want)
	}
}

// TestAnnounceRecoveredOnce: a run that writes a failed batch and then the buffer's announces
// once (channel mode: a second message would be over announce_channel's limit), each member once
// at the higher level; when the buffer's write fails, the settled batch's level-ups still go.
func TestAnnounceRecoveredOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := annSettings(AnnounceChannel)
		s.Cooldown, s.XPMin, s.XPMax = minCooldown, 200, 200 // 200: level 1, 400: level 2
		e := newAnnEnv(t, s)
		defer e.stop()
		e.db.fail(faultBefore)
		e.say(t, member1, chanA)
		e.say(t, member2, chanA)
		e.flush() // kept
		e.say(t, member1, threadB)
		e.say(t, member3, chanA)
		e.flush()
		want := []string{line(member1, 2), line(member2, 1), line(member3, 1)}
		if got := e.sent(); len(got) != 1 || got[0].ch != chanB || !slices.Equal(got[0].lines, want) {
			t.Fatalf("sent %+v, want one message in chanB: %q", got, want)
		}
		if a, d, _ := e.counts(); a != 3 || d != 0 {
			t.Errorf("announced %d, dropped %d; want 3, 0", a, d)
		}

		e.flush() // past chanB's limit
		e.db.fail(faultBefore)
		e.say(t, member4, chanA)
		e.flush() // kept
		e.db.fail(faultNone, faultBefore)
		e.say(t, member5, chanA)
		e.flush() // the kept batch written, the buffer's failed
		if got := e.sent(); len(got) != 2 || !slices.Equal(got[1].lines, []string{line(member4, 1)}) {
			t.Fatalf("sent %+v, want member 4 announced though the buffer's write failed", got)
		}
		e.flush() // the buffer's kept batch written
		if got := e.sent(); len(got) != 3 || !slices.Equal(got[2].lines, []string{line(member5, 1)}) {
			t.Errorf("sent %+v, want member 5 announced once its batch is written", got)
		}
	})
}

// TestAnnounceLandedOnce: a batch whose commit landed but reported an error is never announced,
// not by the run that finds it landed, nor by any after; the batch that run writes is announced
// once.
func TestAnnounceLandedOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newAnnEnv(t, annSettings(AnnounceHere))
		defer e.stop()
		e.db.fail(faultNone, faultCommit) // the seq loads, then batch 1 lands and errors
		e.say(t, member1, chanA)
		e.flush()
		e.say(t, member2, chanB)
		e.flush()
		e.flush()
		e.flush()
		if _, _, landed := e.db.state(); !slices.Equal(landed, []int64{1, 2}) {
			t.Fatalf("landed %v, want batches 1 and 2 once each", landed)
		}
		if got := e.sent(); len(got) != 1 || got[0].ch != chanB || !slices.Equal(got[0].lines, []string{line(member2, 1)}) {
			t.Fatalf("sent %+v, want member 2 alone, once", got)
		}
		if a, d, _ := e.counts(); a != 1 || d != 0 {
			t.Errorf("announced %d, dropped %d; want 1, 0", a, d)
		}
	})
}

// TestAnnounceQueuedRecheck: an announcement waiting on the queue is dropped and counted when,
// before it is sent, announcements are turned off, the mode changes or announce_channel changes; one whose
// destination still holds is sent.
func TestAnnounceQueuedRecheck(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		mode   AnnounceMode
		change func(s *Settings)
		sent   bool
	}{
		{name: "unchanged", mode: AnnounceChannel, change: func(*Settings) {}, sent: true},
		{name: "here to channel", mode: AnnounceHere, change: func(s *Settings) { s.Announce = AnnounceChannel }},
		{name: "channel to here", mode: AnnounceChannel, change: func(s *Settings) { s.Announce = AnnounceHere }},
		{name: "channel moved", mode: AnnounceChannel, change: func(s *Settings) { s.AnnounceChannel = chanA }},
		{name: "off", mode: AnnounceChannel, change: func(s *Settings) { s.Announce = AnnounceOff }},
		{name: "every level to new roles", mode: AnnounceChannel, change: func(s *Settings) { s.AnnounceLevels = AnnounceRoles }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newAnnEnv(t, annSettings(tt.mode))
				defer e.stop()
				e.global.set(time.Now().Add(flushEvery + 5*time.Second))
				e.say(t, member1, threadB)
				e.flush()
				if st := e.m.queue.Stats(); st.Bytes == 0 {
					t.Fatalf("queue %+v, want the announcement waiting", st)
				}
				e.set.Change(tt.change)
				time.Sleep(10 * time.Second)
				synctest.Wait()
				a, d, _ := e.counts()
				if got := e.sent(); (len(got) == 1) != tt.sent || a+d != 1 || (a == 1) != tt.sent {
					t.Errorf("sent %+v, announced %d, dropped %d; want sent %v, counted once", got, a, d, tt.sent)
				}
			})
		})
	}
}

// TestMergeUps: both batches' level-ups in user order, a member in both once at the higher level
// in the later batch's channel.
func TestMergeUps(t *testing.T) {
	t.Parallel()
	earlier := []levelUp{{user: 1, ch: chanA, level: 3}, {user: 2, ch: chanA, level: 5}, {user: 4, ch: chanA, level: 1}}
	later := []levelUp{{user: 2, ch: chanB, level: 4}, {user: 3, ch: chanB, level: 2}, {user: 4, ch: threadB, level: 2}}
	want := []levelUp{
		{user: 1, ch: chanA, level: 3},
		{user: 2, ch: chanB, level: 5},
		{user: 3, ch: chanB, level: 2},
		{user: 4, ch: threadB, level: 2},
	}
	if got := mergeUps(earlier, later); !slices.Equal(got, want) {
		t.Errorf("mergeUps = %+v, want %+v", got, want)
	}
	// A reward outlives a merge with an up without one, and the later one wins.
	for _, tt := range []struct{ earlier, later, want snowflake.ID }{{rLow, 0, rLow}, {0, rMid, rMid}, {rLow, rMid, rMid}} {
		got := mergeUps([]levelUp{{user: 1, level: 5, reward: reward{role: tt.earlier}}}, []levelUp{{user: 1, level: 11, reward: reward{role: tt.later}}})
		if len(got) != 1 || got[0].reward.role != tt.want {
			t.Errorf("roles %d and %d merged: %+v, want %d", tt.earlier, tt.later, got, tt.want)
		}
	}
	if got := mergeUps(nil, later); !slices.Equal(got, later) {
		t.Errorf("mergeUps(nil, later) = %+v", got)
	}
	if got := mergeUps(earlier, nil); !slices.Equal(got, earlier) {
		t.Errorf("mergeUps(earlier, nil) = %+v", got)
	}
}
