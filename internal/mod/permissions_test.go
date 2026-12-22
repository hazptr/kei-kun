package mod

import (
	"testing"

	"github.com/disgoorg/disgo/discord"
)

// TestPermissions pins what the module declares: everything its own calls and events need, even
// what another module declares too (ADR 0009).
func TestPermissions(t *testing.T) {
	t.Parallel()
	const want = discord.PermissionModerateMembers | discord.PermissionKickMembers | discord.PermissionBanMembers |
		discord.PermissionViewAuditLog |
		discord.PermissionViewChannel | discord.PermissionReadMessageHistory | discord.PermissionManageMessages |
		discord.PermissionManageChannels | discord.PermissionManageThreads
	if Permissions != want {
		t.Errorf("Permissions = %d, want %d", Permissions, want)
	}
	if got := (*Module)(nil).Permissions(); got != want {
		t.Errorf("method = %d, want %d", got, want)
	}
}
