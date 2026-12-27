package cmdsync

import (
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/disgoorg/disgo/events"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// sameTypes reports whether a and b hold the same types, in any order.
func sameTypes(a, b []reflect.Type) bool {
	key := func(t reflect.Type) string { return t.String() }
	as, bs := slices.Clone(a), slices.Clone(b)
	slices.SortFunc(as, func(x, y reflect.Type) int { return strings.Compare(key(x), key(y)) })
	slices.SortFunc(bs, func(x, y reflect.Type) int { return strings.Compare(key(x), key(y)) })
	return slices.Equal(as, bs)
}

// TestHandlersNeverCallDiscord is the seam test of ADR 0014 §2: with the job not started, every
// event the module subscribes to is handled without a REST call; the registration the wakes ask
// for runs after the window, on the job.
func TestHandlersNeverCallDiscord(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		join := handler[*events.GuildJoin](t, e.m)
		ready := handler[*events.GuildReady](t, e.m)
		leave := handler[*events.GuildLeave](t, e.m)
		// A new subscription fails here until this test sends it.
		subs := &core.Subscriptions{}
		e.m.Listen(subs)
		list := subs.List()
		subscribed := make([]reflect.Type, 0, len(list))
		for _, sub := range list {
			subscribed = append(subscribed, sub.Event)
		}
		sent := []reflect.Type{
			reflect.TypeFor[*events.GuildJoin](), reflect.TypeFor[*events.GuildReady](), reflect.TypeFor[*events.GuildLeave](),
		}
		if !sameTypes(subscribed, sent) {
			t.Fatalf("subscribed to %v, the test sends %v", subscribed, sent)
		}

		done := e.r.Forbid(t)
		if err := join(discordtest.GuildJoin(nil, discordtest.GuildID)); err != nil {
			t.Fatal(err)
		}
		if err := leave(discordtest.GuildLeave(nil, discordtest.GuildID)); err != nil {
			t.Fatal(err)
		}
		if err := ready(discordtest.GuildReady(nil, discordtest.GuildID)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait() // nothing the handlers might have started still runs in the window
		done()

		if e.syncs() != 0 || len(e.m.wake) != 1 {
			t.Fatalf("syncs, wakes = %d, %d; want 0, 1", e.syncs(), len(e.m.wake))
		}
		if st := e.m.State(); st != (State{NotInServer: true}) {
			t.Errorf("State = %+v", st)
		}
		if len(e.logs.At(slog.LevelWarn, "removed from the server")) != 1 {
			t.Errorf("logs = %q", e.logs.All())
		}
		e.startJob(t)
		synctest.Wait()
		if e.syncs() != 1 || len(e.logs.At(slog.LevelInfo, "commands registered")) != 1 {
			t.Errorf("syncs = %d, logs = %q; want one registration", e.syncs(), e.logs.All())
		}
		wantHealth(t, e.health(t), "ok")
	})
}
