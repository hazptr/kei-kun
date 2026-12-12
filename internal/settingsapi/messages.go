package settingsapi

// The section's user-facing text, in one place for the catalog (ADR 0007; i18n-settings moves
// the envelope's messages there): the envelope's messages and the audit summaries. A value
// goes in through a placeholder.
const (
	titleSection = "Settings" // the navigation heading

	// API envelopes.
	msgNotFound       = "Not found."
	msgConflict       = "Conflict."
	msgInvalid        = "Invalid settings."
	msgAdminOnly      = "Admin only."
	msgUnknownSetting = "Unknown setting: %s." // the key
	msgSetAndReset    = "Set and reset: %s."   // the key

	// Audit summaries.
	auditPatch    = "settings %s: %s"              // the group, the keys in the patch
	auditNoChange = "settings %s: no change"       // the group
	auditSaved    = "settings %s: revision %d: %s" // the group, the new revision, the keys changed
	auditNoGroup  = "settings %q: no such group"   // the {group} the path named
	auditBadBody  = "settings %s: bad request"     // the group; the body didn't decode
	// Appended when a refused attempt put another stored revision in use: its revision and via.
	auditInstalled = "; installed revision %d (%s)"
	// auditSaved's keys when the save changed no value in use, only how values are stored.
	auditNormalised = "normalised"
)
