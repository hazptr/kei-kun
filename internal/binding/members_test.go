package binding_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/gwext"
)

const listGuild = discordtest.GuildID

// listGateway takes the member requests disgo sends; err fails them.
type listGateway struct {
	gateway.Gateway
	mu     sync.Mutex
	err    error
	nonces []string
}

func (g *listGateway) fail(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.err = err
}

// sent is the requests' nonces.
func (g *listGateway) sent() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.nonces)
}

func (*listGateway) Intents() gateway.Intents {
	return gateway.IntentGuilds | gateway.IntentGuildMembers
}
func (*listGateway) ShardID() int { return 0 }

func (g *listGateway) Send(_ context.Context, _ gateway.Opcode, d gateway.MessageData) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.err != nil {
		return g.err
	}
	if m, ok := d.(gateway.MessageDataRequestGuildMembers); ok {
		g.nonces = append(g.nonces, m.Nonce)
	}
	return nil
}

// listBot is the guard on disgo's own client: its handlers, caches and member requests, over a gateway
// the test plays.
type listBot struct {
	*env
	t      *testing.T
	client *bot.Client
	gw     *listGateway
	parts  map[int]int // sent per request
	leaves int         // GuildMemberLeave events dispatched
}

func newListBot(t *testing.T) *listBot {
	t.Helper()
	b := &listBot{parts: map[int]int{}, env: newEnv(t, listGuild), t: t, gw: &listGateway{}, client: discordtest.Client(&discordtest.Rest{})}
	b.client.Gateway = b.gw
	b.client.EventManager = bot.NewEventManager(b.client, bot.WithGatewayHandlers(gwext.Handlers()))
	b.client.MemberChunkingManager = bot.NewMemberChunkingManager(b.client, slog.New(slog.DiscardHandler), nil)
	g, err := binding.NewGuard(binding.GuardDeps{
		Log: slog.New(b.logs), Bound: listGuild, Store: b.store, Check: b.check,
		Rest: b.rest, Caches: b.client.Caches, Members: b.client.MemberChunkingManager,
	})
	if err != nil {
		t.Fatal(err)
	}
	b.g = g
	b.client.AddEventListeners(g, bot.NewListenerFunc(func(*events.GuildMemberLeave) { b.leaves++ }))
	j := b.start(t)
	t.Cleanup(func() {
		for i := range b.gw.sent() { // disgo waits for an unanswered one for good
			b.part(i, b.parts[i]+1)
		}
		_ = j.stop()
	})
	return b
}

func (b *listBot) event(typ gateway.EventType, d gateway.EventData) {
	b.client.EventManager.HandleGatewayEvent(b.gw, typ, 1, d)
}

func (b *listBot) ready() {
	b.event(gateway.EventTypeReady, gateway.EventReady{
		User: discord.OAuth2User{User: discord.User{ID: discordtest.SelfID}}, Guilds: []discord.UnavailableGuild{{ID: listGuild}},
	})
}

// create sends the server, with members members and the bot.
func (b *listBot) create(members int) {
	g := guild(listGuild, t0)
	g.MemberCount = members + 1
	b.event(gateway.EventTypeGuildCreate, gateway.EventGuildCreate{GatewayGuild: discord.GatewayGuild{CacheGuild: g}})
	synctest.Wait()
}

// session is a new gateway session, up to the member request.
func (b *listBot) session(members int) {
	b.ready()
	b.create(members)
}

func listMember(id snowflake.ID) discord.Member {
	return discord.Member{User: discord.User{ID: id}, GuildID: listGuild}
}

func (b *listBot) join(id snowflake.ID) {
	b.event(gateway.EventTypeGuildMemberAdd, gateway.EventGuildMemberAdd{Member: listMember(id)})
}

func (b *listBot) leave(id snowflake.ID) {
	b.event(gateway.EventTypeGuildMemberRemove, gateway.EventGuildMemberRemove{GuildID: listGuild, User: discord.User{ID: id}})
}

func (b *listBot) outage() {
	b.event(gateway.EventTypeGuildDelete, gateway.EventGuildDelete{UnavailableGuild: discord.UnavailableGuild{ID: listGuild, Unavailable: true}})
}

// part answers the member request made as the request-th (from 0) with the next of count parts. The
// bot is in the first.
func (b *listBot) part(request, count int, ids ...snowflake.ID) {
	b.t.Helper()
	if b.parts[request] == 0 {
		ids = append([]snowflake.ID{discordtest.SelfID}, ids...)
	}
	b.partAt(request, b.parts[request], count, ids...)
}

// partAt is part with the index, and without the bot.
func (b *listBot) partAt(request, index, count int, ids ...snowflake.ID) {
	b.t.Helper()
	nonces := b.gw.sent()
	if request >= len(nonces) {
		b.t.Fatalf("%d member requests, want more than %d", len(nonces), request)
	}
	e := gateway.EventGuildMembersChunk{GuildID: listGuild, ChunkIndex: index, ChunkCount: count, Nonce: nonces[request]}
	for _, id := range ids {
		e.Members = append(e.Members, listMember(id))
	}
	b.parts[request]++
	b.event(gateway.EventTypeGuildMembersChunk, e)
}

// cached is the cached members but the bot, which has to be.
func (b *listBot) cached() []snowflake.ID {
	var ids []snowflake.ID
	for m := range b.client.Caches.Members(listGuild) {
		ids = append(ids, m.User.ID)
	}
	slices.Sort(ids)
	i, ok := slices.BinarySearch(ids, discordtest.SelfID)
	if !ok {
		b.t.Error("the bot isn't cached")
		return ids
	}
	return slices.Delete(ids, i, i+1)
}

// TestMemberList: what the cache holds after a session was lost with members 1, 2 and 3 cached.
func TestMemberList(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		then     func(b *listBot)
		want     []snowflake.ID
		listed   bool
		requests int // with the first session's
		leaves   int
	}{
		{"left in the gap", func(b *listBot) {
			b.session(2)
			b.part(1, 2, 1)
			b.part(1, 2, 2)
		}, []snowflake.ID{1, 2}, true, 2, 0},
		{"no part yet", func(b *listBot) { b.session(2) }, []snowflake.ID{1, 2, 3}, false, 2, 0},
		{"not all parts", func(b *listBot) {
			b.session(3)
			b.part(1, 2, 1, 4)
		}, []snowflake.ID{1, 2, 3, 4}, false, 2, 0},
		{"joined while it arrives", func(b *listBot) {
			b.session(2)
			b.part(1, 2, 1)
			b.join(5)
			b.part(1, 2, 2)
		}, []snowflake.ID{1, 2, 5}, true, 2, 0},
		{"left in the gap, back while it arrives", func(b *listBot) {
			b.session(2)
			b.part(1, 2, 1)
			b.join(3)
			b.part(1, 2, 2)
		}, []snowflake.ID{1, 2, 3}, true, 2, 0},
		{"left before their part", func(b *listBot) {
			b.session(3)
			b.part(1, 2, 1)
			b.leave(2)
			b.part(1, 2, 2, 3)
		}, []snowflake.ID{1, 3}, true, 2, 1},
		{"left after their part", func(b *listBot) {
			b.session(3)
			b.part(1, 2, 1, 2)
			b.leave(2)
			b.part(1, 2, 3)
		}, []snowflake.ID{1, 3}, true, 2, 1},
		{"left and back before their part", func(b *listBot) {
			b.session(2)
			b.leave(2)
			b.join(2)
			b.part(1, 1, 1, 2)
		}, []snowflake.ID{1, 2}, true, 2, 1},
		{"joined and left while it arrives", func(b *listBot) {
			b.session(2)
			b.join(5)
			b.leave(5)
			b.part(1, 1, 1, 2, 5)
		}, []snowflake.ID{1, 2}, true, 2, 1},
		{"left before their part, not all parts", func(b *listBot) {
			b.session(3)
			b.leave(2)
			b.part(1, 2, 1, 2)
		}, []snowflake.ID{1, 3}, false, 2, 1},
		{"server not there yet", func(b *listBot) { b.ready() }, []snowflake.ID{1, 2, 3}, false, 1, 0},
		{"due again while it arrives", func(b *listBot) {
			b.session(2)
			b.create(2)
			b.part(1, 1, 1, 2)
		}, []snowflake.ID{1, 2}, false, 3, 0},
		{"no members", func(b *listBot) {
			b.session(2)
			b.partAt(1, 0, 1)
		}, []snowflake.ID{1, 2, 3}, false, 2, 0},
		{"short", func(b *listBot) {
			b.session(2)
			b.part(1, 1, 1)
		}, []snowflake.ID{1, 2, 3}, false, 2, 0},
		{"without the bot", func(b *listBot) {
			b.session(2)
			b.partAt(1, 0, 1, 1, 2, 4)
		}, []snowflake.ID{1, 2, 3, 4}, false, 2, 0},
		{"a part twice", func(b *listBot) {
			b.session(1)
			b.part(1, 3, 1)
			b.partAt(1, 0, 3, 1)
			b.partAt(1, 1, 3)
			b.partAt(1, 2, 3, 2) // disgo has ended the list
		}, []snowflake.ID{1, 2, 3}, false, 2, 0},
		{"a part out of range", func(b *listBot) {
			b.session(2)
			b.partAt(1, 0, 2, 1, 2, discordtest.SelfID)
			b.partAt(1, 5, 2)
		}, []snowflake.ID{1, 2, 3}, false, 2, 0},
		{"parts out of order", func(b *listBot) {
			b.session(2)
			b.partAt(1, 2, 3, 2)
			b.partAt(1, 0, 3, 1, discordtest.SelfID)
			b.partAt(1, 1, 3)
		}, []snowflake.ID{1, 2}, true, 2, 0},
		{"short, then whole", func(b *listBot) {
			b.session(2)
			b.part(1, 1, 1)
			time.Sleep(2 * time.Minute)
			synctest.Wait()
			b.part(2, 1, 1, 2)
		}, []snowflake.ID{1, 2}, true, 3, 0},
		{"joins and leaves in another server", func(b *listBot) {
			b.session(2)
			b.event(gateway.EventTypeGuildMemberAdd, gateway.EventGuildMemberAdd{Member: discord.Member{User: discord.User{ID: 3}, GuildID: 9}})
			b.part(1, 2, 1, 2)
			b.event(gateway.EventTypeGuildMemberRemove, gateway.EventGuildMemberRemove{GuildID: 9, User: discord.User{ID: 2}})
			b.part(1, 2)
		}, []snowflake.ID{1, 2}, true, 2, 1},
		{"failed, then a new session without the server", func(b *listBot) {
			b.gw.fail(errors.New("down"))
			b.session(2)
			b.gw.fail(nil)
			b.ready()
			time.Sleep(5 * time.Minute)
			synctest.Wait()
		}, []snowflake.ID{1, 2, 3}, false, 1, 0},
		{"session lost again", func(b *listBot) {
			b.session(2)
			b.part(1, 2, 1)
			b.ready()
			b.part(1, 2, 2) // the old session's last part, late
			synctest.Wait()
		}, []snowflake.ID{1, 2, 3}, false, 2, 0},
		{"session lost again, listed", func(b *listBot) {
			b.session(2)
			b.part(1, 2, 1)
			b.session(2)
			b.part(2, 1, 1, 3)
		}, []snowflake.ID{1, 3}, true, 3, 0},
		{"resumed", func(b *listBot) {
			b.event(gateway.EventTypeResumed, gateway.EventResumed{})
		}, []snowflake.ID{1, 2, 3}, true, 1, 0},
		{"resumed while it arrives", func(b *listBot) {
			b.session(2)
			b.part(1, 2, 1)
			b.event(gateway.EventTypeResumed, gateway.EventResumed{})
			b.part(1, 2, 2)
		}, []snowflake.ID{1, 2}, true, 2, 0},
		{"failed", func(b *listBot) {
			b.gw.fail(errors.New("down"))
			b.session(2)
		}, []snowflake.ID{1, 2, 3}, false, 1, 0},
		{"failed, then again", func(b *listBot) {
			b.gw.fail(errors.New("down"))
			b.session(2)
			b.gw.fail(nil)
			time.Sleep(2 * time.Minute)
			synctest.Wait()
			b.part(1, 1, 1, 2)
		}, []snowflake.ID{1, 2}, true, 2, 0},
		{"never answered", func(b *listBot) {
			b.session(2)
			b.part(1, 2, 1)
			time.Sleep(4 * time.Minute)
			synctest.Wait()
			b.part(1, 2, 2) // given up by now
		}, []snowflake.ID{1, 2, 3}, false, 3, 0},
		{"never answered, then again", func(b *listBot) {
			b.session(2)
			time.Sleep(4 * time.Minute)
			synctest.Wait()
			b.part(2, 1, 1, 2)
		}, []snowflake.ID{1, 2}, true, 3, 0},
		{"never answered, its part among the next one's", func(b *listBot) {
			b.session(2)
			b.part(1, 2, 1)
			time.Sleep(4 * time.Minute)
			synctest.Wait()
			b.part(2, 2, 1)
			b.part(1, 2, 2)
			b.part(2, 2, 2)
		}, []snowflake.ID{1, 2}, true, 3, 0},
		{"slow", func(b *listBot) {
			b.session(2)
			for id := snowflake.ID(1); id < 3; id++ {
				time.Sleep(90 * time.Second)
				b.part(1, 3, id)
			}
			time.Sleep(90 * time.Second)
			b.part(1, 3)
		}, []snowflake.ID{1, 2}, true, 2, 0},
		{"outage while it arrives", func(b *listBot) {
			b.session(2)
			b.part(1, 2, 1)
			b.outage()
			b.part(1, 2, 2, discordtest.SelfID)
			synctest.Wait()
		}, []snowflake.ID{2}, false, 2, 0},
		{"outage over", func(b *listBot) {
			b.session(2)
			b.outage()
			time.Sleep(10 * time.Minute) // nothing is requested meanwhile
			b.create(1)
			b.part(2, 1, 1)
		}, []snowflake.ID{1}, true, 3, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := newListBot(t)
				b.session(3)
				b.part(0, 1, 1, 2, 3)
				synctest.Wait()
				if !b.g.MembersListed() {
					t.Fatal("not listed after the first session's list")
				}
				tt.then(b)
				synctest.Wait()
				if got := b.cached(); !slices.Equal(got, tt.want) {
					t.Errorf("cached %v, want %v", got, tt.want)
				}
				if got := b.g.MembersListed(); got != tt.listed {
					t.Errorf("listed = %v", got)
				}
				if n := len(b.gw.sent()); n != tt.requests || b.leaves != tt.leaves {
					t.Errorf("%d requests, %d leave events; want %d, %d", n, b.leaves, tt.requests, tt.leaves)
				}
			})
		})
	}
}

// TestMemberListRace: joins and leaves on the gateway loop while the drop runs all count: who had left
// and rejoins is cached, who leaves isn't, and a session lost meanwhile keeps the drop from who comes after it.
func TestMemberListRace(t *testing.T) {
	t.Parallel()
	const n = 2000
	for _, lost := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			b := newListBot(t)
			all := make([]snowflake.ID, n)
			for i := range all {
				all[i] = snowflake.ID(i + 1)
			}
			b.session(n)
			b.part(0, 1, all...)
			b.session(n / 2)
			b.part(1, 1, all[:n/2]...) // the drop starts, for the others
			if lost {
				b.ready()
			}
			for i := range n / 4 {
				b.leave(all[i])
				b.join(all[n/2+i])
			}
			synctest.Wait()
			for i, id := range all[:3*n/4] {
				if _, ok := b.client.Caches.Member(listGuild, id); ok != (i >= n/4) {
					t.Fatalf("lost %v: member %d cached: %v", lost, i, ok)
				}
			}
			if got := len(b.cached()); !lost && got != n/2 {
				t.Errorf("%d cached, want %d", got, n/2)
			}
			if b.g.MembersListed() == lost {
				t.Errorf("lost %v: listed = %v", lost, !lost)
			}
		})
	}
}

// TestMemberListRetries: a list that can never be read is requested again after a minute, then ever
// later, up to an hour; the log has one warning, and health the problem from the second failure on
// until a list is read. A new session starts over.
func TestMemberListRetries(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := newListBot(t)
		b.session(2)
		start := time.Now()
		var at []int // minutes
		for range 5 * 60 {
			if len(at) == 9 {
				break
			}
			if len(b.gw.sent()) > len(at) {
				b.part(len(at), 1)
				synctest.Wait()
				at = append(at, int(time.Since(start).Minutes()))
				state, problem := core.StateDegraded, "Member list not read"
				if len(at) == 1 {
					state, problem = core.StateOK, ""
				}
				wantHealth(t, b.g, state, problem)
			}
			time.Sleep(time.Minute)
			synctest.Wait()
		}
		if len(at) != 9 {
			t.Fatalf("requests at minutes %v, want 9", at)
		}
		for i, want := range []int{0, 1, 2, 4, 8, 16, 32, 60, 60} {
			if i > 0 && (at[i]-at[i-1] < want || at[i]-at[i-1] > want+1) {
				t.Errorf("requests at minutes %v: %d after %d, want %d", at, at[i], at[i-1], want)
			}
		}
		if n := logged(b.logs, "WARN binding: member list incomplete"); n != 1 {
			t.Errorf("%d warnings, want 1", n)
		}
		b.session(1)
		for request, wait := range []time.Duration{2 * time.Minute, 3 * time.Minute} {
			b.part(9+request, 1)
			time.Sleep(wait)
			synctest.Wait()
		}
		wantHealth(t, b.g, core.StateDegraded, "Member list not read")
		b.part(11, 1, 1)
		synctest.Wait()
		if !b.g.MembersListed() {
			t.Error("not listed in the new session")
		}
		wantHealth(t, b.g, core.StateOK, "")
	})
}

// TestMemberListAllowance: a large server's count may be a few off; more is a short list.
func TestMemberListAllowance(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		lacks  int
		listed bool
	}{{5, true}, {6, false}} { // 5 and one in 5,000 of 1,001
		synctest.Test(t, func(t *testing.T) {
			b := newListBot(t)
			b.session(1000)
			ids := make([]snowflake.ID, 1000-tt.lacks)
			for i := range ids {
				ids[i] = snowflake.ID(i + 1)
			}
			b.part(0, 1, ids...)
			synctest.Wait()
			if got := b.g.MembersListed(); got != tt.listed {
				t.Errorf("%d members lacking: listed %v", tt.lacks, got)
			}
		})
	}
}
