package dashboard

// The dashboard's user-facing text that isn't a catalog message yet, in one place for
// translation later (ADR 0007, slice 7): health details. The API's error messages, the
// plain-text pages and the audit summaries are catalog messages (webapi's, and
// locales/en/dashboard.json). Each is a whole sentence or label; a value goes in through a
// placeholder, never by joining pieces of a sentence.
const (
	// Health: details and fields.
	healthNotServing      = "not serving"
	healthNotServingErr   = "not serving: %s"         // the listen or serve error
	healthNotBuilt        = "not built: %s has no %s" // the web directory, index.html
	healthNotBuiltShort   = "not built"
	healthAuditFailed     = "audit write failed"
	healthDiscordFailed   = "Discord check failed"
	healthProxiesNotSet   = "Trusted proxies: not set"
	healthHeaderUnusable  = "Client address header: unusable"
	healthFieldListen     = "Listen"
	healthFieldWebDir     = "Web directory"
	healthFieldSessions   = "Sessions"
	healthSessionsUnknown = "unknown"
	healthSessionsAtLeast = "%d+" // the count's bound
)
