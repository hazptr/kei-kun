package dashboard

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the dashboard keeps about who signs in. The audit trail is never deleted.
func Privacy() core.Privacy {
	return core.Privacy{Keeps: []core.Kept{
		{
			Tables: []string{"dashboard_sessions"}, What: msgPrivacySessionsWhat(), Why: msgPrivacySessionsWhy(),
			Until: msgPrivacySessionsUntil(sessionLifetime), Staff: true,
		},
		{Tables: []string{"dashboard_audit"}, What: msgPrivacyAuditWhat(), Why: msgPrivacyAuditWhy(), Staff: true},
	}}
}
