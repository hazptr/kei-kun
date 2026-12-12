package logpost_test

import (
	"testing"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/logpost"
)

// TestPermissions pins what the module declares: everything its own calls need (posting, its embeds and transcripts), even
// what another module declares too (ADR 0009).
func TestPermissions(t *testing.T) {
	t.Parallel()
	const want = discord.PermissionViewChannel | discord.PermissionReadMessageHistory | discord.PermissionSendMessages | discord.PermissionEmbedLinks | discord.PermissionAttachFiles
	if logpost.Permissions != want {
		t.Errorf("Permissions = %d, want %d", logpost.Permissions, want)
	}
	if got := (*logpost.Poster)(nil).Permissions(); got != want {
		t.Errorf("method = %d, want %d", got, want)
	}
}
