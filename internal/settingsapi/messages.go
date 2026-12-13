package settingsapi

// The section's user-facing text that isn't a catalog message yet (ADR 0007): the navigation
// heading and the audit summaries. A value goes in through a placeholder; the envelope's
// messages are in locales/en/settingsapi.json.
const (
	titleSection = "Settings" // the navigation heading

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
