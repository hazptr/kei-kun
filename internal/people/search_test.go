package people_test

import (
	"fmt"
	"log/slog"
	"slices"
	"testing"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/people"
)

func member(id snowflake.ID, username string, global, nick *string) discord.Member {
	return discord.Member{User: discord.User{ID: id, Username: username, GlobalName: global}, Nick: nick}
}

func ids(ps []people.Person) []snowflake.ID {
	out := make([]snowflake.ID, len(ps))
	for i, p := range ps {
		out[i] = p.ID
	}
	return out
}

// TestMembers: prefix matches before substring matches over username, global name and
// nickname, ignoring case; within each, the shorter matching name, then the name, then the ID;
// at most limit.
func TestMembers(t *testing.T) {
	t.Parallel()
	ms := newMembers(
		member(1, "xsam", nil, nil),                     // substring, 4
		member(2, "samuel", nil, nil),                   // prefix, 6
		member(3, "zed", ptr("Sam"), nil),               // prefix (global name), 3
		member(4, "zoe", nil, ptr("SAMMY")),             // prefix (nickname), 5
		member(5, "bo", nil, nil),                       // no match
		member(6, "aSam", ptr("Samantha"), nil),         // prefix 8 beats substring 4
		member(7, "isamu", nil, nil),                    // substring, 5
		member(8, "sammy", nil, nil),                    // prefix, 5: ties with 4 by name, then ID
		member(9, "ulysses", ptr(""), ptr("")),          // empty names skipped
		member(10, "jo", ptr("Jo Sam"), ptr("jo sam!")), // substring, 6
	)
	r := newResolver(t, ms, newUsers(), newClock())
	tests := []struct {
		q     string
		limit int
		want  []snowflake.ID
	}{
		{"sam", 25, []snowflake.ID{3, 4, 8, 2, 6, 1, 7, 10}},
		{"SAM", 25, []snowflake.ID{3, 4, 8, 2, 6, 1, 7, 10}},
		{"sam", 3, []snowflake.ID{3, 4, 8}},
		{"sam", 6, []snowflake.ID{3, 4, 8, 2, 6, 1}},
		{"o", 25, []snowflake.ID{5, 10, 4}},
		{"z", 25, []snowflake.ID{3, 4}},
		{"nobody", 25, []snowflake.ID{}},
		{"sam", 0, []snowflake.ID{}},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s/%d", tt.q, tt.limit), func(t *testing.T) {
			t.Parallel()
			got := r.Members(tt.q, tt.limit)
			if !slices.Equal(ids(got), tt.want) {
				t.Errorf("Members(%q, %d) = %v, want %v", tt.q, tt.limit, ids(got), tt.want)
			}
			for _, p := range got {
				if p.Left || p.Name == "" {
					t.Errorf("%+v: want a named member", p)
				}
			}
		})
	}
}

// TestMembersOtherGuild: only the bound server's members are searched.
func TestMembersOtherGuild(t *testing.T) {
	t.Parallel()
	ms := newMembers(member(1, "sam", nil, nil))
	got := people.Search(guild+1, ms.Members(guild+1), "sam", 25)
	if len(got) != 0 {
		t.Errorf("another guild's search: %v", got)
	}
}

// TestMembersNormalised: both sides are normalised as extmatch.Normalize does: accents
// (composed or NFD), fullwidth and mathematical letters, case and punctuation fold away; CJK is
// matched as written; Cyrillic letters that look Latin stay Cyrillic (no confusable mapping).
func TestMembersNormalised(t *testing.T) {
	t.Parallel()
	ms := newMembers(
		member(1, "cafe_lover", nil, nil),
		member(2, "x", ptr("Café Crème"), nil),      // composed é
		member(3, "y", ptr("Cafe\u0301 Noir"), nil), // e + combining acute (NFD)
		member(4, "z", nil, ptr("ＣＡＦＥ")),            // fullwidth
		member(5, "w", ptr("𝓒𝓪𝓯𝓮"), nil),            // mathematical bold script
		member(6, "v", ptr("Сафе"), nil),            // Cyrillic С, а, ф, е: looks Latin, isn't
		member(7, "u", ptr("安奈子"), nil),             // CJK
		member(8, "t", ptr("Ζωή"), nil),             // Greek with tonos
		member(9, "s", ptr("Наташа"), nil),          // Cyrillic
		member(10, "r", ptr("Jo\u200bSam"), nil),    // a zero-width space inside
	)
	r := newResolver(t, ms, newUsers(), newClock())
	tests := []struct {
		q    string
		want []snowflake.ID
	}{
		{"cafe", []snowflake.ID{4, 5, 3, 2, 1}},
		{"CAFÉ", []snowflake.ID{4, 5, 3, 2, 1}},
		{"Cafe\u0301", []snowflake.ID{4, 5, 3, 2, 1}},
		{"ｃａｆｅ", []snowflake.ID{4, 5, 3, 2, 1}},
		{"cafe lover", []snowflake.ID{1}},
		{"cafe-lover", []snowflake.ID{1}},
		{"сафе", []snowflake.ID{6}}, // Cyrillic q finds the Cyrillic name only
		{"奈", []snowflake.ID{7}},
		{"安奈子", []snowflake.ID{7}},
		{"zoi", []snowflake.ID{}},
		{"ζωη", []snowflake.ID{8}},
		{"наташа", []snowflake.ID{9}},
		{"josam", []snowflake.ID{10}},
		{"!!!", []snowflake.ID{}},
	}
	for _, tt := range tests {
		t.Run(tt.q, func(t *testing.T) {
			t.Parallel()
			if got := ids(r.Members(tt.q, 25)); !slices.Equal(got, tt.want) {
				t.Errorf("Members(%q) = %v, want %v", tt.q, got, tt.want)
			}
		})
	}
}

// TestNormalASCII: the in-place ASCII path agrees with extmatch.Normalize on every printable
// ASCII character and on mixed names.
func TestNormalASCII(t *testing.T) {
	t.Parallel()
	all := make([]byte, 0, 95)
	for c := byte(' '); c <= '~'; c++ {
		all = append(all, c)
	}
	inputs := []string{"", "Ann", "  ann  marie ", "user-42_x", "A.B.C", "__", "MiXeD123cAsE", "a--b", "-lead", "trail-", string(all)}
	for _, in := range inputs {
		if got, want := people.NormalASCII(in), extmatch.Normalize(in); got != want {
			t.Errorf("NormalASCII(%q) = %q, want %q", in, got, want)
		}
	}
}

// realCache is disgo's own member cache holding ms in the test guild.
func realCache(ms ...discord.Member) cache.Caches {
	c := cache.New(cache.WithCaches(cache.FlagMembers))
	for i := range ms {
		ms[i].GuildID = guild
		c.AddMember(ms[i])
	}
	return c
}

// TestMembersRealCache: the resolver over disgo's member cache.
func TestMembersRealCache(t *testing.T) {
	t.Parallel()
	c := realCache(member(1, "sam", nil, nil), member(2, "isamu", nil, ptr("Sammy")), member(3, "bo", nil, nil))
	r, err := people.New(people.Deps{Log: slog.New(slog.DiscardHandler), GuildID: guild, Members: c, REST: newUsers()})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(r.Members("sam", 25)); !slices.Equal(got, []snowflake.ID{1, 2}) {
		t.Errorf("Members = %v", got)
	}
	if p, ok := r.Member(2); !ok || p.Name != "Sammy" || p.Left {
		t.Errorf("Member(2) = %+v, %v", p, ok)
	}
	if got := r.Resolve(t.Context(), []snowflake.ID{3}, nil)[3]; got.Name != "bo" || got.Left {
		t.Errorf("Resolve = %+v", got)
	}
}

// bigMembers is n members, every one matching "user" (as a substring of "member-user-<n>", and
// as a prefix for one in ten); with mixed, one in five has non-ASCII names instead.
func bigMembers(n int, mixed bool) []discord.Member {
	return bigMembersOf(n, func(i int) bool { return mixed && i%5 == 1 })
}

// bigMembersOf is bigMembers with non-ASCII names, a nickname included, where nonASCII says.
func bigMembersOf(n int, nonASCII func(int) bool) []discord.Member {
	ms := make([]discord.Member, 0, n)
	for i := range n {
		id := snowflake.ID(1_000_000 + i)
		name := fmt.Sprintf("member-user-%d", i)
		if i%10 == 0 {
			name = fmt.Sprintf("user-%d", i)
		}
		global := fmt.Sprintf("Display %d", i)
		var nick *string
		if nonASCII(i) {
			name, global = fmt.Sprintf("usér-ñame-%d", i), fmt.Sprintf("Ünïcode 名前 %d", i)
			nick = ptr(fmt.Sprintf("Ñick %d", i))
		}
		ms = append(ms, member(id, name, ptr(global), nick))
	}
	return ms
}

// TestMembersLargeCache: over 50,000 members that all match, at most 25 come back, the prefix
// matches first.
func TestMembersLargeCache(t *testing.T) {
	t.Parallel()
	r := newResolver(t, newMembers(bigMembers(50_000, false)...), newUsers(), newClock())
	got := r.Members("user", 25)
	if len(got) != 25 {
		t.Fatalf("%d results, want 25", len(got))
	}
	// The shortest prefix matches first: user 0, then user 10 to user 90, then user 100 on.
	for i, want := range []int{0, 10, 20, 30, 40, 50, 60, 70, 80, 90, 100, 110} {
		if got[i].ID != snowflake.ID(1_000_000+want) {
			t.Errorf("result %d: %+v, want user-%d", i, got[i], want)
		}
	}
}

// BenchmarkMembers: one warm search over 50,000 members in disgo's member cache (recorded in
// ADR 0013's amendments, not asserted): all ASCII, one in five non-ASCII, a non-ASCII q, and
// every member with three non-ASCII names (150,000, more than the store holds). The scan runs
// under the cache's read lock, so its time is the lock's hold.
func BenchmarkMembers(b *testing.B) {
	every := func(int) bool { return true }
	for _, bc := range []struct {
		name     string
		nonASCII func(int) bool
		q        string
	}{
		{"ascii", func(int) bool { return false }, "user-4"},
		{"mixed", func(i int) bool { return i%5 == 1 }, "user-4"},
		{"mixed non-ASCII q", func(i int) bool { return i%5 == 1 }, "名前 4"},
		{"all non-ASCII, past the store", every, "user-4"},
	} {
		b.Run(bc.name, func(b *testing.B) {
			c := realCache(bigMembersOf(50_000, bc.nonASCII)...)
			r, err := people.New(people.Deps{Log: slog.New(slog.DiscardHandler), GuildID: guild, Members: c, REST: newUsers()})
			if err != nil {
				b.Fatal(err)
			}
			r.Members(bc.q, 25) // warm the store
			b.Logf("%d names stored", people.NormsLen(r))
			b.ReportAllocs()
			for b.Loop() {
				if got := r.Members(bc.q, 25); len(got) > 25 {
					b.Fatal(len(got))
				}
			}
		})
	}
}

// TestMatchIDs: everyone Members would find, without its limit; nobody for a q without letters.
func TestMatchIDs(t *testing.T) {
	t.Parallel()
	all := []discord.Member{
		member(1, "ana", nil, nil), member(2, "bob", ptr("Anabel"), nil), member(3, "cy", nil, ptr("Bánana")), member(4, "dan", nil, nil),
	}
	r := newResolver(t, newMembers(all...), newUsers(), newClock())
	for _, tt := range []struct {
		q    string
		want []snowflake.ID
	}{{"ANA", []snowflake.ID{1, 2, 3}}, {"dan", []snowflake.ID{4}}, {"zed", nil}, {"!!", nil}} {
		got := r.MatchIDs(tt.q)
		slices.Sort(got)
		found := ids(r.Members(tt.q, len(all)))
		slices.Sort(found)
		if !slices.Equal(got, tt.want) || !slices.Equal(got, found) {
			t.Errorf("MatchIDs(%q) = %v, Members %v, want %v", tt.q, got, found, tt.want)
		}
	}
}

// TestParseID: an ID bare or as a mention, inside what the database stores.
func TestParseID(t *testing.T) {
	t.Parallel()
	const id = snowflake.ID(1215000000000000500)
	for q, want := range map[string]snowflake.ID{
		"1215000000000000500": id, "<@1215000000000000500>": id, "<@!1215000000000000500>": id,
		"1234567890123456": 0, "9223372036854775808": 0, "0215000000000000500": 0, "<@1215000000000000500": 0, "121500000000000050a": 0, "": 0,
	} {
		if got, ok := people.ParseID(q); got != want || ok != (want != 0) {
			t.Errorf("ParseID(%q) = %d, %v", q, got, ok)
		}
	}
}
