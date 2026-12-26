package core_test

import (
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// memberCount is a cached server of members, cached of them in the cache; none for 0.
type memberCount struct{ members, cached int }

func (c memberCount) Guild(snowflake.ID) (discord.CacheGuild, bool) {
	return discord.CacheGuild{MemberCount: c.members}, c.members > 0
}
func (c memberCount) MembersLen(snowflake.ID) int { return c.cached }

// TestMembersCached: from 95% of the server's members on, once the list was read.
func TestMembersCached(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		c      memberCount
		listed bool
		want   bool
	}{
		{"all", memberCount{100, 100}, true, true},
		{"95%", memberCount{100, 95}, true, true},
		{"94%", memberCount{100, 94}, true, false},
		{"not listed", memberCount{100, 100}, false, false},
		{"no server", memberCount{}, true, false},
	} {
		if got := core.MembersCached(tt.c, tt.listed, 1); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}
