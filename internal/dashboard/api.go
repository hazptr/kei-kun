package dashboard

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
)

// The dashboard's own API: paths and wire types. tygo turns this file into
// web/src/api/gen/dashboard.ts (tygo.yaml); it holds only types and constants that go on the
// wire.

// The dashboard's own API routes (ADR 0006 §3).
const (
	PathMe     = "/api/me"
	PathLogout = "/api/logout"
	// PathStatus is GET: how the bot and its modules are (Status).
	PathStatus = "/api/status"
	PathSetup  = "/api/setup"
	PathBrand  = "/api/brand"
	// PathAudit is GET: the changes made (Audit; ADR 0013 §10), newest first. Filters: user (an ID), section,
	// failed (true), from and to as RFC 3339 times, before, limit.
	PathAudit = "/api/audit"
	// PathBinding is GET: when the bot was bound to a server (a webapi.Page of BindingEntry), newest first.
	// Filters: before, limit.
	PathBinding = "/api/binding"
	// PathMembers is the member search (ADR 0013 §3): ?q=, 1 to 100 characters.
	PathMembers = "/api/members"
	// PathMemberData is POST: delete what the bot keeps about a member (DeleteMemberData), under
	// dashboard.member_data.
	PathMemberData = "/api/members/{user}/delete-data"
	// PathEmoji is the server's emoji the bot can use, for the text fields (EmojiChoices).
	PathEmoji = "/api/emoji"
	// PathModules is GET: the feature modules' modes, what each still needs and whether a restart
	// can be asked for (ADR 0032 §6), under settings.view.
	PathModules = "/api/modules"
	// PathRestart is POST: restart the bot, under dashboard.features (ADR 0020 §4): 202, then
	// the normal shutdown and exit status 75, which the container's restart policy starts
	// again.
	PathRestart = "/api/restart"
)

// The dashboard's own capabilities besides CapUse (ADR 0018 §11), as Me.Caps lists them.
const (
	CapHealth = "dashboard.health" // the Overview's status
	CapAudit  = "dashboard.audit"  // the audit page's dashboard log
	CapSetup  = "dashboard.setup"  // the binding log, the setup sections
	// CapFeatures changes a feature's mode and restarts the bot (ADR 0032 §6).
	CapFeatures = "dashboard.features"
	// CapMemberData deletes a member's data (PathMemberData).
	CapMemberData = "dashboard.member_data"
)

// CSRFHeader carries Me.CSRFToken on every POST, PUT, PATCH and DELETE under /api.
const CSRFHeader = "X-CSRF-Token"

// ActiveHeader is "1" on a request made since the person last used the page. Only such a request,
// or a change, keeps the session from ending idle; the pages' own polling doesn't.
const ActiveHeader = "X-Active"

// Me is GET /api/me: the signed-in viewer, the capabilities they hold (sorted), the session's
// CSRF token, the sections they may view and the built app's version.
type Me struct {
	User      MeUser    `json:"user"`
	Caps      []string  `json:"caps"`
	CSRFToken string    `json:"csrfToken"`
	Sections  []Section `json:"sections"`
	// Features are the feature modules the viewer can open something of, in the modules group's
	// order: those with a mounted section they may view, all of them with settings.view.
	Features []Feature `json:"features"`
	App      string    `json:"app"` // a hash of the built index.html; "" while none is built
}

// MeUser is the signed-in member.
type MeUser struct {
	ID     snowflake.ID `json:"id"`
	Name   string       `json:"name"`
	Avatar string       `json:"avatar"` // Discord avatar hash; "" none
	Admin  bool         `json:"admin"`  // the guild owner or a member with Administrator; display only
}

// Section is one mounted section, in navigation order.
type Section struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Cap   string `json:"cap"` // the capability that views it
}

// Feature is one feature module as the navigation shows it (ADR 0032 §6).
type Feature struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Mode  string `json:"mode"`  // the mode it runs in: "off", "shadow" or "on"
	Group string `json:"group"` // its settings group; "" none
	// Search holds other words people use for it, separated by commas, for the dashboard's search.
	Search string `json:"search"`
}

// Setup is GET /api/setup, a public route: whether a server is bound and the bot is in it, and
// the link that adds it. Unbound, the setup link (the application ID and the permissions only)
// while known and the bot is private: then only the application's owner or team can use it.
// Bound, the server's link while known and out: it works only for a member with Manage Server
// there.
type Setup struct {
	// Known: unbound, a READY seen and an application check answered; bound, the gateway's first
	// READY seen.
	Known     bool   `json:"known"`
	Bound     bool   `json:"bound"`               // a server is bound; false in setup mode
	PublicBot bool   `json:"publicBot"`           // unbound: the last check said Public Bot on; false when bound
	InServer  bool   `json:"inServer"`            // false while not known, and while unbound
	InviteURL string `json:"inviteUrl,omitempty"` // unbound: while known and private; bound: while known and out
}

// Brand is GET /api/brand, public: the bot's own Discord user, which names the dashboard and
// gives its logo, and whether the bot has a privacy page to link to.
type Brand struct {
	Known         bool         `json:"known"`         // false until READY or GET /users/@me answered
	ID            snowflake.ID `json:"id"`            // 0 while not known
	Name          string       `json:"name"`          // global name, else username; "" while not known
	Avatar        string       `json:"avatar"`        // Discord avatar hash; "" none
	Discriminator string       `json:"discriminator"` // "0" on the new username system; picks the default avatar
	Privacy       bool         `json:"privacy"`       // GET /privacy is there; whether or not the user is known
}

// Members is GET /api/members: at most 25 people matching q, the person a pasted ID names first,
// then members of the server (names starting with q before names containing it), then people
// who left (q of three characters or more). Not paginated.
type Members struct {
	Items []people.Person `json:"items"`
}

// EmojiChoices is GET /api/emoji: the server's emoji the bot can use, by name.
type EmojiChoices struct {
	Emoji []EmojiChoice `json:"emoji"`
}

// EmojiChoice is one of the server's emoji.
type EmojiChoice struct {
	ID       snowflake.ID `json:"id"`
	Name     string       `json:"name"`
	Animated bool         `json:"animated"`
}

// Status is GET /api/status: what /status shows.
type Status struct {
	Version   string        `json:"version"`
	StartedAt time.Time     `json:"startedAt"`
	Gateway   GatewayStatus `json:"gateway"`
	// Modules are the feature modules in the modules group\'s order, then the core services.
	Modules []ModuleStatus `json:"modules"`
}

// GatewayStatus is the gateway's connection.
type GatewayStatus struct {
	State     string `json:"state"`     // disgo's gateway status name ("Ready", "Disconnected", …)
	LatencyMs int64  `json:"latencyMs"` // heartbeat latency
}

// ModuleStatus is one row of the host's health report (core.ModuleHealth), its texts rendered for
// the request.
type ModuleStatus struct {
	Module string `json:"module"`
	Label  string `json:"label"` // its name for people
	// Mode is a feature module's mode: "off", "shadow" or "on"; "" for a core service.
	Mode  string `json:"mode"`
	Group string `json:"group"` // its settings group; "" none
	State string `json:"state"` // the worst of Problems: "ok", "degraded" or "down"
	// Problems are what is wrong; [] when OK.
	Problems []HealthProblem `json:"problems"`
	// Silent are the inner switches that keep a feature of a running module silent: it logs
	// what it would do and sends nothing. [] none.
	Silent []SilentSwitch `json:"silent"`
	Groups []HealthGroup  `json:"groups"` // its figures
	Queues []HealthQueue  `json:"queues"` // its queues of side effects
	Host   HostStats      `json:"host"`
}

// HealthProblem is one thing wrong with a module and where to fix it.
type HealthProblem struct {
	State   string       `json:"state"`                                        // "degraded" or "down"
	Subject *HealthValue `json:"subject" tstype:"HealthValue | null,required"` // what it is about; null: the module
	Text    string       `json:"text"`
	Retry   *time.Time   `json:"retry" tstype:"string | null,required"` // the next try or the end of a pause; null none
	Fix     *HealthFix   `json:"fix" tstype:"HealthFix | null,required"`
	// Part is the setting ("github.hints") of the part it is about; "": fix's, or the module.
	Part string `json:"part"`
}

// HealthFix is where a problem is fixed: the invite link, or a settings group.
type HealthFix struct {
	Invite string `json:"invite"` // the invite link; "": Group
	Join   bool   `json:"join"`   // with Invite: the link adds the bot to the server; false: it is in, without its commands' scope
	Group  string `json:"group"`  // a settings group
	Key    string `json:"key"`    // the group's key; "": the group
	Title  string `json:"title"`  // the group's title
}

// HealthGroup is a block of figures.
type HealthGroup struct {
	Title   *HealthValue   `json:"title" tstype:"HealthValue | null,required"` // null: the module's own figures
	State   string         `json:"state"`                                      // a badge when not "ok"
	Figures []HealthFigure `json:"figures"`
}

// HealthFigure is one labelled value.
type HealthFigure struct {
	Label    string      `json:"label"`
	Value    HealthValue `json:"value"`
	Headline bool        `json:"headline"` // on the module's row too
	// Technical: nobody can act on it, so the page folds it away.
	Technical bool `json:"technical"`
}

// HealthValue is a value as text; At, URL and N of Of are what the page adds to it.
type HealthValue struct {
	Text string     `json:"text"`          // numbers, names and lists as text; "" with At
	At   *time.Time `json:"at,omitempty"`  // a time, shown relative and ticking
	URL  string     `json:"url,omitempty"` // a link's address
	N    *int64     `json:"n,omitempty"`   // a ratio's part, for its bar
	Of   *int64     `json:"of,omitempty"`  // a ratio's whole
}

// HealthQueue is a queue of a module's side effects; its counters are since start.
type HealthQueue struct {
	Label            string     `json:"label"`
	Waiting          int        `json:"waiting"`
	Max              int        `json:"max"` // the bound on Waiting; 0: no single one
	Bytes            int64      `json:"bytes"`
	OldestAt         *time.Time `json:"oldestAt" tstype:"string | null,required"` // when the oldest was queued; null: none waits
	Dropped          int64      `json:"dropped"`
	DroppedProtected int64      `json:"droppedProtected"`
	Failed           int64      `json:"failed"`
	Expired          int64      `json:"expired"`
}

// SilentSwitch is an inner switch keeping a feature silent (ADR 0020 §1).
type SilentSwitch struct {
	Key   string `json:"key"`   // its setting key, "<group>.<key>" ("github.hints")
	Name  string `json:"name"`  // the setting's label ("Issue hints")
	Label string `json:"label"` // its silent state as the settings name it ("Issue hints: Shadow")
}

// HostStats is what the host counted for a module since start.
type HostStats struct {
	Handled     int64 `json:"handled"`
	Errors      int64 `json:"errors"`
	Panics      int64 `json:"panics"`
	Queued      int64 `json:"queued"`
	QueuedBytes int64 `json:"queuedBytes"` // estimated size of what the module's shards hold
	Dropped     int64 `json:"dropped"`
	// DroppedProtected counts the dropped deletes, member events, audit entries and guild
	// events.
	DroppedProtected int64 `json:"droppedProtected"`
	Discarded        int64 `json:"discarded"`
	JobRestarts      int64 `json:"jobRestarts"`
}

// Audit is GET /api/audit: a page of the audit trail, newest first, and the people its rows
// name. Filters: user (one ID), section (a section's name), failed (true: status 400 and above),
// from (inclusive) and to (exclusive) as RFC 3339 times; before (the cursor) and limit.
type Audit struct {
	Items  []AuditEntry                   `json:"items"`
	Next   string                         `json:"next"` // the cursor of the following page; "" on the last
	People map[snowflake.ID]people.Person `json:"people"`
}

// How an audited request came (AuditEntry.Via).
const (
	AuditDashboard = "dashboard"
	AuditCLI       = "cli" // over the CLI's socket
)

// AuditEntry is one row of GET /api/audit: a dashboard change, sign-in, sign-out or refusal.
type AuditEntry struct {
	ID      int64        `json:"id"`
	UserID  snowflake.ID `json:"userId"`
	Via     string       `json:"via"` // AuditDashboard or AuditCLI
	Method  string       `json:"method"`
	Route   string       `json:"route"`   // the registered pattern, not the raw path
	Section string       `json:"section"` // the section's name; "" for the dashboard's own routes
	Status  int          `json:"status"`  // the final HTTP status; 499 when the client went away
	Summary string       `json:"summary"` // what changed; "" when the handler set none
	At      time.Time    `json:"at"`
}

// Binding log actions.
const (
	BindingBound   = "bound"   // bound by the first eligible join, or kei-kun bind
	BindingAdopted = "adopted" // from the environment, by earlier versions
	BindingUnbound = "unbound"
)

// BindingEntry is one row of GET /api/binding (Admin only): a bind, adoption or unbind of the
// bound server. Takes before and limit.
type BindingEntry struct {
	ID      int64        `json:"id"`
	At      time.Time    `json:"at"`
	Action  string       `json:"action"` // BindingBound, BindingAdopted or BindingUnbound
	GuildID snowflake.ID `json:"guildId"`
}

// Modules is GET /api/modules (ADR 0032 §6): every feature module with its mode, in the order
// the modules group lists them, the modules group's version and problems, and whether a restart
// can be asked for.
type Modules struct {
	// Version is the modules group's: the base of a PATCH that changes a mode.
	Version  int64           `json:"version"`
	Features []FeatureModule `json:"features"`
	// Problems are the modules group's stored values that don't read (each such module is
	// Off) and its keys no module has (ignored); [] none.
	Problems []ModeProblem `json:"problems"`
	Restart  RestartState  `json:"restart"`
}

// ModeProblem is a stored value of the modules group that isn't used.
type ModeProblem struct {
	Key  string `json:"key"` // the feature module a reset helps; "" for a key no module has
	Text string `json:"text"`
}

// FeatureModule is one feature module's modes and what it still needs.
type FeatureModule struct {
	Name  string `json:"name"`  // the module's name, its key in the modules group
	Label string `json:"label"` // the modules group's label for it
	// Modes are the modes it offers, in order ("off", "shadow", "on"; shadow only if it has it).
	Modes []string `json:"modes"`
	// Running is the mode it runs in now; Stored the mode saved for the next start, which a
	// restart applies when it differs.
	Running string `json:"running"`
	Stored  string `json:"stored"`
	// Problems are what is wrong; [] when OK and for an Off module.
	Problems []HealthProblem `json:"problems"`
	// Silent are its inner switches that keep a feature silent while it runs; [] none.
	Silent []SilentSwitch `json:"silent"`
	// OffNote is what switching it off leaves behind; "" none.
	OffNote string `json:"offNote"`
	// OnNote is what the module does once it runs; "" none.
	OnNote string `json:"onNote"`
}

// RestartState says whether the dashboard can restart the bot.
type RestartState struct {
	// Available: the container's restart policy (RESTART_POLICY) starts the bot again after it
	// exits for a restart, so POST /api/restart may be used. False: restart the container by
	// hand.
	Available bool `json:"available"`
	// StartedAt is when the running process started: a restart is over once it changes.
	StartedAt time.Time `json:"startedAt"`
}

// DeleteMemberData is the body of POST /api/members/{user}/delete-data, and its answer.
type DeleteMemberData struct {
	// Moderation deletes their moderation history too: cases, kicks and bans, honeypot hits, filing block.
	Moderation bool `json:"moderation"`
}

// Error codes of the dashboard's own routes, besides webapi's.
const (
	// CodeRestartRefused: POST /api/restart refused (409): the bot is shutting down already,
	// started under a minute ago, or its restart policy wouldn't start it again.
	CodeRestartRefused = "restart_refused"
)
