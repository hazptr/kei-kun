package discordtest_test

import (
	"errors"
	"testing"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/discordtest"
)

func TestDuplicateIDs(t *testing.T) {
	t.Parallel()
	button := func(id string) discord.LayoutComponent {
		return discord.NewActionRow(discord.NewSecondaryButton("A", id), discord.NewLinkButton("B", "https://example.com"), discord.NewLinkButton("C", "https://example.com"))
	}
	twice := []discord.LayoutComponent{button("/a"), discord.NewContainer(discord.NewActionRow(discord.NewSecondaryButton("D", "/a")))}
	r := &discordtest.Rest{}
	if _, err := r.CreateMessage(5, discord.NewMessageCreate().WithComponents(button("/a"), button("/b"))); err != nil {
		t.Errorf("two IDs: %v", err)
	}
	if _, err := r.CreateMessage(5, discord.NewMessageCreate().WithComponents(twice...)); !errors.Is(err, discordtest.ErrDuplicateID) {
		t.Errorf("create: %v", err)
	}
	if _, err := r.UpdateMessage(5, 6, discord.NewMessageUpdate().WithComponents(twice...)); !errors.Is(err, discordtest.ErrDuplicateID) {
		t.Errorf("update: %v", err)
	}
	if n := len(r.Calls()); n != 1 {
		t.Errorf("%d calls recorded, want the first alone", n)
	}
}
