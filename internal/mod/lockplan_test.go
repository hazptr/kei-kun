package mod

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// The roles and members of the plan's tests; @everyone is role 1.
const (
	rEveryone = snowflake.ID(1)
	rStaff    = snowflake.ID(10) // exempt
	rStaff2   = snowflake.ID(11) // exempt
	rAdmin    = snowflake.ID(12) // exempt, Administrator
	rHelper   = snowflake.ID(20)
	rMuted    = snowflake.ID(21)
	rBot      = snowflake.ID(30)
	uBot      = snowflake.ID(40)
	uMember   = snowflake.ID(41)
)

const (
	send     = discord.PermissionSendMessages
	inThread = discord.PermissionSendMessagesInThreads
	public   = discord.PermissionCreatePublicThreads
	secret   = discord.PermissionCreatePrivateThreads
	view     = discord.PermissionViewChannel
	links    = discord.PermissionEmbedLinks
)

type bitsByKey = map[overwriteKey]overwriteBits

func role(id snowflake.ID) overwriteKey   { return overwriteKey{id: id} }
func member(id snowflake.ID) overwriteKey { return overwriteKey{id: id, member: true} }

// sceneOf is a server whose @everyone may see and write, with the channel's overwrites have.
func sceneOf(have bitsByKey) lockScene {
	s := lockScene{
		everyone: rEveryone, bot: uBot, botRoles: []snowflake.ID{rBot}, exempt: []snowflake.ID{rStaff, rStaff2, rAdmin},
		roles: map[snowflake.ID]discord.Role{}, overwrites: have,
	}
	for id, p := range map[snowflake.ID]discord.Permissions{
		rEveryone: view | lockPermissions, rStaff: 0, rStaff2: 0, rAdmin: discord.PermissionAdministrator, rHelper: 0, rMuted: 0,
		rBot: discord.PermissionManageRoles,
	} {
		s.roles[id] = discord.Role{ID: id, Permissions: p}
	}
	s.roles[rBot] = discord.Role{ID: rBot, Permissions: discord.PermissionManageRoles, Tags: &discord.RoleTag{BotID: ptr(uBot)}}
	return s
}

// carryOut makes p's changes in have, or lifts them, until none is left.
func carryOut(t *testing.T, p lockPlan, have bitsByKey, lift bool) (writes []overwriteWrite, kept int) {
	t.Helper()
	for range 100 {
		w, more, kept := p.next(have, lift)
		if !more {
			return writes, kept
		}
		writes = append(writes, w)
		if w.remove {
			delete(have, w.key)
		} else {
			have[w.key] = w.to
		}
	}
	t.Fatalf("no end: %+v", writes)
	return nil, 0
}

// memberAfter is what a member with roles has in the channel once its overwrites are have.
func memberAfter(s lockScene, have bitsByKey, id snowflake.ID, roles ...snowflake.ID) discord.Permissions {
	s.overwrites = have
	return s.permissions(id, roles...)
}

// TestLockPlan: what a lock writes, in its order, and who may write then; lifting it goes the other
// way and leaves what was there.
func TestLockPlan(t *testing.T) {
	t.Parallel()
	all := overwriteBits{Allow: lockPermissions}
	none := overwriteBits{Deny: lockPermissions}
	for _, tt := range []struct {
		name  string
		have  bitsByKey
		scene func(*lockScene)
		locks []string
		lifts []string
	}{
		{
			name: "no overwrites", have: bitsByKey{},
			locks: []string{"10 all/0", "11 all/0", "bot all/0", "1 0/all"},
			lifts: []string{"1 deleted", "10 deleted", "11 deleted", "bot deleted"},
		},
		{
			name:  "everyone denied, helpers allowed",
			have:  bitsByKey{role(rEveryone): none, role(rHelper): {Allow: send | links, Deny: public}, role(rMuted): {Deny: send}},
			locks: []string{"10 send/0", "11 send/0", "20 links/public"}, lifts: []string{"20 links+send/public", "10 deleted", "11 deleted"},
		},
		{
			name:  "a staff role that may write already",
			have:  bitsByKey{role(rStaff): all, role(rStaff2): {Deny: send, Allow: links}},
			locks: []string{"11 all+links/0", "bot all/0", "1 0/all"}, lifts: []string{"1 deleted", "11 links/send", "bot deleted"},
		},
		{
			name:  "half of it denied to everyone",
			have:  bitsByKey{role(rEveryone): {Allow: links, Deny: send | public}},
			locks: []string{"10 half/0", "11 half/0", "bot half/0", "1 links/all"},
			lifts: []string{"1 links/send+public", "10 deleted", "11 deleted", "bot deleted"},
		},
		{
			name: "a hidden channel some see by an overwrite", have: bitsByKey{role(rEveryone): {Deny: view}, role(rHelper): {Allow: view}},
			locks: []string{"10 all/0", "11 all/0", "bot all/0", "1 0/view+all"},
			lifts: []string{"1 0/view", "10 deleted", "11 deleted", "bot deleted"},
		},
		{
			name: "a hidden channel a member sees", have: bitsByKey{role(rEveryone): {Deny: view}, member(uMember): {Allow: view | send}},
			locks: []string{"10 all/0", "11 all/0", "bot all/0", "1 0/view+all"},
			lifts: []string{"1 0/view", "10 deleted", "11 deleted", "bot deleted"},
		},
		{
			name:  "seen and written in only by a member role",
			have:  bitsByKey{role(rEveryone): {Deny: view | lockPermissions}, role(rHelper): {Allow: view | send}},
			locks: []string{"10 send/0", "11 send/0", "20 view/0"},
			lifts: []string{"20 view+send/0", "10 deleted", "11 deleted"},
		},
		{name: "a staff channel", have: bitsByKey{role(rEveryone): {Deny: view}, role(rStaff): {Allow: view}}},
		{name: "a hidden channel the bot sees", have: bitsByKey{role(rEveryone): {Deny: view}, member(uBot): {Allow: view}}},
		{name: "locked by hand", have: bitsByKey{role(rEveryone): none}},
		{
			name: "the bot is an administrator", have: bitsByKey{},
			scene: func(s *lockScene) {
				s.roles[rBot] = discord.Role{ID: rBot, Permissions: discord.PermissionAdministrator}
			},
			locks: []string{"10 all/0", "11 all/0", "1 0/all"}, lifts: []string{"1 deleted", "10 deleted", "11 deleted"},
		},
		{
			name: "no exempt role left", have: bitsByKey{}, scene: func(s *lockScene) { s.exempt = []snowflake.ID{99, rAdmin} },
			locks: []string{"bot all/0", "1 0/all"}, lifts: []string{"1 deleted", "bot deleted"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := sceneOf(maps.Clone(tt.have))
			if tt.scene != nil {
				tt.scene(&s)
			}
			p := s.plan()
			if p.empty() != (tt.locks == nil) {
				t.Fatalf("plan %+v", p)
			}
			have := maps.Clone(tt.have)
			if w, kept := carryOut(t, p, have, false); !reflect.DeepEqual(writesText(w), tt.locks) || kept != 0 {
				t.Errorf("lock %q (kept %d), want %q", writesText(w), kept, tt.locks)
			}
			if tt.locks != nil {
				for _, m := range []struct {
					id    snowflake.ID
					roles []snowflake.ID
				}{{roles: nil}, {roles: []snowflake.ID{rHelper}}, {roles: []snowflake.ID{rMuted, rHelper}}} {
					if got := memberAfter(s, have, m.id, m.roles...) & lockPermissions; got != 0 {
						t.Errorf("roles %v may still %v", m.roles, got)
					}
				}
				for _, m := range [][]snowflake.ID{{rStaff}, {rStaff2}} {
					if s.roles[m[0]].ID == 0 || !slices.Contains(s.exempt, m[0]) {
						continue
					}
					// Staff who wrote by another role keep writing.
					before, now := s.permissions(0, append(m, rHelper, rMuted)...)&lockPermissions, memberAfter(s, have, 0, m...)&lockPermissions
					if !now.Has(before) {
						t.Errorf("staff %v had %v, has %v", m, before, now)
					}
				}
			}
			if before, now := s.permissions(uBot, rBot), memberAfter(s, have, uBot, rBot); before != now {
				t.Errorf("the bot had %v, has %v", before, now)
			}
			if w, kept := carryOut(t, p, have, true); !reflect.DeepEqual(writesText(w), tt.lifts) || kept != 0 {
				t.Errorf("lift %q (kept %d), want %q", writesText(w), kept, tt.lifts)
			}
			if !reflect.DeepEqual(have, tt.have) {
				t.Errorf("then %v, want %v", have, tt.have)
			}
		})
	}
}

// writesText is each write as "<whose> <allow>/<deny>".
func writesText(ws []overwriteWrite) []string {
	names := func(p discord.Permissions) string {
		out := ""
		for _, n := range []struct {
			p    discord.Permissions
			name string
		}{
			{view, "view"},
			{lockPermissions, "all"},
			{links, "links"},
			{inThread | public | secret, "threads"},
			{inThread | secret, "half"},
			{send, "send"},
			{public, "public"},
			{inThread, "inThread"},
			{secret, "secret"},
		} {
			if p.Has(n.p) {
				p = p.Remove(n.p)
				if out != "" {
					out += "+"
				}
				out += n.name
			}
		}
		if out == "" {
			return "0"
		}
		return out
	}
	var out []string
	for _, w := range ws {
		who := w.key.id.String()
		if w.key.member {
			who = "bot"
		}
		if w.remove {
			out = append(out, who+" deleted")
			continue
		}
		out = append(out, fmt.Sprintf("%s %s/%s", who, names(w.to.Allow), names(w.to.Deny)))
	}
	return out
}

// randomBits is an overwrite with a random state for each of a few permissions.
func randomBits(r *rand.Rand) overwriteBits {
	var o overwriteBits
	for _, p := range []discord.Permissions{send, inThread, public, secret, view, links} {
		switch r.IntN(3) {
		case 0:
			o.Allow |= p
		case 1:
			o.Deny |= p
		}
	}
	return o
}

// stateOf is bit's state in an overwrite: 1 allowed, -1 denied, 0 neutral.
func stateOf(o overwriteBits, bit discord.Permissions) int {
	switch {
	case o.Allow.Has(bit):
		return 1
	case o.Deny.Has(bit):
		return -1
	default:
		return 0
	}
}

// TestLockRestores: over random channels, with someone else editing between any two of the bot's
// calls, stops halfway, and locking and lifting turned around at any point: once lifted, every
// permission nobody else changed is as it was before the lock, in an overwrite that is there only if it
// was then. What someone did change is TestLockKeeps.
func TestLockRestores(t *testing.T) {
	t.Parallel()
	keys := []overwriteKey{role(rEveryone), role(rStaff), role(rStaff2), role(rHelper), role(rMuted), member(uBot), member(uMember)}
	bitsList := []discord.Permissions{send, inThread, public, secret, view, links}
	for seed := range uint64(4000) {
		r := rand.New(rand.NewPCG(seed, 1))
		have := bitsByKey{}
		for _, k := range keys {
			if r.IntN(2) == 0 {
				have[k] = randomBits(r)
			}
		}
		original := maps.Clone(have)
		s := sceneOf(maps.Clone(have))
		p := storedPlan(t, s.plan())
		if p.empty() {
			continue
		}
		locked := maps.Clone(have)
		carryOut(t, p, locked, false)
		for _, id := range []snowflake.ID{rStaff, rStaff2} {
			before, now := s.permissions(0, id, rHelper, rMuted)&lockPermissions, memberAfter(s, locked, 0, id, rHelper, rMuted)
			if !now.Has(before) {
				t.Fatalf("seed %d: staff %d had %v, has %v", seed, id, before, now&lockPermissions)
			}
		}
		edited := map[overwriteKey]map[discord.Permissions]bool{}
		edits := seed%2 == 0
		steps := func(lift bool, n int) {
			for range n {
				if edits && r.IntN(4) == 0 {
					k, bit := keys[r.IntN(len(keys))], bitsList[r.IntN(len(bitsList))]
					o := have[k].with(bit, randomBits(r))
					have[k] = o
					if edited[k] == nil {
						edited[k] = map[discord.Permissions]bool{}
					}
					edited[k][bit] = true
				}
				w, more, _ := p.next(have, lift)
				if !more {
					return
				}
				if w.remove {
					delete(have, w.key)
				} else {
					have[w.key] = w.to
				}
			}
		}
		for range r.IntN(3) { // turned around halfway
			steps(false, r.IntN(8))
			steps(true, r.IntN(8))
		}
		steps(false, 50)
		steps(true, 50)
		edits = false
		steps(true, 50)
		for _, k := range keys {
			for _, bit := range bitsList {
				was, is := stateOf(original[k], bit), stateOf(have[k], bit)
				if !edited[k][bit] && was != is {
					t.Fatalf("seed %d: %v %v was %d, is %d (plan %+v)", seed, k, bit, was, is, p)
				}
			}
			if _, was := original[k]; len(edited[k]) == 0 {
				if _, is := have[k]; was != is {
					t.Fatalf("seed %d: overwrite %v was there: %t, is: %t", seed, k, was, is)
				}
			}
		}
	}
}

// TestLockAgainPlan: over random channels and edits while they are locked, closing one again leaves
// nothing open but what someone allowed since, never silences staff, and changes nothing of what the
// unlock then gives back.
func TestLockAgainPlan(t *testing.T) {
	t.Parallel()
	keys := []overwriteKey{role(rEveryone), role(rStaff), role(rStaff2), role(rHelper), role(rMuted), member(uBot), member(uMember)}
	for seed := range uint64(4000) {
		r := rand.New(rand.NewPCG(seed, 2))
		have := bitsByKey{}
		for _, k := range keys {
			if r.IntN(2) == 0 {
				have[k] = randomBits(r)
			}
		}
		s := sceneOf(maps.Clone(have))
		p := s.plan()
		if p.empty() {
			continue
		}
		original := maps.Clone(have)
		carryOut(t, p, have, false)
		for _, k := range keys {
			switch r.IntN(4) {
			case 0:
				delete(have, k)
			case 1:
				have[k] = randomBits(r)
			}
		}
		edited := maps.Clone(have)
		s.overwrites = maps.Clone(have)
		q := s.again(p)
		want := p.lifted(have)
		if !reflect.DeepEqual(q.lifted(have), want) {
			t.Fatalf("seed %d: not made yet, lifted %v, want %v", seed, q.lifted(have), want)
		}
		carryOut(t, q, have, false)
		s.overwrites = have
		if twice := s.again(q); !reflect.DeepEqual(twice, q) {
			t.Fatalf("seed %d: planned again %+v, want %+v", seed, twice, q)
		}
		if got := q.lifted(have); !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d: lifted %v, want %v (edited %v)", seed, got, want, edited)
		}
		var allowed discord.Permissions // since, or by the channel before the lock
		for _, k := range []overwriteKey{role(rEveryone), role(rHelper), role(rMuted)} {
			allowed |= edited[k].Allow &^ original[k].Allow
		}
		if got := s.open(); got&^allowed != 0 {
			t.Fatalf("seed %d: open %v, allowed since %v", seed, got, allowed&lockPermissions)
		}
		// What was denied to everyone before the lock, allowed since and is denied again by hand stays so.
		if e := role(rEveryone); original[e].Deny&edited[e].Allow&lockPermissions != 0 {
			back := maps.Clone(have)
			denied := original[e].Deny & edited[e].Allow & lockPermissions
			back[e] = back[e].with(denied, overwriteBits{Deny: denied})
			if got := q.lifted(back)[e].Deny; !got.Has(denied) {
				t.Fatalf("seed %d: %v denied by hand, after the unlock %v", seed, denied, got&lockPermissions)
			}
		}
		u := s
		u.overwrites = want
		for _, id := range []snowflake.ID{rStaff, rStaff2} {
			before, now := u.permissions(0, id, rHelper, rMuted)&lockPermissions, s.permissions(0, id, rHelper, rMuted)
			if u.open() != 0 && !now.Has(before) {
				t.Fatalf("seed %d: staff %d had %v, has %v", seed, id, before, now&lockPermissions)
			}
		}
	}
}

// storedPlan is p as it comes back from the database.
func storedPlan(t *testing.T, p lockPlan) lockPlan {
	t.Helper()
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var out lockPlan
	if err = json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out, p) {
		t.Fatalf("stored %+v, read %+v", p, out)
	}
	return out
}

// TestLockKeeps: what someone else changed while the channel is locked stays, and is counted.
func TestLockKeeps(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		edit func(have bitsByKey)
		want bitsByKey
		kept int
	}{
		{"nothing", func(bitsByKey) {}, bitsByKey{role(rHelper): {Allow: send | links}}, 0},
		{
			"everyone allowed to write", func(h bitsByKey) { h[role(rEveryone)] = h[role(rEveryone)].with(send, overwriteBits{Allow: send}) },
			bitsByKey{role(rHelper): {Allow: send | links}, role(rEveryone): {Allow: send}},
			1,
		},
		{
			"another permission in the lock's overwrite", func(h bitsByKey) { h[role(rEveryone)] = h[role(rEveryone)].with(links, overwriteBits{Deny: links}) },
			bitsByKey{role(rHelper): {Allow: send | links}, role(rEveryone): {Deny: links}},
			0,
		},
		{
			"a helper denied", func(h bitsByKey) { h[role(rHelper)] = overwriteBits{Deny: send} },
			bitsByKey{role(rHelper): {Deny: send}},
			1,
		},
		{"an earlier overwrite deleted", func(h bitsByKey) { delete(h, role(rHelper)) }, bitsByKey{}, 0},
		{"the lock's overwrite deleted", func(h bitsByKey) { delete(h, role(rEveryone)) }, bitsByKey{role(rHelper): {Allow: send | links}}, 0},
		{
			"another role's added", func(h bitsByKey) { h[role(rMuted)] = overwriteBits{Allow: send} },
			bitsByKey{role(rHelper): {Allow: send | links}, role(rMuted): {Allow: send}},
			0,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			have := bitsByKey{role(rHelper): {Allow: send | links}}
			p := sceneOf(maps.Clone(have)).plan()
			carryOut(t, p, have, false)
			tt.edit(have)
			if _, kept := carryOut(t, p, have, true); kept != tt.kept || !reflect.DeepEqual(have, tt.want) {
				t.Errorf("then %v, kept %d; want %v, %d", have, kept, tt.want, tt.kept)
			}
		})
	}
}

// TestPublic: whether a lockdown is for a channel: who isn't staff sees it and writes in it by a role.
func TestPublic(t *testing.T) {
	t.Parallel()
	const rOther = snowflake.ID(50) // another bot's role
	hidden := overwriteBits{Deny: view}
	for _, tt := range []struct {
		name string
		have bitsByKey
		want bool
	}{
		{"no overwrites", bitsByKey{}, true},
		{"nobody sees it", bitsByKey{role(rEveryone): hidden}, false},
		{"staff alone see it", bitsByKey{role(rEveryone): hidden, role(rStaff): {Allow: view | send}}, false},
		{"a member role sees it", bitsByKey{role(rEveryone): hidden, role(rHelper): {Allow: view}}, true},
		{"nobody writes", bitsByKey{role(rEveryone): {Deny: lockPermissions}}, false},
		{"only in threads", bitsByKey{role(rEveryone): {Deny: lockPermissions &^ inThread}}, true},
		{"a member role writes", bitsByKey{role(rEveryone): {Deny: lockPermissions}, role(rHelper): {Allow: send}}, true},
		{"a member by name sees it", bitsByKey{role(rEveryone): hidden, member(uMember): {Allow: view | send}}, false},
		{"another bot sees it", bitsByKey{role(rEveryone): hidden, role(rOther): {Allow: view | send}}, false},
		{"another bot writes", bitsByKey{role(rEveryone): {Deny: lockPermissions}, role(rOther): {Allow: send}}, false},
		{"the bot sees it", bitsByKey{role(rEveryone): hidden, role(rBot): {Allow: view | send}}, false},
	} {
		s := sceneOf(tt.have)
		s.roles[rOther] = discord.Role{ID: rOther, Tags: &discord.RoleTag{BotID: ptr(snowflake.ID(51))}}
		if got := s.public(); got != tt.want {
			t.Errorf("%s: %t, want %t", tt.name, got, tt.want)
		}
	}
}
