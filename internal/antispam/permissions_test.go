package antispam

import (
	"testing"

	"github.com/disgoorg/disgo/discord"
)

// TestPermissions pins what the module declares: everything its own calls need (its deletes, bans and timeouts, and the
// honeypot notice's post and history reads, ADR 0021 §6), even what another module declares too (ADR 0009).
func TestPermissions(t *testing.T) {
	t.Parallel()
	const want = discord.PermissionViewChannel | discord.PermissionManageMessages | discord.PermissionBanMembers |
		discord.PermissionModerateMembers | discord.PermissionSendMessages | discord.PermissionReadMessageHistory | discord.PermissionAttachFiles
	if Permissions != want {
		t.Errorf("Permissions = %d, want %d", Permissions, want)
	}
	if got := (*Module)(nil).Permissions(); got != want {
		t.Errorf("method = %d, want %d", got, want)
	}
}
