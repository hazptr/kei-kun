package discordtest_test

import (
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
)

// TestReactions: a message counts its reactions of both kinds, and those who gave one are answered by ID, a
// page at a time, for an emoji as a URL holds it.
func TestReactions(t *testing.T) {
	t.Parallel()
	const heart, escaped = "❤", "%E2%9D%A4"
	r := &discordtest.Rest{}
	r.SetMessage(discord.Message{ID: 1, ChannelID: 2})
	u := func(id snowflake.ID) discord.User { return discord.User{ID: id} }
	r.SetReactions(1, heart, discord.MessageReactionTypeNormal, u(7), u(5), u(6))
	r.SetReactions(1, heart, discord.MessageReactionTypeBurst, u(5))
	m, err := r.GetMessage(2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Reactions) != 1 || m.Reactions[0].Count != 4 || m.Reactions[0].CountDetails != (discord.ReactionCountDetails{Normal: 3, Burst: 1}) {
		t.Errorf("reactions %+v", m.Reactions)
	}
	page, err := r.GetReactions(2, 1, escaped, discord.MessageReactionTypeNormal, 5, 1)
	if err != nil || len(page) != 1 || page[0].ID != 6 {
		t.Errorf("page %+v %v", page, err)
	}
	if _, err = r.GetReactions(2, 1, heart, discord.MessageReactionTypeNormal, 0, 100); err == nil {
		t.Error("an emoji that isn't escaped was taken")
	}
	if _, err = r.GetReactions(3, 1, escaped, discord.MessageReactionTypeNormal, 0, 100); err == nil {
		t.Error("another channel's message was found")
	}
}
