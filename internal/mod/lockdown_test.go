package mod

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The lockdown tests' own channels.
const (
	staffRoom = snowflake.ID(1215000000000000131) // seen by staff, another bot and a single member
	gated     = snowflake.ID(1215000000000000132) // midRole sees it, highRole's holders write
	readOnly  = snowflake.ID(1215000000000000133) // everyone sees it, staff write
	botsRole  = snowflake.ID(1215000000000000134) // another bot's role
)

// newLockdownEnv is newLockEnv with only the channels given, cached as Discord has them.
func newLockdownEnv(t *testing.T, live bool, only ...snowflake.ID) lockEnv {
	t.Helper()
	e := newLockEnv(t, live)
	bot := discordtest.SelfID + 1
	e.client.Caches.AddRole(discord.Role{ID: botsRole, GuildID: discordtest.GuildID, Tags: &discord.RoleTag{BotID: &bot}})
	for _, ch := range e.cached() {
		e.client.Caches.RemoveChannel(ch.ID())
	}
	for _, id := range only {
		e.addChannel(t, id)
	}
	return e
}

// cached are the cached channels; the cache is locked while it is ranged over.
func (e lockEnv) cached() []discord.GuildChannel {
	return slices.Collect(e.client.Caches.ChannelsForGuild(discordtest.GuildID))
}

// addChannel has the channel id on Discord and in the cache.
func (e lockEnv) addChannel(t *testing.T, id snowflake.ID) {
	t.Helper()
	over := func(id snowflake.ID, kind int, allow, deny discord.Permissions) string {
		return fmt.Sprintf(`{"id":"%d","type":%d,"allow":"%d","deny":"%d"}`, id, kind, allow, deny)
	}
	text := func(name string, overwrites ...string) string {
		return fmt.Sprintf(`{"id":"%d","type":0,"guild_id":"%d","name":%q,"position":%d,"permission_overwrites":[%s]}`,
			id, discordtest.GuildID, name, id%100, strings.Join(overwrites, ","))
	}
	var data string
	switch id {
	case general:
		data = lockedText()
	case staffRoom, modLog:
		data = text("staff-room", over(discordtest.GuildID, 0, 0, view), over(staffRole, 0, view, 0), over(botsRole, 0, view|send, 0),
			over(memberID, 1, view, 0))
	case gated:
		data = text("gated", over(discordtest.GuildID, 0, 0, view|send|inThread|public|secret), over(midRole, 0, view, 0), over(highRole, 0, send, 0),
			over(discordtest.SelfID, 1, view, 0))
	case readOnly:
		data = text("read-only", over(discordtest.GuildID, 0, 0, lockPermissions), over(staffRole, 0, send, 0))
	default:
		if data = channelJSON(id); strings.Contains(data, "elsewhere") {
			data = text("made")
		}
	}
	e.cacheChannel(data)
	if err := e.rest.SetChannel(data); err != nil {
		t.Fatal(err)
	}
	e.original[id] = e.rest.Overwrites(id)
}

// heard has the cache hold the channels as Discord has them, as its events would.
func (e lockEnv) heard(t *testing.T) {
	t.Helper()
	for _, ch := range e.cached() {
		c, err := e.rest.GetChannel(ch.ID())
		if err != nil {
			continue
		}
		if now, ok := c.(discord.GuildChannel); ok {
			e.client.Caches.AddChannel(now)
		}
	}
}

// down starts a lockdown by staff, shown as it is now, and returns the answer.
func (e lockEnv) down(t *testing.T, length time.Duration) string {
	t.Helper()
	s, r, err := e.mod.previewLockdown(t.Context())
	if err != nil || refused(r) {
		return e.answered(t, Prepared{}, r, err)
	}
	return e.answered(t, e.mod.startLockdown(staff(), lockdownAsk{length: length, reason: "raid", version: s.version()}), core.Msg{}, nil)
}

// up ends it.
func (e lockEnv) up(t *testing.T) string {
	t.Helper()
	return e.answered(t, e.mod.stopLockdown(staff(), anyLockdown), core.Msg{}, nil)
}

// settleDown works until no lock is on its way, a minute at a time, and counts.
func (e lockEnv) settleDown(t *testing.T) {
	t.Helper()
	for range 300 {
		e.work(t)
		if e.count(t, `SELECT count(*) FROM mod_channel_locks WHERE state IN ('applying', 'lifting')`) == 0 {
			e.work(t)
			if n := e.count(t, `SELECT count(*) FROM mod_channel_actions WHERE state = 'running' AND action <> 'lockdown'`); n != 0 {
				t.Errorf("%d actions still running: %+v", n, e.actionRows(t))
			}
			return
		}
		e.clock.add(time.Minute)
	}
	t.Fatal("never settles")
}

// lastOf is the newest row of action.
func (e lockEnv) lastOf(t *testing.T, action string) channelAction {
	t.Helper()
	rows := e.actionRows(t)
	i := slices.IndexFunc(rows, func(r channelAction) bool { return r.action == action })
	if i < 0 {
		t.Fatalf("no %s in %+v", action, rows)
	}
	return rows[i]
}

// result is the newest row of action's, in the mod log's words.
func (e lockEnv) result(t *testing.T, action string) string {
	t.Helper()
	row := e.lastOf(t, action)
	return fmt.Sprintf("%s: %d channels, %s", row.state, row.details.Lockdown.Channels, row.result().English())
}

// wantResult checks result.
func (e lockEnv) wantResult(t *testing.T, action, want string) {
	t.Helper()
	if got := e.result(t, action); got != want {
		t.Errorf("%s %q, want %q", action, got, want)
	}
}

// writtenTo are the channels whose permissions were changed, or asked to be.
func (e lockEnv) writtenTo() []snowflake.ID {
	var out []snowflake.ID
	for _, c := range e.rest.Calls() {
		if strings.HasSuffix(c.Method, "Overwrite") && !slices.Contains(out, c.ChannelID) {
			out = append(out, c.ChannelID)
		}
	}
	slices.Sort(out)
	return out
}

// TestLockdown: from the preview to the end: the channels people can write in, and no other, are
// closed to all but staff and given back as they were, with one post for each, and no word in the
// channels.
func TestLockdown(t *testing.T) {
	t.Parallel()
	open := []snowflake.ID{general, forum, news, voice, stage, media, gated}
	e := newLockdownEnv(t, false, append([]snowflake.ID{category, voiceShut, staffRoom, modLog, readOnly, thread, private}, open...)...)
	s, r, err := e.mod.previewLockdown(t.Context())
	slices.Sort(open)
	if got := slices.Sorted(slices.Values(s.lock)); err != nil || refused(r) || !slices.Equal(got, open) ||
		!slices.Equal(s.lacking, []snowflake.ID{voiceShut}) || len(s.held)+len(s.again) != 0 {
		t.Fatalf("preview %+v, %v, %v", s, r, err)
	}
	if got := e.down(t, 0); got != "Lockdown: 7 channels." {
		t.Errorf("start %q", got)
	}
	if got := e.down(t, 0); got != "Lockdown running." {
		t.Errorf("a second %q", got)
	}
	e.settleDown(t)
	if got := e.writtenTo(); !slices.Equal(got, open) {
		t.Errorf("changed %v, previewed %v", got, open)
	}
	for _, id := range open {
		e.wantClosed(t, id)
	}
	e.wantResult(t, ActionLockdown, "running: 7 channels, 7 locked, 1 failed")
	if h := e.mod.Health(t.Context()); healthtest.Figure(&h, "Lockdown") != "7" || healthtest.Problems(&h) != "Lockdown: 1 channel not locked" {
		t.Errorf("health %+v", h)
	}
	if got := e.up(t); got != "Lockdown ended. Unlocking 7 channels." {
		t.Errorf("end %q", got)
	}
	if got := e.up(t); got != "Unlocking 7 channels." {
		t.Errorf("a second end %q", got)
	}
	e.settleDown(t)
	for id := range e.original {
		e.wantOriginal(t, id)
		if got := e.notices(id); id != modLog && got != nil {
			t.Errorf("%d told %q", id, got)
		}
	}
	e.wantResult(t, ActionLockdown, "partial: 7 channels, 7 locked, 1 failed")
	e.wantResult(t, ActionLockdownEnd, "done: 7 channels, 7 unlocked")
	who := "<@" + staffID.String() + ">"
	posts := e.modPosts(t)
	if len(posts) != 2 || !strings.HasPrefix(posts[0], "Lockdown | Moderator: "+who) || !strings.HasSuffix(posts[0], "Reason: raid | Result: 7 locked, 1 failed") ||
		!strings.HasPrefix(posts[1], "Lockdown ended | Moderator: "+who) || !strings.HasSuffix(posts[1], "Result: 7 unlocked") {
		t.Errorf("posts %q", posts)
	}
	if h := e.mod.Health(t.Context()); healthtest.Figure(&h, "Lockdown") != "" {
		t.Errorf("health after %+v", h)
	}
}

// lockdownOps are a lockdown's start and end, each with its work, for forEachCall.
func lockdownOps() []lockOp {
	return []lockOp{
		{
			name: "start", setup: func(t *testing.T, _ lockEnv) { t.Helper() }, locked: true,
			op: func(t *testing.T, e lockEnv) { t.Helper(); e.down(t, 0); e.work(t) },
		},
		{
			name: "end", setup: func(t *testing.T, e lockEnv) { t.Helper(); e.down(t, 0); e.settleDown(t) },
			op: func(t *testing.T, e lockEnv) { t.Helper(); e.up(t); e.work(t) },
		},
		{
			name: "due", setup: func(t *testing.T, e lockEnv) {
				t.Helper()
				e.down(t, time.Hour)
				e.settleDown(t)
				e.clock.add(time.Hour)
			},
			op: func(t *testing.T, e lockEnv) { t.Helper(); e.work(t) },
		},
	}
}

// forEachLockdownCall is forEachCall over a server of three channels.
func forEachLockdownCall(t *testing.T, o lockOp, at func(t *testing.T, e lockEnv, do func() error) error, then func(t *testing.T, e lockEnv)) {
	t.Helper()
	testdb.Need(t)
	for n := range 100 {
		reached := false
		t.Run(fmt.Sprintf("%s/%d", o.name, n), func(t *testing.T) {
			e := newLockdownEnv(t, false, general, news, gated)
			o.setup(t, e)
			i := -1
			e.hook.set(func(_ string, do func() error) error {
				i++
				if i != n || reached {
					return do()
				}
				reached = true
				return at(t, e, do)
			})
			func() {
				defer func() {
					if r := recover(); r != nil {
						if _, ok := r.(crash); !ok {
							panic(r) //nolint:forbidigo // not ours
						}
					}
				}()
				o.op(t, e)
			}()
			if reached {
				then(t, e)
			}
		})
		if !reached {
			if n == 0 {
				t.Errorf("%s makes no call", o.name)
			}
			return
		}
	}
}

// checkLockdown checks that a lockdown holds all three channels, or that none is locked; and that a
// lockdown can be ended, or started and ended, from there.
func checkLockdown(t *testing.T, e lockEnv, locked bool) {
	t.Helper()
	all := []snowflake.ID{general, news, gated}
	if !locked {
		for _, id := range all {
			e.wantOriginal(t, id)
		}
		e.wantResult(t, ActionLockdownEnd, "done: 3 channels, 3 unlocked")
		if got := e.down(t, 0); got != "Lockdown: 3 channels." {
			t.Errorf("the next %q", got)
		}
		e.settleDown(t)
	}
	for _, id := range all {
		e.wantClosed(t, id)
	}
	e.wantResult(t, ActionLockdown, "running: 3 channels, 3 locked")
	if got := e.up(t); got != "Lockdown ended. Unlocking 3 channels." {
		t.Errorf("end %q", got)
	}
	e.settleDown(t)
	for _, id := range all {
		e.wantOriginal(t, id)
	}
}

// TestLockdownStops: a bot killed before or after any call of a lockdown, or of its end, finishes it at
// the next start.
func TestLockdownStops(t *testing.T) {
	t.Parallel()
	for _, o := range lockdownOps() {
		for _, made := range []bool{false, true} {
			t.Run(fmt.Sprintf("made %t", made), func(t *testing.T) {
				t.Parallel()
				forEachLockdownCall(t, o, func(_ *testing.T, _ lockEnv, do func() error) error {
					if made {
						_ = do()
					}
					panic(crash{}) //nolint:forbidigo // the stop
				}, func(t *testing.T, e lockEnv) {
					t.Helper()
					e.hook.set(nil)
					e = e.restarted(t)
					e.settleDown(t)
					checkLockdown(t, e, o.locked)
				})
			})
		}
	}
}

// TestLockdownTurned: a lockdown ended at any point of its work leaves every channel as it was, and
// one started at any point of the end of another locks them all.
func TestLockdownTurned(t *testing.T) {
	t.Parallel()
	for _, o := range lockdownOps() {
		if o.name == "due" {
			continue // the end's
		}
		t.Run(o.name, func(t *testing.T) {
			t.Parallel()
			forEachLockdownCall(t, o, func(t *testing.T, e lockEnv, do func() error) error {
				t.Helper()
				if o.locked {
					if got := e.up(t); got != "Lockdown ended. Unlocking 3 channels." {
						t.Errorf("end %q", got)
					}
				} else if got := e.down(t, 0); got != "Lockdown: 3 channels." {
					t.Errorf("start %q", got)
				}
				return do()
			}, func(t *testing.T, e lockEnv) {
				t.Helper()
				e.hook.set(nil)
				e.settleDown(t)
				checkLockdown(t, e, !o.locked)
			})
		})
	}
}

// failIn has each change of a channel in fail fail with its error, unmade.
func (e lockEnv) failIn(fail map[snowflake.ID]error) { e.mod.rest = failingREST{e.mod.rest, fail} }

type failingREST struct {
	discordREST
	fail map[snowflake.ID]error
}

func (r failingREST) UpdatePermissionOverwrite(ch, id snowflake.ID, u discord.PermissionOverwriteUpdate, opts ...rest.RequestOpt) error {
	if err := r.fail[ch]; err != nil {
		return err
	}
	return r.discordREST.UpdatePermissionOverwrite(ch, id, u, opts...)
}

func (r failingREST) DeletePermissionOverwrite(ch, id snowflake.ID, opts ...rest.RequestOpt) error {
	if err := r.fail[ch]; err != nil {
		return err
	}
	return r.discordREST.DeletePermissionOverwrite(ch, id, opts...)
}

// TestLockdownRefused: a channel that refuses fails alone and stays as it was; one that can't be
// unlocked goes on failing after the end, told once however many there are, and doesn't keep the next
// lockdown from starting, which takes it over.
func TestLockdownRefused(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, news, gated)
	no := refusal(rest.JSONErrorCodeLackPermissionsToPerformAction)
	fail := map[snowflake.ID]error{general: no}
	e.failIn(fail)
	e.down(t, 0)
	e.settleDown(t)
	e.wantResult(t, ActionLockdown, "running: 3 channels, 2 locked, 1 failed")
	e.wantOriginal(t, general)
	e.wantClosed(t, news)
	clear(fail)
	fail[news], fail[gated] = no, no
	if got := e.up(t); got != "Lockdown ended. Unlocking 2 channels." {
		t.Errorf("end %q", got)
	}
	for range 6 {
		e.work(t)
		e.clock.add(time.Hour)
	}
	if n := e.lines(t, "Unlock failing: "); n != 1 || e.lines(t, "Unlock failing: 2 channels, missing permissions.") != 1 {
		t.Errorf("%d lines about it", n)
	}
	h := e.mod.Health(t.Context())
	if got := healthtest.Problems(&h); got != "2 channels couldn't be unlocked: missing permissions. The bot keeps trying" {
		t.Errorf("health %q", got)
	}
	if row := e.lastOf(t, ActionLockdownEnd); row.state != StateRunning {
		t.Errorf("the end %+v", row)
	}
	e.heard(t)
	if got := e.down(t, 0); got != "Lockdown: 3 channels." {
		t.Errorf("the next %q", got)
	}
	clear(fail)
	e.settleDown(t)
	e.wantResult(t, ActionLockdownEnd, "done: 2 channels, 0 unlocked")
	checkLockdown(t, e, true)
}

// TestLockdownRateLimit: a rate limit or an outage is no refusal: the lockdown isn't counted before
// every channel was tried to the end, and can be ended meanwhile.
func TestLockdownRateLimit(t *testing.T) {
	t.Parallel()
	for name, err := range map[string]error{"rate limit": discordError(http.StatusTooManyRequests, 0), "no answer": errors.New("connection reset")} {
		for _, ended := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/ended %t", name, ended), func(t *testing.T) {
				t.Parallel()
				e := newLockdownEnv(t, false, general, news, gated)
				fail := map[snowflake.ID]error{news: err}
				e.failIn(fail)
				e.down(t, 0)
				for range 5 {
					e.work(t)
					e.clock.add(time.Minute)
				}
				if row := e.lastOf(t, ActionLockdown); row.details.Lockdown.Counted || e.state(t, news) != lockApplying {
					t.Errorf("counted %+v, lock %q", row.details.Lockdown, e.state(t, news))
				}
				if ended {
					e.up(t)
					e.wantResult(t, ActionLockdown, "partial: 3 channels, 2 locked")
					if posts := e.modPosts(t); len(posts) != 1 || !strings.HasSuffix(posts[0], "Result: 2 locked") {
						t.Errorf("posts %q", posts)
					}
				}
				clear(fail)
				e.settleDown(t)
				checkLockdown(t, e, !ended)
			})
		}
	}
}

// TestLockdownHeld: a channel locked before stays as it was, during the lockdown and after it: its own
// end waits for the lockdown's, and comes at its time when that is later.
func TestLockdownHeld(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, forText string
		lasts         time.Duration
		after         string // its lock once the lockdown is over
	}{
		{"without an end", "", time.Hour, lockActive},
		{"ends during it", "10m", time.Hour, ""},
		{"ends after it", "2h", time.Hour, lockActive},
	} {
		for _, applying := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/applying %t", tt.name, applying), func(t *testing.T) {
				t.Parallel()
				e := newLockdownEnv(t, false, general, news)
				if got := e.lock(t, general, tt.forText); got != "Queued." {
					t.Fatalf("lock %q", got)
				}
				if !applying {
					e.settle(t)
					e.heard(t)
				}
				s, _, err := e.mod.previewLockdown(t.Context())
				if err != nil || len(s.held) != 1 || !slices.Equal(s.lock, []snowflake.ID{news}) {
					t.Fatalf("preview %+v, %v", s, err)
				}
				if got := e.down(t, 0); got != "Lockdown: 1 channel." {
					t.Errorf("start %q", got)
				}
				e.settleDown(t)
				if got := e.lock(t, general, "5m"); got != "Lockdown running." {
					t.Errorf("lock in a lockdown %q", got)
				}
				e.clock.add(tt.lasts)
				e.settleDown(t)
				e.wantClosed(t, general)
				if got := e.notices(general); len(got) != 1 || !strings.HasPrefix(got[0], "Locked") {
					t.Errorf("told %q", got)
				}
				e.up(t)
				e.settleDown(t)
				e.wantOriginal(t, news)
				if got := e.state(t, general); got != tt.after {
					t.Errorf("lock %q after it, want %q", got, tt.after)
				}
				if tt.forText != "" {
					e.clock.add(2 * time.Hour)
					e.settleDown(t)
					e.wantOriginal(t, general)
					return
				}
				e.wantLocked(t, general)
			})
		}
	}
}

// TestLockdownLifting: a channel being unlocked as the lockdown starts is locked again by it, and is as
// it was before its first lock after it.
func TestLockdownLifting(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, news, thread)
	for _, id := range []snowflake.ID{general, thread} {
		e.lock(t, id, "")
	}
	e.settle(t)
	e.heard(t)
	e.unlock(t, general)
	e.unlock(t, thread)
	if got := e.down(t, 0); got != "Lockdown: 2 channels." {
		t.Errorf("start %q", got)
	}
	e.settleDown(t)
	e.wantClosed(t, general)
	e.wantOriginal(t, thread) // it goes on being unlocked: general keeps it closed
	if r := e.lastOf(t, ActionUnlock); r.state != StateDone {
		t.Errorf("the thread's %+v", r)
	}
	if n := e.count(t, `SELECT count(*) FROM mod_channel_actions WHERE state = 'interrupted' AND details->>'cause' = 'replaced'`); n != 1 {
		t.Errorf("%d replaced", n)
	}
	e.up(t)
	e.settleDown(t)
	e.wantOriginal(t, general)
	e.wantOriginal(t, news)
}

// TestLockdownTakenOut: an /unlock takes a channel out of the lockdown, whose end leaves it alone; so
// is one locked again on its own since.
func TestLockdownTakenOut(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, news, gated)
	e.down(t, 0)
	e.settleDown(t)
	e.unlock(t, general)
	e.unlock(t, news)
	if r := e.lastOf(t, ActionUnlock); r.details.Name != "news" {
		t.Errorf("row %+v", r)
	}
	e.settleDown(t)
	e.wantOriginal(t, general)
	if got := e.notices(general); !slices.Equal(got, []string{"Unlocked."}) {
		t.Errorf("told %q", got)
	}
	e.lock(t, news, "")
	e.settleDown(t)
	if got := e.up(t); got != "Lockdown ended. Unlocking 1 channel." {
		t.Errorf("end %q", got)
	}
	e.settleDown(t)
	e.wantOriginal(t, gated)
	e.wantLocked(t, news)
}

// TestLockdownNewChannel: one created before the press is asked about again; one created during the
// lockdown stays open, can be locked by itself, and stays locked after it. One deleted ends with it.
func TestLockdownNewChannel(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, news)
	s, _, err := e.mod.previewLockdown(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	e.addChannel(t, gated)
	_, _, err = e.mod.startLockdown(staff(), lockdownAsk{version: s.version()}).Run(t.Context())
	if !errors.Is(err, errLockdownChanged) || len(e.actionRows(t)) != 0 || e.count(t, `SELECT count(*) FROM mod_channel_locks`) != 0 {
		t.Fatalf("other channels: %v, rows %+v", err, e.actionRows(t))
	}
	e.down(t, 0)
	e.settleDown(t)
	const made = snowflake.ID(1215000000000000140)
	e.addChannel(t, made)
	e.settleDown(t)
	e.wantOriginal(t, made)
	e.lock(t, made, "")
	e.rest.RemoveChannel(news)
	e.settleDown(t)
	e.up(t)
	e.settleDown(t)
	e.wantResult(t, ActionLockdownEnd, "done: 3 channels, 3 unlocked")
	e.wantOriginal(t, general)
	if s := e.state(t, news); s != "" {
		t.Errorf("deleted channel's lock %q", s)
	}
	e.wantLocked(t, made)
}

// TestLockdownNothing: without a channel to lock there is no lockdown, whatever the request says.
func TestLockdownNothing(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, staffRoom)
	if got := e.down(t, 0); got != "Nothing to lock." {
		t.Errorf("start %q", got)
	}
	_, _, err := e.mod.startLockdown(staff(), lockdownAsk{version: lockdownScope{}.version()}).Run(t.Context())
	if !errors.Is(err, errLockdownChanged) || len(e.actionRows(t)) != 0 {
		t.Errorf("started: %v", err)
	}
}

// TestLockdownBotWrites: in a log channel everyone can write in, the bot and staff write at every step.
func TestLockdownBotWrites(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, gated)
	e.client.Caches.AddRole(discord.Role{ID: botRole, GuildID: discordtest.GuildID, Position: 10, Permissions: Permissions &^ send})
	e.client.Caches.AddRole(discord.Role{ID: staffRole, GuildID: discordtest.GuildID, Position: 5, Permissions: botPermissions &^ send})
	const log = snowflake.ID(1215000000000000141) // a plain channel: both write by @everyone
	e.addChannel(t, log)
	steps := 0
	check := func() {
		c, err := e.rest.GetChannel(log)
		if err != nil {
			t.Fatal(err)
		}
		ch, _ := c.(discord.GuildChannel)
		bot, _ := e.client.Caches.Member(discordtest.GuildID, discordtest.SelfID)
		if !e.client.Caches.MemberPermissionsInChannel(ch, bot).Has(send) || e.may(t, log, staffRole)&send == 0 {
			t.Errorf("silent at step %d", steps)
		}
		steps++
	}
	e.hook.set(func(_ string, do func() error) error { check(); err := do(); check(); return err })
	e.down(t, 0)
	e.settleDown(t)
	e.up(t)
	e.settleDown(t)
	if steps < 10 {
		t.Errorf("%d steps", steps)
	}
	e.wantOriginal(t, log)
}

// TestLockdownAtOnce: of moderators who start one at once, one does; of those who end it, one does;
// and /lock, /unlock and the work beside it leave nothing locked or running.
func TestLockdownAtOnce(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, news, gated)
	s, _, err := e.mod.previewLockdown(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	together := func(n int, run func() Prepared) map[string]int {
		var (
			wg      sync.WaitGroup
			mu      sync.Mutex
			answers = map[string]int{}
		)
		for range n {
			wg.Go(func() {
				out, r, err := run().Run(context.WithoutCancel(t.Context()))
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err != nil:
					t.Error(err)
				case refused(r):
					answers[r.English()]++
				default:
					answers[out.Answer().English()]++
				}
			})
		}
		wg.Wait()
		return answers
	}
	got := together(8, func() Prepared { return e.mod.startLockdown(staff(), lockdownAsk{version: s.version()}) })
	if got["Lockdown: 3 channels."] != 1 || got["Lockdown running."] != 7 {
		t.Errorf("starts %v", got)
	}
	if got = together(8, func() Prepared { return e.mod.stopLockdown(staff(), anyLockdown) }); got["Lockdown ended. Unlocking 3 channels."] != 1 || got["Unlocking 3 channels."] != 7 {
		t.Errorf("ends %v", got)
	}
	e.settleDown(t)

	var wg sync.WaitGroup
	for range 6 {
		for _, run := range []Prepared{
			e.mod.startLockdown(staff(), lockdownAsk{version: s.version()}), e.mod.stopLockdown(staff(), anyLockdown),
			e.mod.unlockOf(staff(), general, actionDetails{}), e.mod.unlockOf(staff(), news, actionDetails{}),
		} {
			wg.Go(func() {
				if _, _, err := run.Run(context.WithoutCancel(t.Context())); err != nil && !errors.Is(err, errLockChanged) && !errors.Is(err, errLockdownChanged) {
					t.Error(err)
				}
			})
		}
	}
	wg.Go(func() { // one worker: the feeder queues a channel once at a time
		for range 20 {
			e.work(t)
		}
	})
	wg.Wait()
	e.up(t)
	e.settleDown(t)
	for _, id := range []snowflake.ID{general, news, gated} {
		e.wantOriginal(t, id)
	}
	if n := e.count(t, `SELECT count(*) FROM mod_channel_actions WHERE state = 'running'`); n != 0 {
		t.Errorf("%d still running", n)
	}
}

// TestLockdownOvertaken: a lock that ends while a lockdown is about to make it again is locked anew.
func TestLockdownOvertaken(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, news)
	e.down(t, 0)
	e.settleDown(t)
	e.up(t)
	tx, err := e.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err = tx.Exec(t.Context(), `UPDATE mod_channel_locks SET state = 'ended' WHERE channel_id = $1`, int64(general)); err != nil {
		t.Fatal(err)
	}
	var pid int
	if err = tx.QueryRow(t.Context(), `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	s, _, err := e.mod.previewLockdown(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	failed := make(chan error, 1)
	go func() {
		_, _, startErr := e.mod.startLockdown(staff(), lockdownAsk{version: s.version()}).Run(t.Context())
		failed <- startErr
	}()
	for e.count(t, `SELECT count(*) FROM pg_stat_activity WHERE `+strconv.Itoa(pid)+` = ANY(pg_blocking_pids(pid))`) == 0 {
		time.Sleep(time.Millisecond)
	}
	if err = tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = <-failed; err != nil {
		t.Fatal(err)
	}
	if n := e.lastOf(t, ActionLockdown).details.Lockdown.Channels; n != 2 {
		t.Errorf("%d channels", n)
	}
}

// TestLockdownMany: 500 channels, by the module's own loop and queue, stopped halfway: no more than the
// feeder's share waits at once, and all are locked, counted once, and given back.
func TestLockdownMany(t *testing.T) {
	t.Parallel()
	const n = 500
	e := newLockdownEnv(t, false)
	for i := range n {
		id := snowflake.ID(1215000000000001000 + i)
		data := fmt.Sprintf(`{"id":"%d","type":0,"guild_id":"%d","name":"c%d","position":%d,"permission_overwrites":[]}`, id, discordtest.GuildID, i, i)
		e.cacheChannel(data)
		if err := e.rest.SetChannel(data); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.down(t, 0); got != "Lockdown: 500 channels." {
		t.Fatalf("start %q", got)
	}
	var mu sync.Mutex
	calls, halfway, stop := 0, make(chan struct{}), n
	e.hook.set(func(_ string, do func() error) error {
		mu.Lock()
		calls++
		if calls == stop {
			close(halfway)
		}
		mu.Unlock()
		if got := len(e.mod.locking.taken()); got > lockItems {
			t.Errorf("%d queued", got)
		}
		return do()
	})
	run := func(m *Module, until func() bool) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 2)
		go func() { done <- m.lockLoop(ctx) }()
		go func() { done <- m.queue.Job().Run(ctx) }()
		for i := 1; !until(); i++ {
			time.Sleep(5 * time.Millisecond)
			e.clock.add(time.Second)
			if i%60 == 0 {
				m.locking.signal() // the loop's minute, by the test's clock
			}
		}
		cancel()
		for range 2 {
			if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		}
		drained, cut := context.WithCancel(context.WithoutCancel(t.Context()))
		cut()
		_ = m.Drain(drained)
	}
	run(e.mod, func() bool {
		select {
		case <-halfway:
			return true
		default:
			return false
		}
	})
	if left := e.count(t, `SELECT count(*) FROM mod_channel_locks WHERE state = 'applying'`); left == 0 || left == n {
		t.Errorf("%d left halfway", left)
	}
	first := e.mod
	e.testEnv = e.testEnv.restarted()
	if e.mod == first {
		t.Fatal("not restarted")
	}
	run(e.mod, func() bool { return e.lastOf(t, ActionLockdown).details.Lockdown.Counted })
	e.wantResult(t, ActionLockdown, "running: 500 channels, 500 locked")
	e.up(t)
	e.testEnv = e.testEnv.restarted()
	run(e.mod, func() bool { return e.lastOf(t, ActionLockdownEnd).state == StateDone })
	e.wantResult(t, ActionLockdownEnd, "done: 500 channels, 500 unlocked")
	for i := range n {
		if got := e.rest.Overwrites(snowflake.ID(1215000000000001000 + i)); len(got) != 0 {
			t.Fatalf("channel %d left with %+v", i, got)
		}
	}
	if posts := e.modPosts(t); len(posts) != 2 {
		t.Errorf("%d posts", len(posts))
	}
}

// TestLockdownDue: a timed lockdown ends by itself, by the bot, no earlier, and at the next start when
// the bot was down.
func TestLockdownDue(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, news)
	e.down(t, time.Hour)
	e.settleDown(t)
	e.clock.add(time.Hour - time.Second)
	e.work(t)
	// The feeder saw another one due, which was ended and this one started since.
	if _, ended, err := e.mod.endLockdown(t.Context(), newAction(staff(), 0, ActionLockdownEnd, actionDetails{}, e.clock.now()), anyLockdown, true); ended || err != nil {
		t.Errorf("ended early: %t, %v", ended, err)
	}
	if e.state(t, general) != lockActive {
		t.Error("ended early")
	}
	e.clock.add(24 * time.Hour)
	e = e.restarted(t)
	e.settleDown(t)
	e.wantOriginal(t, general)
	e.wantOriginal(t, news)
	if r := e.lastOf(t, ActionLockdownEnd); r.source != cases.SourceExpiry || r.moderator != discordtest.SelfID || r.state != StateDone {
		t.Errorf("row %+v", r)
	}
	reasons := map[string]bool{}
	for _, c := range e.rest.Calls() {
		if strings.HasSuffix(c.Method, "Overwrite") {
			reasons[c.Reason] = true
		}
	}
	if len(reasons) != 2 || !reasons["By someone: raid"] || !reasons["Lock ended"] {
		t.Errorf("reasons %v", reasons)
	}
}

// TestLockdownLockedSince: a channel it couldn't lock isn't named any more once /lock did.
func TestLockdownLockedSince(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, voiceShut)
	e.down(t, 0)
	e.settleDown(t)
	id := e.lastOf(t, ActionLockdown).id
	if got, err := lockdownFailures(t.Context(), e.pool, id); err != nil || len(got) != 1 || got[0].channel != voiceShut || got[0].cause != string(causePermissions) {
		t.Fatalf("failures %+v, %v", got, err)
	}
	data := fmt.Sprintf(`{"id":"%d","type":2,"guild_id":"%d","name":"voice"}`, voiceShut, discordtest.GuildID)
	e.cacheChannel(data)
	if err := e.rest.SetChannel(data); err != nil {
		t.Fatal(err)
	}
	e.original[voiceShut] = nil
	e.lock(t, voiceShut, "")
	e.settleDown(t)
	if got, err := lockdownFailures(t.Context(), e.pool, id); err != nil || len(got) != 0 {
		t.Errorf("failures %+v, %v", got, err)
	}
	e.up(t)
	e.settleDown(t)
	e.wantOriginal(t, general)
	e.wantLocked(t, voiceShut)
}

// lockdownCommand runs /lockdown sub with opts by staff, and returns the answer.
func (e lockEnv) lockdownCommand(t *testing.T, sub, opts string) string {
	t.Helper()
	ev, got := commandIn(e.client, general, "lockdown", fmt.Sprintf(`{"type":1,"name":%q,"options":[%s]}`, sub, opts), testNow(), staffID, staffRole)
	e.host.OnEvent(ev)
	if mc, ok := one(t, got).Data.(discord.MessageCreate); ok && mc.Content != "" {
		return mc.Content
	}
	return e.lastAnswer(t)
}

// TestLockdownCommands: two steps to start one, one to end it; the preview is for who asked, once, and
// is shown anew when it no longer holds.
func TestLockdownCommands(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, true, general, voiceShut, news)
	e.lock(t, news, "")
	<-e.mod.queue.Settled()
	e.heard(t)
	terms := `{"type":3,"name":"duration","value":"%s"},{"type":3,"name":"reason","value":"%s"}`
	for _, tt := range [][3]string{{"59s", "", "Duration: 1m to 4w."}, {"1h", strings.Repeat("x", cases.MaxReason+1), "Reason: over 512 characters."}} {
		if got := e.lockdownCommand(t, "start", fmt.Sprintf(terms, tt[0], tt[1])); got != tt[2] {
			t.Errorf("%s: %q", tt[0], got)
		}
	}
	if got := e.lockdownCommand(t, "end", ""); got != "No lockdown." {
		t.Errorf("end %q", got)
	}
	if got := e.lockdownCommand(t, "start", fmt.Sprintf(terms, "2h", "saved:raid")); got != "Lock 1 channel? Already locked: 1. No permission: 1." {
		t.Errorf("preview %q", got)
	}
	old := e.lastButton(t)
	if got := e.pressBy(t, general, old, ownerID); got != "Expired." {
		t.Errorf("another's press %q", got)
	}
	e.addChannel(t, gated)
	if got := e.press(t, general, old); got != "Lock 2 channels? Already locked: 1. No permission: 1." {
		t.Errorf("other channels %q", got)
	}
	button := e.lastButton(t)
	if button == old || !strings.HasPrefix(button, "/mod/lockdown/") {
		t.Errorf("button %q, then %q", old, button)
	}
	if got := e.press(t, general, button); got != "Lockdown: 2 channels." || e.lastButton(t) != "" {
		t.Errorf("press %q, button %q", got, e.lastButton(t))
	}
	if got := e.press(t, general, button); got != "Expired." {
		t.Errorf("a second press %q", got)
	}
	if r := e.lastOf(t, ActionLockdown); r.reason != "saved:raid" || r.endsAt == nil || !r.endsAt.Equal(testNow().Add(2*time.Hour)) || r.channel != 0 {
		t.Errorf("row %+v", r)
	}
	if got := e.lockdownCommand(t, "start", ""); got != "Lockdown running." {
		t.Errorf("another %q", got)
	}
	if got := e.lockdownCommand(t, "end", ""); got != "Lockdown ended. Unlocking 2 channels." {
		t.Errorf("end %q", got)
	}
	e.client.Caches.RemoveChannel(general)
	e.client.Caches.RemoveChannel(gated)
	e.client.Caches.RemoveChannel(news)
	<-e.mod.queue.Settled()
	if got := e.lockdownCommand(t, "start", ""); got != "Nothing to lock. No permission: 1." {
		t.Errorf("nothing %q", got)
	}
}

// TestLockdownRoutes: the dashboard's, with the names of failed channels only for who sees them.
func TestLockdownRoutes(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, news, noView, voiceShut)
	e.failIn(map[snowflake.ID]error{noView: refusal(rest.JSONErrorCodeLackPermissionsToPerformAction)})
	status := func() LockdownStatus {
		t.Helper()
		return decode[LockdownStatus](t, e.send(t, change{path: PathLockdown}))
	}
	if s := status(); s.Lockdown != nil || s.Unlocking != 0 {
		t.Errorf("none: %+v", s)
	}
	if got := e.send(t, change{path: PathLockdownEnd, body: `{}`}).problem(t); got != "409 refused: No lockdown." {
		t.Errorf("end: %s", got)
	}
	p := decode[LockdownPreview](t, e.send(t, change{path: PathLockdownPreview, body: `{}`}))
	if p.Count != 3 || p.Held != 0 || p.Lacking != 1 || p.Version == "" {
		t.Errorf("preview %+v", p)
	}
	for body, want := range map[string]string{
		`{"version":"x"}`: "409 conflict: Conflict.", `{}`: "409 conflict: Conflict.",
		`{"version":"x","for":"1s"}`: "409 refused: Duration: 1m to 4w.",
	} {
		if got := e.send(t, change{path: PathLockdown, body: body}).problem(t); got != want {
			t.Errorf("%s: %s, want %s", body, got, want)
		}
	}
	d := e.send(t, change{path: PathLockdown, body: fmt.Sprintf(`{"version":%q,"for":"1h","reason":"raid"}`, p.Version)})
	a := decode[ChannelAction](t, d)
	if a.State != StateRunning || a.ChannelID != nil || a.Lockdown == nil || a.Lockdown.Channels != 3 || a.Lockdown.Done != nil || a.Source != "dashboard" ||
		d.summary != "lockdown: 3 channels" {
		t.Errorf("action %+v, summary %q", a, d.summary)
	}
	if got := e.send(t, change{path: PathLockdownPreview, body: `{}`}).problem(t); got != "409 refused: Lockdown running." {
		t.Errorf("preview while running: %s", got)
	}
	if l := status().Lockdown; l == nil || l.Locking != 3 || l.Locked != 0 || l.Reason != "raid" || l.EndsAt == nil || l.ModeratorID != staffID {
		t.Errorf("starting %+v", l)
	}
	e.settleDown(t)
	s := status()
	if l := s.Lockdown; l == nil || l.Channels != 3 || l.Locking != 0 || l.Locked != 2 || l.HiddenFailed != 1 || len(l.Failed) != 1 ||
		l.Failed[0].ChannelID != voiceShut || l.Failed[0].Cause != "permissions" || len(s.People) != 1 {
		t.Errorf("running %+v", s)
	}
	if l := decode[LockdownStatus](t, e.send(t, change{path: PathLockdown, viewer: ownerViewer()})).Lockdown; len(l.Failed) != 2 || l.HiddenFailed != 0 {
		t.Errorf("the owner's %+v", l)
	}
	for _, c := range decode[Channels](t, e.send(t, change{path: PathChannels})).Channels {
		if c.ID == general && (c.Lock == nil || !c.Lock.Lockdown || slices.Contains(c.Actions, ActionLock) || !slices.Contains(c.Actions, ActionUnlock)) {
			t.Errorf("channel %+v", c)
		}
	}
	for body, want := range map[string]string{
		`{}`: "409 conflict: Conflict.", `{"id":"999"}`: "409 conflict: Conflict.", `{"id":"-1"}`: "400 bad_request: Bad request.", `{"id":"x"}`: "400 bad_request: Bad request.",
	} {
		if got := e.send(t, change{path: PathLockdownEnd, body: body}).problem(t); got != want || status().Lockdown == nil {
			t.Errorf("end %s: %s, want %s", body, got, want)
		}
	}
	end := fmt.Sprintf(`{"id":%q}`, s.Lockdown.ID)
	d = e.send(t, change{path: PathLockdownEnd, body: end})
	if a = decode[ChannelAction](t, d); a.Action != ActionLockdownEnd || a.Lockdown.Channels != 2 || d.summary != "lockdown end: 2 channels" {
		t.Errorf("end %+v, summary %q", a, d.summary)
	}
	if s = status(); s.Lockdown != nil || s.Unlocking != 2 {
		t.Errorf("ending %+v", s)
	}
	for _, body := range []string{`{}`, end} { // tried again
		if d = e.send(t, change{path: PathLockdownEnd, body: body}); decode[ChannelAction](t, d).ID != a.ID || d.summary != "lockdown end: 2 channels" {
			t.Errorf("end again: %s, summary %q", d.body, d.summary)
		}
	}
	e.settleDown(t)
	if s = status(); s.Unlocking != 0 {
		t.Errorf("ended %+v", s)
	}
	got := decode[ChannelActions](t, e.send(t, change{path: PathChannelActions, query: "action=lockdown&action=lockdown_end"})).Items
	if len(got) != 2 || got[1].Lockdown.Done == nil || *got[1].Lockdown.Done != 2 || got[1].Lockdown.Failed != 2 || got[1].State != StatePartial {
		t.Errorf("history %+v", got)
	}
}

// TestLockdownActiveHidden: the locks of a lockdown are listed as any other: not those of channels the
// viewer can't see, though the lockdown itself is for everyone's eyes.
func TestLockdownActiveHidden(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, noView)
	e.down(t, 0)
	e.settleDown(t)
	if got := decode[ActiveChannels](t, e.send(t, change{path: PathActiveChannels})).Items; len(got) != 1 || got[0].ChannelID != general || !got[0].Lock.Lockdown {
		t.Errorf("staff see %+v", got)
	}
	e.client.Caches.RemoveChannel(noView)
	if got := e.send(t, change{path: PathUnlock, value: noView.String(), body: `{}`}).problem(t); got != "404 not_found: Not found." {
		t.Errorf("unlock: %s", got)
	}
	if got := decode[ActiveChannels](t, e.send(t, change{path: PathActiveChannels, viewer: ownerViewer()})).Items; len(got) != 2 {
		t.Errorf("the owner sees %+v", got)
	}
}

// TestLockdownNoStaff: without a role that keeps writing there is no lockdown, by command, button or
// route: neither when none is configured (as with an access document that isn't valid), nor when those
// that are were deleted.
func TestLockdownNoStaff(t *testing.T) {
	t.Parallel()
	const refusal = "No staff roles."
	for _, name := range []string{"none configured", "deleted"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newLockdownEnv(t, true, general, staffRoom, readOnly)
			if got := e.lockdownCommand(t, "start", ""); got != "Lock 1 channel?" {
				t.Fatalf("preview %q", got)
			}
			button := e.lastButton(t)
			p := decode[LockdownPreview](t, e.send(t, change{path: PathLockdownPreview, body: `{}`}))
			if name == "deleted" {
				e.mod.access = onlyExempt{e.mod.access, 999}
			} else {
				e.mod.access = onlyExempt{e.mod.access, 0}
			}
			if got := e.press(t, general, button); got != refusal || e.lastButton(t) != "" {
				t.Errorf("press %q, button %q", got, e.lastButton(t))
			}
			if got := e.lockdownCommand(t, "start", ""); got != refusal {
				t.Errorf("start %q", got)
			}
			for path, body := range map[string]string{PathLockdownPreview: `{}`, PathLockdown: fmt.Sprintf(`{"version":%q}`, p.Version)} {
				if got := e.send(t, change{path: path, body: body, viewer: ownerViewer()}).problem(t); got != "409 refused: "+refusal {
					t.Errorf("%s: %s", path, got)
				}
			}
			if rows := e.actionRows(t); len(rows) != 0 || e.count(t, `SELECT count(*) FROM mod_channel_locks`) != 0 || len(e.writtenTo()) != 0 {
				t.Errorf("rows %+v, changed %v", rows, e.writtenTo())
			}
		})
	}
}

// TestLockdownSilenced: whoever the lockdown would silence is told before, and may start it.
func TestLockdownSilenced(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general)
	e.mod.access = onlyExempt{e.mod.access, midRole}
	s, r, err := e.mod.previewLockdown(t.Context())
	if err != nil || refused(r) {
		t.Fatalf("preview %v, %v", r, err)
	}
	owner := staff()
	owner.Member.GuildOwnerID = owner.Member.UserID
	exempt := staff()
	exempt.Member.RoleIDs = append(slices.Clone(exempt.Member.RoleIDs), midRole)
	for name, tt := range map[string]struct {
		a    Actor
		want string
	}{
		"staff":  {staff(), "Lock 1 channel? You couldn't write either."},
		"owner":  {owner, "Lock 1 channel?"},
		"exempt": {exempt, "Lock 1 channel?"},
	} {
		mu := e.mod.lockdownPreview(e.mod.locales.ForServer(), tt.a, general, lockdownAsk{}, s)
		if mu.Content == nil || *mu.Content != tt.want {
			t.Errorf("%s: %v, want %q", name, *mu.Content, tt.want)
		}
	}
	for viewer, want := range map[string]bool{"staff": true, "owner": false} {
		c := change{path: PathLockdownPreview, body: `{}`}
		if viewer == "owner" {
			c.viewer = ownerViewer()
		}
		if p := decode[LockdownPreview](t, e.send(t, c)); p.Silenced != want {
			t.Errorf("%s: silenced %t", viewer, p.Silenced)
		}
	}
	if got := e.down(t, 0); got != "Lockdown: 1 channel." {
		t.Errorf("start %q", got)
	}
}

// allowOn has someone allow role to write in the channel id, beside what is there.
func (e lockEnv) allowOn(t *testing.T, id, role snowflake.ID) {
	t.Helper()
	allow, deny := view|send, discord.Permissions(0)
	if err := e.rest.UpdatePermissionOverwrite(id, role, discord.RolePermissionOverwriteUpdate{Allow: &allow, Deny: &deny}); err != nil {
		t.Fatal(err)
	}
}

// synced has someone give the channel id back the permissions it had before anything was locked.
func (e lockEnv) synced(t *testing.T, id snowflake.ID) {
	t.Helper()
	e.addChannel(t, id)
}

// TestLockdownReopened: a channel locked before that people can write in by now is locked again as part
// of the lockdown, by its own lock, which stays after it and ends at its own time.
func TestLockdownReopened(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, forText string }{{"without an end", ""}, {"ends during it", "10m"}, {"ends after it", "3h"}} {
		for _, early := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/ended early %t", tt.name, early), func(t *testing.T) {
				t.Parallel()
				e := newLockdownEnv(t, false, general)
				e.lock(t, general, tt.forText)
				e.settle(t)
				own := e.lastOf(t, ActionLock)
				e.synced(t, general)
				if s, _, err := e.mod.previewLockdown(t.Context()); err != nil || s.count() != 1 || s.already != 0 || len(s.held) != 0 {
					t.Fatalf("preview %+v, %v", s, err)
				}
				if got := e.down(t, 0); got != "Lockdown: 1 channel." {
					t.Fatalf("start %q", got)
				}
				if !early {
					e.settleDown(t)
					e.wantClosed(t, general)
					e.wantResult(t, ActionLockdown, "running: 1 channels, 1 locked")
					if l := e.lockRow(t, general); l.action.id != own.id || !sameEnd(l.endsAt, own.endsAt) || l.lockdown == 0 {
						t.Errorf("lock %+v, was made by %+v", l, own)
					}
					e.clock.add(time.Hour)
					e.settleDown(t)
					e.wantClosed(t, general)
				}
				if got := e.up(t); got != "Lockdown ended. Unlocking 0 channels." {
					t.Errorf("end %q", got)
				}
				e.settleDown(t)
				if tt.name != "ends during it" || early {
					e.wantClosed(t, general)
				}
				if tt.forText != "" {
					e.clock.add(3 * time.Hour)
					e.settleDown(t)
					e.wantOriginal(t, general)
					return
				}
				e.wantLocked(t, general)
				e.unlock(t, general)
				e.settle(t)
				e.wantOriginal(t, general)
			})
		}
	}
}

// lockRow is the channel id's lock.
func (e lockEnv) lockRow(t *testing.T, id snowflake.ID) channelLock {
	t.Helper()
	l, ok, err := getLock(t.Context(), e.pool, discordtest.GuildID, id)
	if err != nil || !ok {
		t.Fatalf("lock of %d: %t, %v", id, ok, err)
	}
	return l
}

// TestLockdownReopenedReason: Discord's audit log names who started the lockdown for the channels it
// locks again, not who had locked them.
func TestLockdownReopenedReason(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general)
	prep, r, err := e.mod.prepareLock(staff(), e.place(t, general), "", "earlier")
	e.answered(t, prep, r, err)
	e.settle(t)
	e.synced(t, general)
	before := len(e.rest.Calls())
	e.down(t, 0)
	e.settleDown(t)
	n := 0
	for _, c := range e.rest.Calls()[before:] {
		if strings.HasSuffix(c.Method, "Overwrite") {
			n++
			if c.Reason != "By someone: raid" {
				t.Errorf("reason %q", c.Reason)
			}
		}
	}
	if n == 0 {
		t.Error("nothing changed")
	}
}

// wantFailed checks that the lockdown shows one channel as failed for cause, everywhere it is counted.
func (e lockEnv) wantFailed(t *testing.T, id snowflake.ID, cause, result string) {
	t.Helper()
	e.wantResult(t, ActionLockdown, result)
	if posts := e.modPosts(t); !slices.ContainsFunc(posts, func(p string) bool {
		return strings.HasPrefix(p, "Lockdown |") && strings.HasSuffix(p, result[strings.LastIndex(result, "channels, ")+len("channels, "):])
	}) {
		t.Errorf("posts %q", posts)
	}
	l := decode[LockdownStatus](t, e.send(t, change{path: PathLockdown, viewer: ownerViewer()})).Lockdown
	if l == nil || len(l.Failed) != 1 || l.Failed[0].ChannelID != id || l.Failed[0].Cause != cause || l.Locked != l.Channels-1 || l.Locking != 0 {
		t.Errorf("card %+v", l)
	}
	if h := e.mod.Health(t.Context()); healthtest.Problems(&h) != "Lockdown: 1 channel not locked" {
		t.Errorf("health %q", healthtest.Problems(&h))
	}
}

// TestLockdownReopenedRefused: a reopened channel that Discord doesn't let the bot lock again counts as
// failed, and keeps its lock.
func TestLockdownReopenedRefused(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, news)
	e.lock(t, general, "")
	e.settle(t)
	e.synced(t, general)
	fail := map[snowflake.ID]error{general: refusal(rest.JSONErrorCodeLackPermissionsToPerformAction)}
	e.failIn(fail)
	e.down(t, 0)
	e.settleDown(t)
	e.wantFailed(t, general, "permissions", "running: 2 channels, 1 locked, 1 failed")
	if got := e.state(t, general); got != lockActive {
		t.Errorf("lock %q", got)
	}
	e.up(t)
	e.settleDown(t)
	clear(fail)
	if got := e.down(t, 0); got != "Lockdown: 2 channels." {
		t.Errorf("the next %q", got)
	}
	e.settleDown(t)
	e.wantResult(t, ActionLockdown, "running: 2 channels, 2 locked")
	if h := e.mod.Health(t.Context()); healthtest.Problems(&h) != "" {
		t.Errorf("health %q", healthtest.Problems(&h))
	}
}

// TestLockdownReopenedFailing: one that keeps failing is told once with the lockdown's others.
func TestLockdownReopenedFailing(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, news, gated)
	e.lock(t, general, "")
	e.settle(t)
	e.synced(t, general)
	fail := map[snowflake.ID]error{}
	for _, id := range []snowflake.ID{general, news, gated} {
		fail[id] = discordError(http.StatusTooManyRequests, 0)
	}
	e.failIn(fail)
	e.down(t, 0)
	for range 5 {
		e.work(t)
		e.clock.add(time.Hour)
	}
	if n := e.lines(t, "Lock failing: "); n != 1 || e.lines(t, "Lock failing: 3 channels, rate limited.") != 1 {
		t.Errorf("%d lines", n)
	}
	clear(fail)
	e.settleDown(t)
	e.wantResult(t, ActionLockdown, "running: 3 channels, 3 locked")
}

// TestLockdownLeftOpen: a channel others can still write in, by a role someone allowed while its lock
// was taken over or made, isn't counted as locked.
func TestLockdownLeftOpen(t *testing.T) {
	t.Parallel()
	const want = "running: 2 channels, 1 locked, 1 failed"
	t.Run("taken over", func(t *testing.T) {
		t.Parallel()
		e := newLockdownEnv(t, false, general, news)
		e.down(t, 0)
		e.settleDown(t)
		fail := map[snowflake.ID]error{news: refusal(rest.JSONErrorCodeLackPermissionsToPerformAction)}
		e.failIn(fail)
		e.up(t)
		e.work(t)
		clear(fail)
		e.allowOn(t, news, midRole)
		e.heard(t)
		e.down(t, 0)
		e.settleDown(t)
		e.wantFailed(t, news, "open", want)
	})
	t.Run("while it is made", func(t *testing.T) {
		t.Parallel()
		e := newLockdownEnv(t, false, general, news)
		done := false
		e.hook.set(func(method string, do func() error) error {
			err := do()
			if !done && strings.HasSuffix(method, "Overwrite") {
				done = true
				e.allowOn(t, news, midRole)
			}
			return err
		})
		fail := map[snowflake.ID]error{general: discordError(http.StatusTooManyRequests, 0)}
		e.failIn(fail)
		e.down(t, 0)
		e.work(t) // news alone gets through
		clear(fail)
		e.settleDown(t)
		if !done {
			t.Fatal("nothing changed")
		}
		e.wantFailed(t, news, "open", want)
		e.up(t)
		e.settleDown(t)
		e.wantResult(t, ActionLockdownEnd, "done: 2 channels, 2 unlocked")
	})
	t.Run("reopened", func(t *testing.T) {
		t.Parallel()
		e := newLockdownEnv(t, false, general, news)
		e.lock(t, news, "")
		e.settle(t)
		e.allowOn(t, news, midRole)
		e.heard(t)
		e.down(t, 0)
		e.settleDown(t)
		e.wantFailed(t, news, "open", want)
	})
}

// TestLockdownHeldCount: the preview's Already locked counts the channels there are, and no threads;
// the locks of the others wait for the lockdown's end all the same.
func TestLockdownHeldCount(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, news, forum, thread)
	for _, id := range []snowflake.ID{news, forum, thread} {
		e.lock(t, id, "10m")
	}
	e.settle(t)
	e.heard(t)
	e.client.Caches.RemoveChannel(forum)
	if p := decode[LockdownPreview](t, e.send(t, change{path: PathLockdownPreview, body: `{}`})); p.Count != 1 || p.Held != 1 {
		t.Errorf("preview %+v", p)
	}
	e.down(t, 0)
	e.clock.add(time.Hour)
	e.settleDown(t)
	if n := e.count(t, `SELECT count(*) FROM mod_channel_locks WHERE state = 'active'`); n != 4 {
		t.Errorf("%d locks", n)
	}
}

// olderVersion does to the lockdown's row what a version from before it did when the first of its locks
// was made: it was that lock's own action, and its details none it knew.
func (e lockEnv) olderVersion(t *testing.T) {
	t.Helper()
	tag, err := e.pool.Exec(t.Context(), `UPDATE mod_channel_actions SET state = 'done', details = '{}', finished_at = $1
		WHERE action = 'lockdown' AND state = 'running'`, e.clock.now())
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("%v, %v", tag, err)
	}
	if _, err = e.pool.Exec(t.Context(), `UPDATE mod_channel_locks SET state = 'active', plan = '{}' WHERE state = 'applying'`); err != nil {
		t.Fatal(err)
	}
}

// TestLockdownOlderVersion: one whose row an older version finished meanwhile still lasts: it can be
// ended, ends at its time, holds the locks from before it, and keeps another from starting.
func TestLockdownOlderVersion(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T, length time.Duration) lockEnv {
		t.Helper()
		e := newLockdownEnv(t, false, general, news, forum)
		e.lock(t, forum, "10m")
		e.settle(t)
		e.heard(t)
		e.down(t, length)
		e.olderVersion(t)
		return e.restarted(t)
	}
	t.Run("ended", func(t *testing.T) {
		t.Parallel()
		e := setup(t, 0)
		if got := e.up(t); got != "Lockdown ended. Unlocking 2 channels." {
			t.Errorf("end %q", got)
		}
		e.settleDown(t)
		if l := e.lockRow(t, forum); l.lockdown != 0 {
			t.Errorf("held still: %+v", l)
		}
		e.wantResult(t, ActionLockdownEnd, "done: 2 channels, 2 unlocked")
	})
	t.Run("another", func(t *testing.T) {
		t.Parallel()
		e := setup(t, 0)
		if got := e.down(t, 0); got != "Lockdown running." {
			t.Errorf("start %q", got)
		}
		if l := decode[LockdownStatus](t, e.send(t, change{path: PathLockdown})).Lockdown; l == nil || l.Channels != 2 {
			t.Errorf("card %+v", l)
		}
	})
	t.Run("due", func(t *testing.T) {
		t.Parallel()
		e := setup(t, time.Hour)
		e.settleDown(t)
		e.wantResult(t, ActionLockdown, "running: 2 channels, 2 locked")
		if got := e.state(t, forum); got != lockActive {
			t.Errorf("held lock %q", got)
		}
		e.clock.add(3 * time.Hour)
		e.settleDown(t)
		if r := e.lastOf(t, ActionLockdownEnd); r.source != cases.SourceExpiry || r.state != StateDone || e.state(t, general) != "" || e.state(t, forum) != "" {
			t.Errorf("end %+v, locks %q and %q", r, e.state(t, general), e.state(t, forum))
		}
		if n := e.count(t, `SELECT count(*) FROM mod_channel_actions WHERE action = 'lockdown_end'`); n != 1 {
			t.Errorf("%d ends", n)
		}
	})
	t.Run("beside another", func(t *testing.T) { // which held its locks
		t.Parallel()
		e := setup(t, 0)
		if _, err := e.pool.Exec(t.Context(), `WITH a AS (
			INSERT INTO mod_channel_actions (guild_id, action, moderator_id, source, state, details)
			SELECT guild_id, action, moderator_id, source, 'running', '{"lockdown":{"channels":0}}' FROM mod_channel_actions WHERE action = 'lockdown' RETURNING id)
			UPDATE mod_channel_locks SET lockdown_id = a.id FROM a`); err != nil {
			t.Fatal(err)
		}
		if got := e.up(t); got != "Lockdown ended. Unlocking 0 channels." {
			t.Errorf("end %q", got)
		}
		if got := e.up(t); got != "Lockdown ended. Unlocking 2 channels." {
			t.Errorf("the first one's end %q", got)
		}
		e.settleDown(t)
		if e.state(t, general) != "" || e.state(t, news) != "" {
			t.Error("still locked")
		}
	})
}

// TestLockdownEndHurried: once the bot may unlock again, /lockdown end does at once, whatever the
// channels' next tries are, and says so; a lockdown that runs goes first.
func TestLockdownEndHurried(t *testing.T) {
	t.Parallel()
	e := newLockdownEnv(t, false, general, news, forum)
	e.down(t, 0)
	e.settleDown(t)
	no := refusal(rest.JSONErrorCodeLackPermissionsToPerformAction)
	fail := map[snowflake.ID]error{general: no, news: no, forum: no}
	e.failIn(fail)
	e.up(t)
	for range 8 {
		e.work(t)
		e.clock.add(time.Hour)
	}
	e.work(t)
	clear(fail)
	e.work(t)
	e.wantClosed(t, general)
	if got := e.up(t); got != "Unlocking 3 channels." {
		t.Errorf("end %q", got)
	}
	e.work(t)
	for _, id := range []snowflake.ID{general, news, forum} {
		e.wantOriginal(t, id)
	}
	e.settleDown(t)
	if got := e.up(t); got != "No lockdown." {
		t.Errorf("end %q", got)
	}
	if n := e.count(t, `SELECT count(*) FROM mod_channel_actions WHERE action = 'lockdown_end'`); n != 1 {
		t.Errorf("%d ends", n)
	}
}

// onlyExempt has role alone keep writing in locked channels; 0 for none, as Roles says while the access
// document isn't valid.
type onlyExempt struct {
	scopeChecker
	role snowflake.ID
}

func (o onlyExempt) Roles(scope core.ScopeID) []snowflake.ID {
	if scope != ScopeLockExempt {
		return o.scopeChecker.Roles(scope)
	}
	if o.role == 0 {
		return nil
	}
	return []snowflake.ID{o.role}
}

func (o onlyExempt) In(m core.Member, scope core.ScopeID) bool {
	if scope != ScopeLockExempt {
		return o.scopeChecker.In(m, scope)
	}
	return slices.Contains(m.RoleIDs, o.role)
}
