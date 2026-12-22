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
	PathStatus = "/api/status"
	PathSetup  = "/api/setup"
	PathBrand  = "/api/brand"
	// PathAudit and PathBinding are the audit page's lists (ADR 0013 §10), newest first: Audit
	// and a webapi.Page of BindingEntry.
	PathAudit   = "/api/audit"
	PathBinding = "/api/binding"
	// PathMembers is the member search (ADR 0013 §3): ?q=, 1 to 100 characters.
	PathMembers = "/api/members"
	// PathModules is GET: the feature modules' modes and the core services' health (ADR 0020
	// §5), under settings.view.
	PathModules = "/api/modules"
	// PathRestart is POST: restart the bot, under dashboard.setup (ADR 0020 §4): 202, then
	// the normal shutdown and exit status 75, which the container's restart policy starts
	// again.
	PathRestart = "/api/restart"
)

// The dashboard's own capabilities besides CapUse (ADR 0018 §11), as Me.Caps lists them.
const (
	CapHealth = "dashboard.health" // the Overview's status
	CapAudit  = "dashboard.audit"  // the audit page's dashboard log
	CapSetup  = "dashboard.setup"  // the binding log, the setup sections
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
	App       string    `json:"app"` // a hash of the built index.html; "" while none is built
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
// gives its logo.
type Brand struct {
	Known         bool         `json:"known"`         // false until READY or GET /users/@me answered
	ID            snowflake.ID `json:"id"`            // 0 while not known
	Name          string       `json:"name"`          // global name, else username; "" while not known
	Avatar        string       `json:"avatar"`        // Discord avatar hash; "" none
	Discriminator string       `json:"discriminator"` // "0" on the new username system; picks the default avatar
}

// Members is GET /api/members: at most 25 people matching q, the person a pasted ID names first,
// then members of the server (names starting with q before names containing it), then people
// who left (q of three characters or more). Not paginated.
type Members struct {
	Items []people.Person `json:"items"`
}

// Status is GET /api/status: what /status shows.
type Status struct {
	Version     string            `json:"version"`
	StartedAt   time.Time         `json:"startedAt"`
	Gateway     GatewayStatus     `json:"gateway"`
	Modules     []ModuleStatus    `json:"modules"`
	Permissions PermissionsStatus `json:"permissions"`
	Commands    CommandsStatus    `json:"commands"`
}

// CommandsStatus is the slash commands' registration for the bound server.
type CommandsStatus struct {
	Pending bool `json:"pending"` // not registered after a result: none before the first one
	// Refused is set while pending because Discord refused for want of access (the bot isn't in
	// the server or lacks the applications.commands scope): the invite link fixes it.
	Refused bool `json:"refused"`
}

// PermissionsStatus is the bot's server permissions against the set its modules need. Every
// viewer gets it whole: the names and the link aren't secret.
type PermissionsStatus struct {
	InServer  bool     `json:"inServer"`  // false only once the gateway said the bot isn't in the server
	Checked   bool     `json:"checked"`   // false while the bot's member and roles aren't cached
	Missing   []string `json:"missing"`   // Discord's names of the permissions it lacks; [] when none or unchecked
	InviteURL string   `json:"inviteUrl"` // grants the required set; "" without a report
	// Channels is reserved for per-channel checks (ADR 0009 follow-up perms-channels): the
	// channels a module needs that deny the bot something. Always [] for now.
	Channels []ChannelPermissions `json:"channels"`
}

// ChannelPermissions is one channel the bot lacks permissions in.
type ChannelPermissions struct {
	ID      snowflake.ID `json:"id"`
	Missing []string     `json:"missing"` // Discord's names
}

// GatewayStatus is the gateway's connection.
type GatewayStatus struct {
	State     string `json:"state"`     // disgo's gateway status name ("Ready", "Disconnected", …)
	LatencyMs int64  `json:"latencyMs"` // heartbeat latency
}

// ModuleStatus is one row of the host's health report.
type ModuleStatus struct {
	Module string `json:"module"`
	// Mode is a feature module's mode: "off", "shadow" or "on"; "" for a core service.
	Mode   string `json:"mode"`
	State  string `json:"state"`  // "ok", "degraded" or "down"
	Detail string `json:"detail"` // usually "" when OK
	// Silent are the inner switches that keep a feature of a running module silent: it logs
	// what it would do and sends nothing. [] none.
	Silent []SilentSwitch `json:"silent"`
	Fields []HealthField  `json:"fields"`
	Host   HostStats      `json:"host"`
}

// SilentSwitch is an inner switch keeping a feature silent (ADR 0020 §1).
type SilentSwitch struct {
	Key   string `json:"key"`   // its setting key, "<group>.<key>" ("tags.shadow")
	Label string `json:"label"` // its silent state as the settings name it ("Prefix: silent")
}

// HealthField is one name/value pair of a row.
type HealthField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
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

// AuditEntry is one row of GET /api/audit: a dashboard change, sign-in, sign-out or refusal.
type AuditEntry struct {
	ID      int64        `json:"id"`
	UserID  snowflake.ID `json:"userId"`
	Method  string       `json:"method"`
	Route   string       `json:"route"`   // the registered pattern, not the raw path
	Section string       `json:"section"` // the section's name; "" for the dashboard's own routes
	Status  int          `json:"status"`  // the final HTTP status; 499 when the client went away
	Summary string       `json:"summary"` // what changed; "" when the handler set none
	At      time.Time    `json:"at"`
}

// Binding log actions.
const (
	BindingBound   = "bound"   // bound by the first eligible join
	BindingAdopted = "adopted" // adopted from GUILD_ID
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

// Modules is GET /api/modules (ADR 0020 §5): every feature module with its mode, in the order
// the modules group lists them, the modules group's problems, the core services' health, and
// whether a restart can be asked for.
type Modules struct {
	Features []FeatureModule `json:"features"`
	// Problems are the modules group's stored values that don't read (each such module is
	// Off) and its keys no module has (ignored), rendered for the viewer; [] none.
	Problems []string        `json:"problems"`
	Services []ServiceModule `json:"services"`
	Restart  RestartState    `json:"restart"`
}

// FeatureModule is one feature module on the Modules page.
type FeatureModule struct {
	Name  string `json:"name"`  // the module's name, its key in the modules group
	Label string `json:"label"` // the modules group's label for it
	// Modes are the modes it offers, in order ("off", "shadow", "on"; shadow only if it has it).
	Modes []string `json:"modes"`
	// Running is the mode it runs in now; Stored the mode saved for the next start, which a
	// restart applies when it differs.
	Running string `json:"running"`
	Stored  string `json:"stored"`
	// Since is when it started running so (this mode, built or not) across restarts; null when
	// not recorded yet.
	Since  *time.Time `json:"since" tstype:"string | null,required"`
	State  string     `json:"state"`  // its health: "ok", "degraded" or "down"
	Detail string     `json:"detail"` // usually "" when OK; "" for an Off module
	// Silent are its inner switches that keep a feature silent while it runs; [] none.
	Silent []SilentSwitch `json:"silent"`
	// Posting are the log categories it posts to, by their settings labels (the log channels
	// set, for modlog: "Messages"); [] none set; null for a module without log categories.
	Posting *[]string `json:"posting" tstype:"string[] | null,required"`
	// Group is its own settings group, the settings page the row links to; "" none (mod and
	// extlookup have no group).
	Group string `json:"group"`
	// OffNote is shown under its mode control's Off: what switching it off leaves behind; ""
	// none.
	OffNote string `json:"offNote"`
}

// ServiceModule is a core service's health row: no mode controls it.
type ServiceModule struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Detail string `json:"detail"`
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

// Error codes of the dashboard's own routes, besides webapi's.
const (
	// CodeRestartRefused: POST /api/restart refused (409): the bot is shutting down already,
	// started under a minute ago, or its restart policy wouldn't start it again.
	CodeRestartRefused = "restart_refused"
)
