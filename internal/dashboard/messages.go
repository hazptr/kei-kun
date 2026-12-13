package dashboard

// The dashboard's user-facing text, in one place for translation later (ADR 0007): API error
// messages (the envelope's message), plain-text pages, audit summaries and health details.
// Each is a whole sentence or label; a value goes in through a placeholder, never by joining
// pieces of a sentence.
const (
	// API envelopes.
	msgNotSignedIn         = "Not signed in."
	msgRevoked             = "Access revoked."
	msgDiscordUnavailable  = "Discord unavailable."
	msgCSRF                = "Request refused."
	msgAdminOnly           = "Admin only."
	msgNotFound            = "Not found."
	msgMethodNotAllowed    = "Method not allowed."
	msgTooLarge            = "Request body too large."
	msgTimedOut            = "Timed out."
	msgRateLimited         = "Rate limited."
	msgInternal            = "Internal error."
	msgInternalWithRequest = "Internal error. Request ID: %s." // the request ID
	msgUnknownParam        = "Unknown parameter: %s."          // the parameter's name
	msgBadParam            = "Invalid parameter: %s."          // the parameter's name
	msgBadRange            = "From must be before To."
	msgBadQuery            = "Invalid query."
	msgSearchRequired      = "Search required."

	// Plain-text pages.
	msgInvalidPath = "Invalid path."
	msgNotBuilt    = "Dashboard not built."
	msgUnknownHost = "Unknown host."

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
