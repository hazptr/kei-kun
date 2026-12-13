package dashboard

// The dashboard's user-facing text that isn't a catalog message yet, in one place for
// translation later (ADR 0007): plain-text pages, audit summaries and health details. The API's
// error messages are catalog messages (webapi's, and locales/en/dashboard.json). Each is a
// whole sentence or label; a value goes in through a placeholder, never by joining pieces of a
// sentence.
const (
	// The internal error page outside /api.
	msgInternalWithRequest = "Internal error. Request ID: %s." // the request ID

	// Plain-text pages.
	msgNotFound         = "Not found."
	msgMethodNotAllowed = "Method not allowed."
	msgInvalidPath      = "Invalid path."
	msgNotBuilt         = "Dashboard not built."
	msgUnknownHost      = "Unknown host."

	// Audit summaries of the dashboard's own rows.
	auditSignedIn      = "Signed in"
	auditSignInRefused = "Sign-in refused"
	auditSignedOut     = "Signed out"
	auditRevoked       = "Access revoked"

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
