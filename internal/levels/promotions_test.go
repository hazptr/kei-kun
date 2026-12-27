package levels

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// promotionSettings are roleSettings announcing the levels with a reward, where members chat.
func promotionSettings() Settings {
	s := roleSettings()
	s.Announce, s.AnnounceLevels = AnnounceHere, AnnounceRoles
	return s
}

// roleLine is the announcement of user reaching level and getting role.
func roleLine(user snowflake.ID, level int, role snowflake.ID) string {
	return fmt.Sprintf("<@%d> reached level %d: <@&%d>", user, level, role)
}

// newPromotionEnv is an annEnv with the rewards and roles of cacheRoles.
func newPromotionEnv(t *testing.T, s Settings, p *i18n.Printer, shadow bool) *annEnv {
	t.Helper()
	h := newRoleHarnessIn(t, s, p)
	if shadow {
		h.m.EnterShadow()
	}
	e := &annEnv{harness: h, stop: startJobs(t, h.m)}
	synctest.Wait()
	return e
}

// raise takes user from the start of level from to the start of level to with one message in ch, not
// flushed yet.
func (e *annEnv) raise(t *testing.T, user, ch snowflake.ID, from, to int) {
	t.Helper()
	e.db.setXP(user, Cum(from))
	xp := int(Cum(to) - Cum(from))
	e.set.Change(func(s *Settings) { s.XPMin, s.XPMax = xp, xp })
	e.say(t, user, ch)
}

// lines are the announcements' lines, in the order sent.
func (e *annEnv) lines() []string {
	out := []string{}
	for _, s := range e.sent() {
		out = append(out, s.lines...)
	}
	return out
}

// TestPromotions: with announce_levels roles a level-up is announced when it passes a reward the
// bot can give: once, at the level reached, naming the highest one's role, whether or not the member holds it.
func TestPromotions(t *testing.T) {
	t.Parallel()
	replace := func(s *Settings) { s.RewardMode = RewardReplace }
	for _, tt := range []struct {
		name     string
		from, to int
		held     []snowflake.ID
		rewards  []reward // instead of cacheRoles'
		edit     func(s *Settings)
		change   func(e *annEnv)
		want     string // the line; "" for none
	}{
		{name: "a level between", from: 6, to: 7},
		{name: "from a reward's level", from: 5, to: 6},
		{name: "onto a reward's level", from: 9, to: 10, want: roleLine(member1, 10, rMid)},
		{name: "two roles on the level: the higher", from: 4, to: 5, want: roleLine(member1, 5, rLow2)},
		{name: "past a reward", from: 9, to: 12, want: roleLine(member1, 12, rMid)},
		{name: "past several", from: 2, to: 25, want: roleLine(member1, 25, rTop)},
		{name: "past several, replace", from: 2, to: 25, edit: replace, want: roleLine(member1, 25, rTop)},
		{name: "every level", from: 9, to: 10, edit: func(s *Settings) { s.AnnounceLevels = AnnounceAll }, want: line(member1, 10)},
		{name: "every level, a level between", from: 6, to: 7, edit: func(s *Settings) { s.AnnounceLevels = AnnounceAll }, want: line(member1, 7)},
		{name: "off", from: 9, to: 10, edit: func(s *Settings) { s.Announce = AnnounceOff }},

		{name: "role changes off", from: 9, to: 10, edit: func(s *Settings) { s.RewardRoles = false }},
		{name: "no rewards", from: 9, to: 10, rewards: []reward{}},
		{name: "role deleted", from: 9, to: 10, rewards: []reward{{rGone, 10}}},
		{name: "role above the bot", from: 9, to: 10, rewards: []reward{{rHigh, 10}}},
		{name: "role managed", from: 9, to: 10, rewards: []reward{{rManaged, 10}}},
		{name: "the highest deleted", from: 2, to: 12, rewards: []reward{{rLow, 5}, {rGone, 10}}, want: roleLine(member1, 12, rLow)},
		{name: "the highest deleted, replace", from: 2, to: 12, rewards: []reward{{rLow, 5}, {rGone, 10}}, edit: replace, want: roleLine(member1, 12, rLow)},
		{name: "only the deleted one passed", from: 6, to: 12, rewards: []reward{{rLow, 5}, {rGone, 10}}},
		{name: "only the deleted one passed, replace", from: 6, to: 12, rewards: []reward{{rLow, 5}, {rGone, 10}}, edit: replace},

		{name: "held by hand", from: 9, to: 10, held: []snowflake.ID{rMid}, want: roleLine(member1, 10, rMid)},
		{name: "held by hand, replace", from: 4, to: 10, held: []snowflake.ID{rMid}, edit: replace, want: roleLine(member1, 10, rMid)},

		{name: "not cached", from: 9, to: 10, want: roleLine(member1, 10, rMid), change: func(e *annEnv) {
			e.client.Caches.RemoveMember(discordtest.GuildID, member1)
		}},
		{name: "bot without Manage Roles", from: 9, to: 10, change: func(e *annEnv) {
			e.client.Caches.AddRole(discord.Role{ID: botRole, GuildID: discordtest.GuildID, Position: 10})
		}},
		{name: "rewards not read", from: 9, to: 10, change: func(e *annEnv) {
			e.roles.mu.Lock()
			e.roles.err = errDown
			e.roles.mu.Unlock()
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := promotionSettings()
				if tt.edit != nil {
					tt.edit(&s)
				}
				e := newPromotionEnv(t, s, i18ntest.Catalog(t).Printer(), false)
				defer e.stop()
				if tt.rewards != nil {
					e.db.setRewards(tt.rewards...)
				}
				e.cacheMember(member1, tt.held...)
				if tt.change != nil {
					tt.change(e)
				}
				e.raise(t, member1, chanA, tt.from, tt.to)
				e.flush()
				want := []string{}
				if tt.want != "" {
					want = append(want, tt.want)
				}
				if got := e.lines(); !slices.Equal(got, want) {
					t.Errorf("sent %q, want %q", got, want)
				}
				if a, d, _ := e.counts(); a != int64(len(want)) || d != 0 {
					t.Errorf("announced %d, dropped %d; want %d, 0", a, d, len(want))
				}
				if _, xp, _ := e.db.state(); xp[member1] != Cum(tt.to) {
					t.Errorf("stored XP = %d, want %d", xp[member1], Cum(tt.to))
				}
			})
		})
	}
}

// TestPromotionsTakeNoTurn: the level-ups that pass no reward take neither one of a message's ten
// lines nor the channel's turn, and aren't dropped ones.
func TestPromotionsTakeNoTurn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newPromotionEnv(t, promotionSettings(), i18ntest.Catalog(t).Printer(), false)
		defer e.stop()
		ctx := t.Context()
		ups := make([]levelUp, 0, announceLines+1)
		for i := range announceLines {
			ups = append(ups, levelUp{user: member1 + snowflake.ID(i), ch: chanA, from: 1, level: 2})
		}
		e.m.announce(ctx, ups)
		last := member1 + announceLines
		e.m.announce(ctx, append(ups, levelUp{user: last, ch: chanA, from: 4, level: 5, reward: reward{rLow, 5}}))
		synctest.Wait()
		if got := e.lines(); !slices.Equal(got, []string{roleLine(last, 5, rLow)}) {
			t.Errorf("sent %q, want the promotion alone", got)
		}
		if a, d, _ := e.counts(); a != 1 || d != 0 {
			t.Errorf("announced %d, dropped %d; want 1, 0", a, d)
		}
	})
}

// TestPromotionAfterSync: a role that a sync already due gave on the unsaved XP, before the flush, is
// announced by the flush, once.
func TestPromotionAfterSync(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newPromotionEnv(t, promotionSettings(), i18ntest.Catalog(t).Printer(), false)
		defer e.stop()
		e.cacheMember(member1, rLow, rLow2)
		e.raise(t, member1, chanA, 9, 10)
		e.db.merge(member1, true, 0)
		e.syncNow(t)
		if got := roleCalls(e.rest)[member1]; !slices.Equal(got, []string{plus(rMid)}) || len(e.lines()) != 0 {
			t.Fatalf("role calls %v, sent %q; want the role before the flush", got, e.lines())
		}
		e.cacheMember(member1, rLow, rLow2, rMid)
		e.flush()
		e.syncNow(t)
		e.flush()
		if got := e.lines(); !slices.Equal(got, []string{roleLine(member1, 10, rMid)}) {
			t.Errorf("sent %q, want the promotion once", got)
		}
	})
}

// TestPromotionAfterChange: a level-up saved by a change of XP is announced by the next flush though the
// sync gave its role meanwhile, unless the change took its own member below the reward. The change itself
// and the sync it queues announce nothing.
func TestPromotionAfterChange(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		edit *xpEdit
		want []string
	}{
		{"another member's", edit(member2, XPSet, Cum(20)), []string{roleLine(member1, 12, rMid)}},
		{"raised further", edit(member1, XPSet, Cum(20)), []string{roleLine(member1, 12, rMid)}},
		{"lowered, still past the reward", edit(member1, XPSet, Cum(11)), []string{roleLine(member1, 12, rMid)}},
		{"lowered below the reward", edit(member1, XPSet, Cum(9)), []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newPromotionEnv(t, promotionSettings(), i18ntest.Catalog(t).Printer(), false)
				defer e.stop()
				e.m.changes = memChanges{e.db}
				e.cacheMember(member1)
				e.cacheMember(member2)
				e.raise(t, member1, chanA, 9, 12)
				e.change(t, tt.edit)
				e.syncNow(t)
				e.cacheMember(member1, rMid)
				if got := e.lines(); len(got) != 0 {
					t.Fatalf("the change announced %q", got)
				}
				e.flush()
				if got := e.lines(); !slices.Equal(got, tt.want) {
					t.Errorf("sent %q, want %q", got, tt.want)
				}
			})
		})
	}
}

// TestPromotionSettled: a batch that failed and is written by the next run announces its promotion then;
// one that had landed announces none.
func TestPromotionSettled(t *testing.T) {
	t.Parallel()
	for ft, want := range map[fault][]string{faultBefore: {roleLine(member1, 10, rMid)}, faultCommit: {}} {
		t.Run(fmt.Sprint(ft), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newPromotionEnv(t, promotionSettings(), i18ntest.Catalog(t).Printer(), false)
				defer e.stop()
				e.cacheMember(member2)
				e.raise(t, member2, chanB, 1, 2)
				e.flush() // the seq is loaded
				e.cacheMember(member1)
				e.db.fail(ft)
				e.raise(t, member1, chanA, 9, 10)
				e.flush()
				e.flush()
				if got := e.lines(); !slices.Equal(got, want) {
					t.Errorf("sent %q, want %q", got, want)
				}
			})
		})
	}
}

// TestPromotionReadFails: a failed read of the rewards is logged, and the role is given all the same
// once they can be read.
func TestPromotionReadFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newPromotionEnv(t, promotionSettings(), i18ntest.Catalog(t).Printer(), false)
		defer e.stop()
		setErr := func(err error) {
			e.roles.mu.Lock()
			defer e.roles.mu.Unlock()
			e.roles.err = err
		}
		e.cacheMember(member1)
		setErr(errors.New("down"))
		e.raise(t, member1, chanA, 9, 10)
		e.flush()
		if n := len(e.logs.At(slog.LevelWarn, "promotions not announced")); n != 1 {
			t.Errorf("%d warnings, want 1", n)
		}
		setErr(nil)
		e.syncNow(t)
		if got := roleCalls(e.rest)[member1]; !slices.Equal(got, []string{plus(rMid)}) || len(e.lines()) != 0 {
			t.Errorf("role calls %v, sent %q; want the role and no message", got, e.lines())
		}
	})
}

// TestPromotionsShadow: Shadow logs the promotions alone, whatever reward_roles says, as it does the role
// changes, and asks Discord nothing.
func TestPromotionsShadow(t *testing.T) {
	t.Parallel()
	for _, roles := range []bool{true, false} {
		t.Run(fmt.Sprint("reward roles ", roles), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := promotionSettings()
				s.RewardRoles = roles
				e := newPromotionEnv(t, s, i18ntest.Catalog(t).Printer(), true)
				defer e.stop()
				done := e.rest.Forbid(t)
				e.cacheMember(member1)
				e.cacheMember(member2)
				e.raise(t, member1, chanA, 9, 10)
				e.raise(t, member2, chanA, 6, 7)
				e.flush()
				done()
				if a, d, w := e.counts(); a != 0 || d != 0 || w != 1 {
					t.Errorf("counts %d, %d, %d; want 0, 0, 1 would", a, d, w)
				}
				got := slices.DeleteFunc(e.would.Take(), func(en shadowlog.Entry) bool { return en.Kind != shadowlog.KindLevelUp })
				if len(got) != 1 || !slices.Equal(got[0].Users, []snowflake.ID{member1}) || !slices.Equal(got[0].Detail.Levels, []int{10}) {
					t.Errorf("shadow log %+v, want member 1 at level 10", got)
				}
			})
		})
	}
}

// TestPromotionQueued: a promotion waiting on the queue is dropped and counted when role changes go
// off or every level is announced before it is sent.
func TestPromotionQueued(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(s *Settings){
		"unchanged":        nil,
		"role changes off": func(s *Settings) { s.RewardRoles = false },
		"every level":      func(s *Settings) { s.AnnounceLevels = AnnounceAll },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newPromotionEnv(t, promotionSettings(), i18ntest.Catalog(t).Printer(), false)
				defer e.stop()
				e.cacheMember(member1)
				e.global.set(time.Now().Add(flushEvery + 5*time.Second))
				e.raise(t, member1, chanA, 9, 10)
				e.flush()
				if st := e.m.queue.Stats(); st.Bytes == 0 {
					t.Fatalf("queue %+v, want the announcement waiting", st)
				}
				if change != nil {
					e.set.Change(change)
				}
				time.Sleep(10 * time.Second)
				synctest.Wait()
				if a, d, _ := e.counts(); a+d != 1 || (a == 1) != (change == nil) || len(e.lines()) != int(a) {
					t.Errorf("sent %q, announced %d, dropped %d", e.lines(), a, d)
				}
			})
		})
	}
}

// TestPromotionMessage: the line names the role by its mention and pings the member alone, in the
// server's language.
func TestPromotionMessage(t *testing.T) {
	t.Parallel()
	ups := []levelUp{{user: member1, level: 10, reward: reward{rMid, 10}}}
	for _, p := range []*i18n.Printer{i18ntest.Catalog(t).Printer(), i18ntest.Pseudo(t)} {
		mc := announcement(p.Text, AnnounceRoles, ups)
		if am := mc.AllowedMentions; am == nil || !slices.Equal(am.Users, []snowflake.ID{member1}) || len(am.Roles) != 0 || len(am.Parse) != 0 {
			t.Errorf("allowed mentions %+v, want the member only", am)
		}
		if !strings.Contains(mc.Content, discord.UserMention(member1)) || !strings.Contains(mc.Content, discord.RoleMention(rMid)) {
			t.Errorf("content %q, want both mentions", mc.Content)
		}
	}
	i18ntest.NoEnglish(t, announcement(i18ntest.Pseudo(t).Text, AnnounceRoles, ups).Content)
	// Switched to every level since the level-up: the line as it was.
	if got := announcement(i18ntest.Catalog(t).Printer().Text, AnnounceAll, ups).Content; got != line(member1, 10) {
		t.Errorf("content %q, want %q", got, line(member1, 10))
	}
}
