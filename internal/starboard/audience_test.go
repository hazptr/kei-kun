package starboard

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/pickers"
)

// readers are the sets of roles of cache's that see the starboard and lack a permission in source, by
// disgo's MemberPermissionsInChannel: every set of roles is tried.
func readers(c cache.Caches, roles []snowflake.ID, starboard, source discord.GuildChannel) (shut [][]snowflake.ID) {
	need := pickers.ToRead(source.Type())
	for set := range 1 << len(roles) {
		mem := discord.Member{GuildID: discordtest.GuildID, User: discord.User{ID: 9}}
		for i, r := range roles {
			if set&(1<<i) != 0 {
				mem.RoleIDs = append(mem.RoleIDs, r)
			}
		}
		if c.MemberPermissionsInChannel(starboard, mem).Has(discord.PermissionViewChannel) && !c.MemberPermissionsInChannel(source, mem).Has(need) {
			shut = append(shut, mem.RoleIDs)
		}
	}
	return shut
}

// TestShutOutAgrees: on random roles and role overwrites the check says no exactly when some set of roles
// sees the starboard and can't read the source, and then names such a set.
func TestShutOutAgrees(t *testing.T) {
	t.Parallel()
	const servers = 10_000
	r := rand.New(rand.NewPCG(1, 2)) // the same servers each run
	bits := []discord.Permissions{discord.PermissionViewChannel, discord.PermissionReadMessageHistory, discord.PermissionConnect}
	some := func(chance float64) (p discord.Permissions) {
		for _, b := range bits {
			if r.Float64() < chance {
				p |= b
			}
		}
		return p
	}
	yes, no, pairs := 0, 0, 0
	for i := range servers {
		c := discordtest.Caches()
		g := discordtest.GuildID
		c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g, OwnerID: ownerID}})
		// From open servers to closed ones, so that both answers are common.
		given, denied := r.Float64(), r.Float64()*0.5
		everyone := discord.Role{ID: g, GuildID: g, Permissions: some(given)}
		c.AddRole(everyone)
		ids := make([]snowflake.ID, r.IntN(6))
		roles := make([]discord.Role, 1, 1+len(ids))
		roles[0] = everyone
		for j := range ids {
			ids[j] = snowflake.ID(100 + j)
			role := discord.Role{ID: ids[j], GuildID: g, Permissions: some(given * 0.7)}
			if r.IntN(25) == 0 {
				role.Permissions |= discord.PermissionAdministrator
			}
			roles = append(roles, role)
			c.AddRole(role)
		}
		over := func() string {
			var list []string
			for _, id := range append([]snowflake.ID{g}, ids...) {
				if r.IntN(2) == 0 {
					allow := some(given * 0.4)
					list = append(list, overwriteJSON(id, allow, some(denied)&^allow))
				}
			}
			return overwrites(list...)
		}
		starboard := channel[discord.GuildTextChannel](t, board, 0, "board", over())
		var source discord.GuildChannel
		if r.IntN(3) == 0 {
			source = channel[discord.GuildVoiceChannel](t, voice, 2, "voice", over())
		} else {
			source = channel[discord.GuildTextChannel](t, general, 0, "general", over())
		}
		shut := readers(c, ids, starboard, source)
		by, isShut := shutOut(roles, starboard, source)
		if isShut != (len(shut) > 0) {
			t.Fatalf("server %d: shutOut %v %v, sets that see the starboard and can't read the source: %v", i, isShut, by, shut)
		}
		if !isShut {
			yes++
			continue
		}
		no++
		mem := discord.Member{GuildID: g, User: discord.User{ID: 9}}
		for _, id := range by {
			if id != g {
				mem.RoleIDs = append(mem.RoleIDs, id)
			}
		}
		if len(mem.RoleIDs) > 1 {
			pairs++
		}
		if !c.MemberPermissionsInChannel(starboard, mem).Has(discord.PermissionViewChannel) ||
			c.MemberPermissionsInChannel(source, mem).Has(pickers.ToRead(source.Type())) {
			t.Fatalf("server %d: %v isn't a set that sees the starboard and can't read the source", i, by)
		}
	}
	if yes < servers/5 || no < servers/5 || pairs < servers/100 {
		t.Errorf("lopsided: %d yes, %d no, %d by two roles", yes, no, pairs)
	}
}

// TestShutOut: the cases the check was made for.
func TestShutOut(t *testing.T) {
	t.Parallel()
	const verified, muted, robot = snowflake.ID(100), snowflake.ID(101), snowflake.ID(102)
	const view, history = discord.PermissionViewChannel, discord.PermissionReadMessageHistory
	g := discordtest.GuildID
	role := func(id snowflake.ID, p discord.Permissions) discord.Role {
		return discord.Role{ID: id, GuildID: g, Permissions: p}
	}
	bot := role(robot, view)
	bot.Tags = &discord.RoleTag{BotID: new(discordtest.SelfID)}
	for _, tt := range []struct {
		name          string
		roles         []discord.Role
		board, source string
		want          []snowflake.ID
	}{
		{"an open server", []discord.Role{role(g, view|history), role(muted, 0)}, "", "", nil},
		{
			"open after a check", []discord.Role{role(g, 0), role(verified, view|history)}, "", "", nil,
		},
		{
			"a staff channel", []discord.Role{role(g, view|history)}, "", overwrites(overwriteJSON(g, 0, view)), []snowflake.ID{g},
		},
		{
			"a role denied the source alone",
			[]discord.Role{role(g, view|history), role(muted, 0)},
			"",
			overwrites(overwriteJSON(muted, 0, view)),
			[]snowflake.ID{g, muted},
		},
		{
			"a role denied the source, let in by another",
			[]discord.Role{role(g, 0), role(verified, view|history), role(muted, 0)},
			"",
			overwrites(overwriteJSON(muted, 0, history)),
			[]snowflake.ID{verified, muted},
		},
		{
			"a role denied both",
			[]discord.Role{role(g, view|history), role(muted, 0)},
			overwrites(overwriteJSON(muted, 0, view)), overwrites(overwriteJSON(muted, 0, view)), nil,
		},
		{
			"both for the same role alone",
			[]discord.Role{role(g, view|history), role(verified, 0)},
			overwrites(overwriteJSON(g, 0, view), overwriteJSON(verified, view, 0)),
			overwrites(overwriteJSON(g, 0, view), overwriteJSON(verified, view, 0)), nil,
		},
		{
			"a bot's role", []discord.Role{role(g, view|history), bot}, "", overwrites(overwriteJSON(robot, 0, view)), nil,
		},
		{
			"one member shut out",
			[]discord.Role{role(g, view|history)},
			"",
			fmt.Sprintf(`,"permission_overwrites":[{"id":"%d","type":1,"allow":"0","deny":"%d"}]`, fan, view), nil,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, shut := shutOut(tt.roles, channel[discord.GuildTextChannel](t, board, 0, "b", tt.board), channel[discord.GuildTextChannel](t, general, 0, "s", tt.source))
			if fmt.Sprint(got) != fmt.Sprint(tt.want) || shut != (tt.want != nil) {
				t.Errorf("shutOut = %v %v, want %v", got, shut, tt.want)
			}
		})
	}
}

// TestRefused: threads go by their parent, private ones never; an age-restricted channel only fits an
// age-restricted starboard; one that isn't cached or is hidden doesn't.
func TestRefused(t *testing.T) {
	t.Parallel()
	c := discordtest.Caches()
	seed(t, c, discordtest.GuildID.Time())
	adultForum := channel[discord.GuildForumChannel](t, forum, 15, "f", `,"nsfw":true`)
	adultMedia := channel[discord.GuildMediaChannel](t, forum, 16, "m", `,"nsfw":true`)
	adultBoard := channel[discord.GuildTextChannel](t, board, 0, "b", `,"nsfw":true`)
	in := func(parent snowflake.ID) discord.GuildChannel {
		return channel[discord.GuildThread](t, 5, 11, "t", fmt.Sprintf(`,"parent_id":"%d"`, parent))
	}
	cached := func(id snowflake.ID) discord.GuildChannel {
		ch, ok := c.Channel(id)
		if !ok {
			t.Fatal(id)
		}
		return ch
	}
	for _, tt := range []struct {
		name  string
		board discord.GuildChannel
		ch    discord.GuildChannel
		want  refusal
	}{
		{"text", cached(board), cached(general), ""},
		{"thread", cached(board), cached(thread), ""},
		{"forum post", cached(board), cached(forumPost), ""},
		{"voice", cached(board), cached(voice), ""},
		{"private thread", cached(board), cached(private), refusedPrivate},
		{"staff channel", cached(board), cached(staffRoom), refusedClosed},
		{"thread in a staff channel", cached(board), cached(staffTalk), refusedClosed},
		{"age-restricted", cached(board), cached(adults), refusedAge},
		{"thread in an age-restricted one", cached(board), in(adults), refusedAge},
		{"age-restricted forum", cached(board), adultForum, refusedAge},
		{"age-restricted media channel", cached(board), adultMedia, refusedAge},
		{"age-restricted, both", adultBoard, cached(adults), ""},
		{"thread, both age-restricted", adultBoard, in(adults), ""},
		{"parent not cached", cached(board), in(uncached), refusedUnknown},
		{"hidden from the bot", cached(board), cached(unseen), refusedUnknown},
		{"thread in a hidden one", cached(board), in(unseen), refusedUnknown},
		{"onto a hidden one", cached(unseen), cached(general), refusedUnknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := refused(c, tt.board, tt.ch); got != tt.want {
				t.Errorf("refused = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestRefusedWithoutRoles: after an outage the channels are cached before the roles, and by those alone nobody
// would be shut out of a staff channel.
func TestRefusedWithoutRoles(t *testing.T) {
	t.Parallel()
	c := discordtest.Caches()
	seed(t, c, discordtest.GuildID.Time())
	c.RemoveRolesByGuildID(discordtest.GuildID)
	at, _ := c.Channel(board)
	for _, id := range []snowflake.ID{general, staffRoom} {
		ch, _ := c.Channel(id)
		if got := refused(c, at, ch); got != refusedUnknown {
			t.Errorf("%d: refused = %q, want %q", id, got, refusedUnknown)
		}
	}
}

// BenchmarkShutOut: a server with Discord's most roles, half of them denied something in the source.
func BenchmarkShutOut(b *testing.B) {
	const read = discord.PermissionViewChannel | discord.PermissionReadMessageHistory
	roles := make([]discord.Role, 1, 250)
	roles[0] = discord.Role{ID: discordtest.GuildID, Permissions: read}
	var both []string
	for i := range 249 {
		id := snowflake.ID(100 + i)
		roles = append(roles, discord.Role{ID: id, Permissions: read})
		if i%2 == 0 {
			both = append(both, overwriteJSON(id, 0, discord.PermissionViewChannel))
		}
	}
	list := strings.Join(both, ",")
	starboard, source := channel[discord.GuildTextChannel](b, board, 0, "b", overwrites(list)), channel[discord.GuildTextChannel](b, general, 0, "s", overwrites(list))
	for b.Loop() {
		if _, shut := shutOut(roles, starboard, source); shut {
			b.Fatal("shut")
		}
	}
}
