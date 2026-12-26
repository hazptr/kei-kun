package mod

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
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
	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// lockHook stands between the locks and the fake Discord: at is asked to make each call, do.
type lockHook struct {
	mu sync.Mutex
	at func(method string, do func() error) error
}

func (h *lockHook) set(at func(method string, do func() error) error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.at = at
}

func (h *lockHook) call(method string, do func() error) error {
	h.mu.Lock()
	at := h.at
	h.mu.Unlock()
	if at == nil {
		return do()
	}
	return at(method, do)
}

type lockREST struct {
	discordREST
	h *lockHook
}

func (r lockREST) GetChannel(id snowflake.ID, opts ...rest.RequestOpt) (c discord.Channel, err error) {
	err = r.h.call(discordtest.MethodGetChannel, func() (err error) { c, err = r.discordREST.GetChannel(id, opts...); return err })
	return c, err
}

func (r lockREST) UpdateChannel(id snowflake.ID, u discord.ChannelUpdate, opts ...rest.RequestOpt) (c discord.Channel, err error) {
	err = r.h.call(discordtest.MethodUpdateChannel, func() (err error) { c, err = r.discordREST.UpdateChannel(id, u, opts...); return err })
	return c, err
}

func (r lockREST) UpdatePermissionOverwrite(ch, id snowflake.ID, u discord.PermissionOverwriteUpdate, opts ...rest.RequestOpt) error {
	return r.h.call(discordtest.MethodUpdatePermissionOverwrite, func() error {
		return r.discordREST.UpdatePermissionOverwrite(ch, id, u, opts...)
	})
}

func (r lockREST) DeletePermissionOverwrite(ch, id snowflake.ID, opts ...rest.RequestOpt) error {
	return r.h.call(discordtest.MethodDeletePermissionOverwrite, func() error {
		return r.discordREST.DeletePermissionOverwrite(ch, id, opts...)
	})
}

func (r lockREST) CreateMessage(ch snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (m *discord.Message, err error) {
	err = r.h.call(discordtest.MethodCreateMessage, func() (err error) { m, err = r.discordREST.CreateMessage(ch, mc, opts...); return err })
	return m, err
}

// isWrite reports whether method changes a channel.
func isWrite(method string) bool {
	return method != discordtest.MethodGetChannel && method != discordtest.MethodCreateMessage
}

// lockEnv is testEnv with a clock, a hook, and Discord holding the test channels, where everyone may
// write. Without live the locks' work waits for work.
type lockEnv struct {
	testEnv
	clock    *clocktest.Clock
	hook     *lockHook
	original map[snowflake.ID][]discord.PermissionOverwrite
}

// lockedText is general as the lock tests have it: some overwrites of each kind.
func lockedText() string {
	o := func(id snowflake.ID, kind int, allow, deny discord.Permissions) string {
		return fmt.Sprintf(`{"id":"%d","type":%d,"allow":"%d","deny":"%d"}`, id, kind, allow, deny)
	}
	return strings.Replace(channelJSON(general), `"permission_overwrites":[]`, `"permission_overwrites":[`+strings.Join([]string{
		o(discordtest.GuildID, 0, links, secret), o(midRole, 0, send|links, public), o(staffRole, 0, 0, inThread|discord.PermissionMentionEveryone),
		o(memberID, 1, send, 0), o(highRole, 0, 0, 0),
	}, ",")+`]`, 1)
}

func newLockEnv(t *testing.T, live bool) lockEnv {
	t.Helper()
	c, h := newClock(), &lockHook{}
	o := envOpts{now: c.Now, rest: func(r discordREST) discordREST { return lockREST{discordREST: r, h: h} }, lockless: !live}
	if !live {
		o.wait = time.Nanosecond
	}
	e := lockEnv{testEnv: newChannelEnv(t, o), clock: c, hook: h, original: map[snowflake.ID][]discord.PermissionOverwrite{}}
	e.client.Caches.AddRole(discord.Role{
		ID: discordtest.GuildID, GuildID: discordtest.GuildID, Permissions: discord.PermissionConnect | view | lockPermissions,
	})
	e.client.Caches.AddMember(discord.Member{
		User: discord.User{ID: staffID, Username: callerName}, GuildID: discordtest.GuildID, RoleIDs: []snowflake.ID{staffRole},
	})
	for _, id := range []snowflake.ID{general, noManage, noView, forum, media, news, voice, stage, botShut, noThreads, thread, private, privateShut, threadOld} {
		data := channelJSON(id)
		if id == general {
			data = lockedText()
			e.cacheChannel(data)
		}
		if err := e.rest.SetChannel(data); err != nil {
			t.Fatal(err)
		}
		e.original[id] = e.rest.Overwrites(id)
	}
	return e
}

// restarted is e after a restart, as lockLoop starts.
func (e lockEnv) restarted(t *testing.T) lockEnv {
	t.Helper()
	e.testEnv = e.testEnv.restarted()
	e.mod.purgeWait = time.Nanosecond
	if err := doubtLocks(t.Context(), e.pool, discordtest.GuildID, e.clock.Now().Add(unsureFor)); err != nil {
		t.Fatal(err)
	}
	return e
}

// lock and unlock run the commands' cores by staff, and return the answer.
func (e lockEnv) lock(t *testing.T, id snowflake.ID, forText string) string {
	t.Helper()
	prep, r, err := e.mod.prepareLock(staff(), e.place(t, id), forText, "raid")
	return e.answered(t, prep, r, err)
}

func (e lockEnv) unlock(t *testing.T, id snowflake.ID) string {
	t.Helper()
	prep, r, err := e.mod.prepareUnlock(staff(), e.place(t, id))
	return e.answered(t, prep, r, err)
}

func (e lockEnv) answered(t *testing.T, prep Prepared, r core.Msg, err error) string {
	t.Helper()
	var out Outcome
	if err == nil && !refused(r) {
		out, r, err = prep.Run(t.Context())
	}
	switch {
	case err != nil:
		t.Fatal(err)
	case refused(r):
		return r.English()
	}
	return out.Answer().English()
}

// work does what is due now, as the feeder and the queue would, and returns how many items that was.
func (e lockEnv) work(t *testing.T) (n int) {
	t.Helper()
	ctx := t.Context()
	if err := e.mod.endLocks(ctx); err != nil {
		t.Fatal(err)
	}
	for ; ; n++ {
		due, err := dueLocks(ctx, e.pool, discordtest.GuildID, nil, 1, e.clock.Now())
		if err != nil || n == 600 {
			t.Fatalf("work %d: %v", n, err)
		}
		if len(due) == 0 {
			return n
		}
		if err = e.mod.workLock(ctx, due[0]); err != nil {
			t.Fatal(err)
		}
	}
}

// settle works until no lock is on its way, a minute at a time.
func (e lockEnv) settle(t *testing.T) {
	t.Helper()
	for range 300 {
		e.work(t)
		if n := e.count(t, `SELECT count(*) FROM mod_channel_locks WHERE state IN ('applying', 'lifting')`); n == 0 {
			if n = e.count(t, `SELECT count(*) FROM mod_channel_actions WHERE state = 'running'`); n != 0 {
				t.Errorf("%d actions still running: %+v", n, e.actionRows(t))
			}
			return
		}
		e.clock.Advance(time.Minute)
	}
	t.Fatal("never settles")
}

func (e lockEnv) count(t *testing.T, sql string) (n int) {
	t.Helper()
	if err := e.pool.QueryRow(t.Context(), sql).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// state is id's lock's; "" for none.
func (e lockEnv) state(t *testing.T, id snowflake.ID) string {
	t.Helper()
	l, _, err := getLock(t.Context(), e.pool, discordtest.GuildID, id)
	if err != nil {
		t.Fatal(err)
	}
	return l.state
}

// wantOriginal checks that id has no lock and is as it was.
func (e lockEnv) wantOriginal(t *testing.T, id snowflake.ID) {
	t.Helper()
	if got := e.rest.Overwrites(id); !slices.Equal(got, e.original[id]) {
		t.Errorf("overwrites %+v, want the ones before %+v", got, e.original[id])
	}
	if locked, _ := e.rest.Thread(id); locked {
		t.Error("thread still locked")
	}
	if s := e.state(t, id); s != "" {
		t.Errorf("lock %s", s)
	}
}

// wantLocked checks that id is locked, for all but staff and the bot, and that unlocking it then
// gives back what was there.
func (e lockEnv) wantLocked(t *testing.T, id snowflake.ID) {
	t.Helper()
	if s := e.state(t, id); s != lockActive {
		t.Errorf("lock %q", s)
	}
	if locked, _ := e.threadOr(id); id == thread && !locked {
		t.Error("thread not locked")
	}
	if id != thread {
		e.wantClosed(t, id)
	}
	e.hook.set(nil)
	if got := e.unlock(t, id); got != "Queued." {
		t.Errorf("unlock %q", got)
	}
	e.settle(t)
	e.wantOriginal(t, id)
}

// wantClosed checks that only staff may write in id.
func (e lockEnv) wantClosed(t *testing.T, id snowflake.ID) {
	t.Helper()
	for _, r := range [][]snowflake.ID{nil, {midRole}, {highRole}, {midRole, highRole}} {
		if p := e.may(t, id, r...); p != 0 {
			t.Errorf("roles %v may %v", r, p)
		}
	}
	if p := e.may(t, id, staffRole); id == general && p != send|public|inThread {
		t.Errorf("staff may %v, want what anyone could before", p)
	}
}

// may are the lock's permissions a member with roles has in id, as Discord has it.
func (e lockEnv) may(t *testing.T, id snowflake.ID, roles ...snowflake.ID) discord.Permissions {
	t.Helper()
	c, err := e.rest.GetChannel(id)
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := c.(discord.GuildChannel)
	m := discord.Member{User: discord.User{ID: 77}, GuildID: discordtest.GuildID, RoleIDs: roles}
	return e.client.Caches.MemberPermissionsInChannel(ch, m) & lockPermissions
}

// notices are what the channel id was told.
func (e lockEnv) notices(id snowflake.ID) []string {
	var out []string
	for _, c := range e.rest.Created() {
		if c.ChannelID == id {
			out = append(out, c.Message.Content)
		}
	}
	return out
}

// lockOps are the works the stop, answer and command tests come between: each with what must be
// there once everything has settled.
func lockOps() []lockOp {
	return []lockOp{
		{name: "lock", op: func(t *testing.T, e lockEnv) { t.Helper(); e.lock(t, general, ""); e.work(t) }, ch: general, locked: true},
		{
			name: "unlock", setup: func(t *testing.T, e lockEnv) { t.Helper(); e.lock(t, general, ""); e.settle(t) },
			op: func(t *testing.T, e lockEnv) { t.Helper(); e.unlock(t, general); e.work(t) }, ch: general,
		},
		{
			name: "end", setup: func(t *testing.T, e lockEnv) {
				t.Helper()
				e.lock(t, general, "1h")
				e.settle(t)
				e.clock.Advance(time.Hour)
			},
			op: func(t *testing.T, e lockEnv) { t.Helper(); e.work(t) }, ch: general,
		},
		{
			name: "refused", setup: func(t *testing.T, e lockEnv) {
				t.Helper()
				e.rest.FailWhere(discordtest.MethodUpdatePermissionOverwrite, refusal(rest.JSONErrorCodeLackPermissionsToPerformAction),
					func(c discordtest.Call) bool { return c.UserID == discordtest.GuildID })
			},
			op: func(t *testing.T, e lockEnv) { t.Helper(); e.lock(t, general, ""); e.work(t) }, ch: general,
		},
		{
			name: "relock halfway through an unlock", setup: func(t *testing.T, e lockEnv) {
				t.Helper()
				e.lock(t, general, "")
				e.settle(t)
				e.unlock(t, general)
				e.failFrom(2, errors.New("connection reset"))
				e.work(t)
				e.hook.set(nil)
			},
			op: func(t *testing.T, e lockEnv) { t.Helper(); e.lock(t, general, ""); e.work(t) }, ch: general, locked: true,
		},
		{name: "lock a thread", op: func(t *testing.T, e lockEnv) { t.Helper(); e.lock(t, thread, ""); e.work(t) }, ch: thread, locked: true},
		{
			name: "unlock an archived thread", setup: func(t *testing.T, e lockEnv) {
				t.Helper()
				e.lock(t, thread, "")
				e.settle(t)
				e.rest.SetThread(thread, true, true)
			},
			op: func(t *testing.T, e lockEnv) { t.Helper(); e.unlock(t, thread); e.work(t) }, ch: thread,
		},
	}
}

type lockOp struct {
	name   string
	setup  func(t *testing.T, e lockEnv)
	op     func(t *testing.T, e lockEnv)
	ch     snowflake.ID
	locked bool
}

func (o lockOp) start(t *testing.T) lockEnv {
	t.Helper()
	e := newLockEnv(t, false)
	if o.setup != nil {
		o.setup(t, e)
	}
	return e
}

func (o lockOp) check(t *testing.T, e lockEnv) {
	t.Helper()
	if o.locked {
		e.wantLocked(t, o.ch)
	} else {
		e.wantOriginal(t, o.ch)
	}
}

// failFrom has every change from the n-th on (from 0) fail with err, unmade.
func (e lockEnv) failFrom(n int, err error) {
	writes := 0
	e.hook.set(func(method string, do func() error) error {
		if !isWrite(method) {
			return do()
		}
		writes++
		if writes > n {
			return err
		}
		return do()
	})
}

// forEachCall runs o once for each call it makes of Discord, that match accepts, with at in its place.
func (o lockOp) forEachCall(t *testing.T, match func(method string) bool, name string,
	at func(t *testing.T, e lockEnv, do func() error) error, then func(t *testing.T, e lockEnv),
) {
	t.Helper()
	testdb.Need(t)
	for n := range 100 {
		reached := ""
		t.Run(fmt.Sprintf("%s/%s/%d", o.name, name, n), func(t *testing.T) {
			e := o.start(t)
			i := -1
			e.hook.set(func(method string, do func() error) error {
				if match == nil || match(method) {
					i++
				}
				if i != n || reached != "" {
					return do()
				}
				reached = method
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
			if reached != "" {
				then(t, e)
			}
		})
		if reached == "" {
			if n == 0 {
				t.Errorf("%s makes no call", o.name)
			}
			return
		}
	}
}

// TestLockStops: every change of a lock's state (ADR 0025 §7) stopped before and after each call of Discord:
// after a restart the work ends as it would have, and unlocking gives back what was there.
func TestLockStops(t *testing.T) {
	t.Parallel()
	for _, o := range lockOps() {
		t.Run(o.name, func(t *testing.T) {
			t.Parallel()
			settle := func(t *testing.T, e lockEnv) {
				t.Helper()
				e.hook.set(nil)
				e = e.restarted(t)
				e.settle(t)
				o.check(t, e)
			}
			o.forEachCall(t, nil, "before", func(*testing.T, lockEnv, func() error) error {
				panic(crash{}) //nolint:forbidigo // the stop
			}, settle)
			o.forEachCall(t, nil, "after", func(_ *testing.T, _ lockEnv, do func() error) error {
				_ = do()
				panic(crash{}) //nolint:forbidigo // the stop
			}, settle)
		})
	}
}

// TestLockNoAnswer: any call that fails, though carried out or not, is tried again, and never gives
// the lock up.
func TestLockNoAnswer(t *testing.T) {
	t.Parallel()
	for _, o := range lockOps() {
		for _, tt := range []struct {
			name string
			err  error
			made bool
		}{
			{"no answer", errors.New("connection reset"), false},
			{"no answer, made", errors.New("connection reset"), true},
			{"rate limited", discordtest.RESTError(http.StatusTooManyRequests, 0), false},
			{"server error", discordtest.RESTError(http.StatusBadGateway, 0), false},
		} {
			t.Run(o.name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				o.forEachCall(t, nil, "", func(_ *testing.T, _ lockEnv, do func() error) error {
					if tt.made {
						_ = do()
					}
					return tt.err
				}, func(t *testing.T, e lockEnv) {
					t.Helper()
					e.hook.set(nil)
					e.settle(t)
					o.check(t, e)
				})
			})
		}
	}
}

// TestLockLate: a change whose answer never came, or that was under way as the bot was killed, is
// carried out half a minute later, with the opposite asked for at once or not. What was asked for
// last is what is there in the end.
func TestLockLate(t *testing.T) {
	t.Parallel()
	for _, o := range lockOps() {
		if o.name == "refused" { // its changes are other operations' too
			continue
		}
		for _, killed := range []bool{false, true} {
			for _, turned := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/killed %t/turned %t", o.name, killed, turned), func(t *testing.T) {
					t.Parallel()
					var late func() error
					o.forEachCall(t, isWrite, "", func(_ *testing.T, _ lockEnv, do func() error) error {
						late = do
						if killed {
							panic(crash{}) //nolint:forbidigo // the stop
						}
						return errors.New("connection reset")
					}, func(t *testing.T, e lockEnv) {
						t.Helper()
						e.hook.set(nil)
						if killed {
							e = e.restarted(t)
						}
						want := o
						if turned {
							want.locked = !o.locked
							if o.locked {
								e.unlock(t, o.ch)
							} else if _, archived := e.rest.Thread(o.ch); archived { // a lock is refused there
								return
							} else {
								e.lock(t, o.ch, "")
							}
						}
						e.work(t)
						e.clock.Advance(unsureFor / 2)
						e.work(t)
						_ = late()
						e.settle(t)
						want.check(t, e)
					})
				})
			}
		}
	}
}

// TestLockTurned: each command, coming at each call of an operation's work, has the last word; the
// one it replaces says so.
func TestLockTurned(t *testing.T) {
	t.Parallel()
	for _, o := range lockOps() {
		if o.name == "unlock an archived thread" || o.name == "refused" {
			continue
		}
		for _, command := range []string{ActionLock, ActionUnlock} {
			t.Run(o.name+"/"+command, func(t *testing.T) {
				t.Parallel()
				var answer, was string
				o.forEachCall(t, nil, "", func(t *testing.T, e lockEnv, do func() error) error {
					t.Helper()
					was = e.state(t, o.ch)
					if command == ActionLock {
						answer = e.lock(t, o.ch, "")
					} else {
						answer = e.unlock(t, o.ch)
					}
					return do()
				}, func(t *testing.T, e lockEnv) {
					t.Helper()
					e.settle(t)
					want := map[string]string{
						"lock " + lockApplying: "Lock end changed.", "lock " + lockActive: "Queued.", "lock " + lockLifting: "Queued.",
						"lock ": "Queued.", "unlock " + lockApplying: "Queued.", "unlock " + lockActive: "Queued.",
						"unlock " + lockLifting: "Unlocking.", "unlock ": "No lock.",
					}[command+" "+was]
					if answer != want {
						t.Errorf("%s while %q: %q, want %q", command, was, answer, want)
					}
					then := o
					then.locked = command == ActionLock
					then.check(t, e)
				})
			})
		}
	}
}

// TestLockEdits: someone else's edit of another permission or another role, at any call of the lock's
// and the unlock's work, stays, and all else is put back.
func TestLockEdits(t *testing.T) {
	t.Parallel()
	for _, o := range lockOps() {
		if o.ch != general {
			continue
		}
		t.Run(o.name, func(t *testing.T) {
			t.Parallel()
			o.forEachCall(t, func(m string) bool { return m == discordtest.MethodGetChannel }, "", func(_ *testing.T, e lockEnv, do func() error) error {
				edited := false
				for _, w := range e.rest.Overwrites(general) {
					if r, ok := w.(discord.RolePermissionOverwrite); ok && r.RoleID == midRole {
						r.Deny |= discord.PermissionAddReactions
						e.rest.SetOverwrite(general, r)
						edited = true
					}
				}
				if !edited {
					return errors.New("no overwrite to edit")
				}
				e.rest.SetOverwrite(general, discord.RolePermissionOverwrite{RoleID: bareMod, Allow: links})
				return do()
			}, func(t *testing.T, e lockEnv) {
				t.Helper()
				e.settle(t)
				if o.locked {
					e.hook.set(nil)
					e.unlock(t, general)
					e.settle(t)
				}
				want := make([]discord.PermissionOverwrite, 0, len(e.original[general])+1)
				for _, w := range e.original[general] {
					if r, ok := w.(discord.RolePermissionOverwrite); ok && r.RoleID == midRole {
						r.Deny |= discord.PermissionAddReactions
						w = r
					}
					want = append(want, w)
				}
				want = append(want, discord.RolePermissionOverwrite{RoleID: bareMod, Allow: links})
				slices.SortFunc(want, func(a, b discord.PermissionOverwrite) int { return int(int64(a.ID()) - int64(b.ID())) })
				if got := e.rest.Overwrites(general); !reflect.DeepEqual(got, want) {
					t.Errorf("overwrites %+v, want %+v", got, want)
				}
			})
		})
	}
}

// TestLockGone: the channel, or a role of the plan, deleted at any call: the work ends.
func TestLockGone(t *testing.T) {
	t.Parallel()
	for _, o := range lockOps() {
		if o.name == "refused" {
			continue
		}
		t.Run(o.name, func(t *testing.T) {
			t.Parallel()
			o.forEachCall(t, func(m string) bool { return m != discordtest.MethodCreateMessage }, "channel", func(_ *testing.T, e lockEnv, do func() error) error {
				e.rest.RemoveChannel(o.ch)
				return do()
			}, func(t *testing.T, e lockEnv) {
				t.Helper()
				e.settle(t)
				if s := e.state(t, o.ch); s != "" {
					t.Errorf("lock %s", s)
				}
				if r := e.actionRows(t)[0]; r.state != StateFailed || r.details.Cause != string(causeUnknownChannel) {
					t.Errorf("row %+v", r)
				}
			})
			if o.ch != general {
				return
			}
			o.forEachCall(t, func(m string) bool { return m == discordtest.MethodGetChannel }, "role", func(_ *testing.T, e lockEnv, do func() error) error {
				err := do() // the bot reads it once more
				e.rest.DropOverwrite(general, midRole)
				e.rest.FailWhere(discordtest.MethodUpdatePermissionOverwrite, discordtest.RESTError(http.StatusNotFound, rest.JSONErrorCodeUnknownRole),
					func(c discordtest.Call) bool { return c.UserID == midRole })
				return err
			}, func(t *testing.T, e lockEnv) {
				t.Helper()
				e.settle(t)
				if s := e.state(t, general); o.locked && s != lockActive {
					t.Errorf("lock %q: the deleted role ended it", s)
				}
				if o.locked {
					e.hook.set(nil)
					e.unlock(t, general)
					e.settle(t)
				}
				want := slices.DeleteFunc(slices.Clone(e.original[general]), func(w discord.PermissionOverwrite) bool { return w.ID() == midRole })
				if got := e.rest.Overwrites(general); !reflect.DeepEqual(got, want) {
					t.Errorf("overwrites %+v, want %+v", got, want)
				}
			})
		})
	}
}

// TestLockRefused: only a refusal gives a lock up; it says why, and what was changed is put back. A
// lift that is refused is tried again until it works, each time later.
func TestLockRefused(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	no := refusal(rest.JSONErrorCodeLackPermissionsToPerformAction)
	e.failFrom(2, no)
	e.lock(t, general, "")
	e.work(t) // the lock, then its lift, which has to change two overwrites and can't
	if s := e.state(t, general); s != lockLifting {
		t.Fatalf("lock %q", s)
	}
	if r := e.row(t); r.state != StateFailed || r.details.Cause != string(causePermissions) || r.finishedAt == nil {
		t.Errorf("row %+v", r)
	}
	if got := e.notices(general); got != nil {
		t.Errorf("told %q", got)
	}
	waits := make([]time.Duration, 0, 9)
	for range cap(waits) {
		var next time.Time
		if err := e.pool.QueryRow(context.Background(), `SELECT next_try_at FROM mod_channel_locks`).Scan(&next); err != nil {
			t.Fatal(err)
		}
		waits = append(waits, next.Sub(e.clock.Now()))
		e.clock.Advance(next.Sub(e.clock.Now()))
		if n := e.work(t); n != 1 {
			t.Fatalf("%d tries", n)
		}
	}
	const m = time.Minute
	if want := []time.Duration{m, 2 * m, 4 * m, 8 * m, 16 * m, 32 * m, 60 * m, 60 * m, 60 * m}; !slices.Equal(waits, want) {
		t.Errorf("waits %v, want %v", waits, want)
	}
	h := e.mod.Health(t.Context())
	if h.Worst() != core.StateDegraded || healthtest.Problems(&h) != "1 channel couldn't be unlocked: missing permissions. The bot keeps trying" ||
		healthtest.Figure(&h, "Locked channels") != "1" {
		t.Errorf("health %+v", h)
	}
	e.hook.set(nil)
	if got := e.unlock(t, general); got != "Unlocking." {
		t.Errorf("unlock %q", got)
	}
	if n := e.work(t); n != 1 {
		t.Errorf("asked again: %d tries, want one at once", n)
	}
	e.wantOriginal(t, general)
}

// TestLockAlready: a channel only staff write in stays as it is, and so does a thread locked before.
func TestLockAlready(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	e.rest.SetThread(thread, true, false)
	e.rest.SetOverwrite(news, discord.RolePermissionOverwrite{RoleID: discordtest.GuildID, Deny: lockPermissions})
	for _, id := range []snowflake.ID{thread, news} {
		was := e.rest.Overwrites(id)
		e.lock(t, id, "")
		e.settle(t)
		if s := e.state(t, id); s != "" {
			t.Errorf("lock %s", s)
		}
		if locked, _ := e.threadOr(id); id == thread && !locked || !reflect.DeepEqual(e.rest.Overwrites(id), was) || e.notices(id) != nil {
			t.Errorf("%d changed, told %q", id, e.notices(id))
		}
		if r := e.actionRows(t)[0]; lockOutcome(r).Answer().English() != "Already locked." {
			t.Errorf("row %+v", r)
		}
	}
}

func (e lockEnv) threadOr(id snowflake.ID) (locked, archived bool) {
	if id == thread {
		return e.rest.Thread(id)
	}
	return false, false
}

// TestLockLateReplaced: a change under way as the opposite is asked for, whose answer never comes, is
// carried out after the opposite's work looked done.
func TestLockLateReplaced(t *testing.T) {
	t.Parallel()
	for _, o := range lockOps()[:2] { // lock and unlock
		t.Run(o.name, func(t *testing.T) {
			t.Parallel()
			var late func() error
			o.forEachCall(t, isWrite, "", func(t *testing.T, e lockEnv, do func() error) error {
				t.Helper()
				late = do
				if o.locked {
					e.unlock(t, o.ch)
				} else {
					e.lock(t, o.ch, "")
				}
				return errors.New("connection reset")
			}, func(t *testing.T, e lockEnv) {
				t.Helper()
				e.hook.set(nil)
				e.work(t)
				_ = late()
				e.settle(t)
				want := o
				want.locked = !o.locked
				want.check(t, e)
			})
		})
	}
}

// TestLockUnmade: an unlock before the lock's plan is stored: nothing is changed, and the channel isn't
// told.
func TestLockUnmade(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	e.lock(t, general, "")
	writes := 0
	e.hook.set(func(method string, do func() error) error {
		if isWrite(method) {
			writes++
		} else if e.state(t, general) == lockApplying {
			e.unlock(t, general)
		}
		return do()
	})
	e.settle(t)
	if got := e.notices(general); writes != 0 || got != nil {
		t.Errorf("%d writes, told %q", writes, got)
	}
	e.wantOriginal(t, general)
}

// TestLockRaced: someone else deletes the lock's overwrite between the read and its delete: done.
func TestLockRaced(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	e.lock(t, news, "")
	e.settle(t)
	e.unlock(t, news)
	e.hook.set(func(method string, do func() error) error {
		if method == discordtest.MethodDeletePermissionOverwrite {
			_ = do()
		}
		return do()
	})
	e.work(t)
	if r := e.actionRows(t)[0]; r.state != StateDone {
		t.Errorf("row %+v", r)
	}
	e.wantOriginal(t, news)
}

// TestLockNotTaken: a change Discord confirms and doesn't show is tried once per attempt.
func TestLockNotTaken(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	writes := 0
	e.hook.set(func(method string, do func() error) error {
		if isWrite(method) {
			writes++
			return nil
		}
		return do()
	})
	e.lock(t, general, "")
	e.work(t)
	if s := e.state(t, general); writes != 1 || s != lockApplying {
		t.Errorf("%d writes, lock %q", writes, s)
	}
	e.hook.set(nil)
	e.settle(t)
	e.wantLocked(t, general)
}

// TestLockShutdown: work the bot's stop cuts short is no failed attempt, and goes on at the next
// start.
func TestLockShutdown(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	e.lock(t, general, "")
	ctx, cancel := context.WithCancel(t.Context())
	e.hook.set(func(method string, do func() error) error {
		if isWrite(method) {
			cancel()
			return ctx.Err()
		}
		return do()
	})
	if err := e.mod.workLock(ctx, general); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM mod_channel_locks WHERE attempts = 0 AND last_error IS NULL AND unsure_until IS NOT NULL`); n != 1 {
		t.Error("the stop counts as an attempt, or leaves no doubt")
	}
	e.hook.set(nil)
	e = e.restarted(t)
	e.settle(t)
	e.wantLocked(t, general)
}

// TestLockWaitsForServer: before the bot knows itself and the server's roles nothing is planned.
func TestLockWaitsForServer(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	e.lock(t, general, "")
	if !e.mod.knowsServer() {
		t.Error("everything cached: not known")
	}
	e.client.Caches.RemoveRole(discordtest.GuildID, botRole)
	if e.mod.knowsServer() {
		t.Error("without the bot's role: known")
	}
	e.client.Caches.RemoveMember(discordtest.GuildID, discordtest.SelfID)
	if e.mod.knowsServer() {
		t.Error("without the bot: known")
	}
	ctx, cancel := context.WithCancel(t.Context())
	asked := false
	e.mod.self = identityFunc(func() snowflake.ID { asked = true; cancel(); return 0 })
	if err := e.mod.lockLoop(ctx); err != nil || !asked {
		t.Errorf("loop: %v, asked %t", err, asked)
	}
	if got := e.mod.locking.taken(); len(got) != 0 {
		t.Errorf("queued %v", got)
	}
}

type identityFunc func() snowflake.ID

func (f identityFunc) ID() snowflake.ID { return f() }

// TestLockEndsUnmade: a timed lock Discord doesn't take ends at its end all the same, its action
// replaced, and is tried again no later than that.
func TestLockEndsUnmade(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	e.failFrom(3, errors.New("connection reset")) // everyone is denied already
	e.lock(t, general, "10m")
	for range 10 {
		e.work(t)
		var next, end time.Time
		if err := e.pool.QueryRow(t.Context(), `SELECT next_try_at, ends_at FROM mod_channel_locks`).Scan(&next, &end); err != nil {
			t.Fatal(err)
		}
		if next.After(end) {
			t.Errorf("tried again at %v, after the end %v", next, end)
		}
		e.clock.Advance(time.Minute)
	}
	e.hook.set(nil)
	e.work(t)
	e.clock.Advance(unsureFor)
	e.work(t)
	e.wantOriginal(t, general)
	rows := e.actionRows(t)
	if len(rows) != 2 || rows[0].source != cases.SourceExpiry || rows[0].state != StateDone || rows[1].state != StateInterrupted ||
		rows[1].details.Cause != string(causeReplaced) {
		t.Errorf("rows %+v", rows)
	}
	if posts := strings.Join(e.modPosts(t), "\n"); !strings.Contains(posts, "Result: Replaced by a later action") {
		t.Errorf("posts %s", posts)
	}
}

// TestLockTellsFailing: an unlock, and the rollback of a refused lock, that Discord keeps refusing go
// on; the third failure in a row is posted, once, and health says why.
func TestLockTellsFailing(t *testing.T) {
	t.Parallel()
	for _, rollback := range []bool{false, true} {
		t.Run(fmt.Sprintf("rollback %t", rollback), func(t *testing.T) {
			t.Parallel()
			e := newLockEnv(t, false)
			writes := 0
			if rollback {
				writes = 3
			}
			e.lock(t, general, "")
			if !rollback {
				e.settle(t)
				e.unlock(t, general)
			}
			e.failFrom(writes, refusal(rest.JSONErrorCodeLackPermissionsToPerformAction))
			const line = "Unlock failing: <#1215000000000000101>, missing permissions."
			for i := range 6 {
				e.work(t)
				if got, want := e.lines(t, line), min(1, (i+1)/failingAfter); got != want {
					t.Errorf("after %d failures: %d lines, want %d", i+1, got, want)
				}
				e.clock.Advance(time.Hour)
			}
			if h := e.mod.Health(t.Context()); healthtest.Problems(&h) != "1 channel couldn't be unlocked: missing permissions. The bot keeps trying" {
				t.Errorf("health %q", healthtest.Problems(&h))
			}
			e.hook.set(nil)
			e.settle(t)
			e.wantOriginal(t, general)
		})
	}
}

// lines is how often the mod log was told line.
func (e lockEnv) lines(t *testing.T, line string) (n int) {
	t.Helper()
	e.posts.Flush(t.Context())
	for _, c := range e.rest.Created() {
		if c.ChannelID != modLog {
			continue
		}
		n += strings.Count(c.Message.Content, line)
		for i := range c.Message.Embeds {
			n += strings.Count(c.Message.Embeds[i].Description, line)
		}
	}
	return n
}

// TestLockCauseKept: a running row says why its last attempt failed until it is over.
func TestLockCauseKept(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	e.failFrom(0, errors.New("connection reset"))
	e.lock(t, general, "")
	e.work(t)
	id := strconv.FormatInt(e.row(t).id, 10)
	get := func() ChannelAction {
		return decode[ChannelAction](t, e.send(t, change{path: PathChannelAction, value: id}))
	}
	if a := get(); a.State != StateRunning || a.Cause != string(causeNoAnswer) {
		t.Errorf("failing: %+v", a)
	}
	e.hook.set(nil)
	e.settle(t)
	if a := get(); a.State != StateDone || a.Cause != "" {
		t.Errorf("done: %+v", a)
	}
}

// TestLockUnlockWhileFailing: /unlock during an attempt at the unlock that fails has the next come at
// once, not after that attempt's wait.
func TestLockUnlockWhileFailing(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	e.lock(t, general, "")
	e.settle(t)
	e.unlock(t, general)
	asked := false
	e.hook.set(func(method string, do func() error) error {
		if !isWrite(method) || asked {
			return do()
		}
		asked = true
		e.clock.Advance(time.Second)
		if got := e.unlock(t, general); got != "Unlocking." {
			t.Errorf("unlock %q", got)
		}
		return refusal(rest.JSONErrorCodeLackPermissionsToPerformAction)
	})
	e.work(t)
	e.wantOriginal(t, general)
}

// TestLockPanic: an attempt that panics leaves its channel free for the next.
func TestLockPanic(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	e.lock(t, general, "")
	e.hook.set(func(string, func() error) error { panic(crash{}) }) //nolint:forbidigo // the panic
	e.mod.locking.take(general)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("no panic")
			}
		}()
		_ = e.mod.lockItem(t.Context(), general)
	}()
	if got := e.mod.locking.taken(); len(got) != 0 {
		t.Errorf("busy %v", got)
	}
}

// TestSceneDuringRefill: a lock planned while the server's GUILD_CREATE is handled again knows every
// role, so none exempt is shut out, and a lockdown finds every channel.
func TestSceneDuringRefill(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	c := e.client.Caches
	channels := func() (n int) {
		for range c.ChannelsForGuild(discordtest.GuildID) {
			n++
		}
		return n
	}
	whole, err := e.mod.serverScene()
	if err != nil {
		t.Fatal(err)
	}
	all := channels()
	discordtest.Refill(c, discordtest.Snapshot(c), func() {
		s, err := e.mod.serverScene()
		if err != nil || len(s.roles) != len(whole.roles) {
			t.Errorf("%d roles, %v; want %d", len(s.roles), err, len(whole.roles))
		}
		if n := channels(); n != all {
			t.Errorf("%d channels, want %d", n, all)
		}
	})
}
