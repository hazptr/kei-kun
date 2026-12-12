package dashboard

import (
	"time"

	"github.com/disgoorg/snowflake/v2"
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
)

// CSRFHeader carries Me.CSRFToken on every POST, PUT, PATCH and DELETE under /api.
const CSRFHeader = "X-CSRF-Token"

// Me is GET /api/me: the signed-in viewer, the session's CSRF token and the sections.
type Me struct {
	User      MeUser    `json:"user"`
	CSRFToken string    `json:"csrfToken"`
	Sections  []Section `json:"sections"`
}

// MeUser is the signed-in member.
type MeUser struct {
	ID     snowflake.ID `json:"id"`
	Name   string       `json:"name"`
	Avatar string       `json:"avatar"` // Discord avatar hash; "" none
	Admin  bool         `json:"admin"`  // the guild owner or a member with Administrator
}

// Section is one mounted section, in navigation order.
type Section struct {
	Name      string `json:"name"`
	Title     string `json:"title"`
	AdminOnly bool   `json:"adminOnly"` // every route Admin-only
}

// Setup is GET /api/setup, a public route: whether the bot is in the server, and while it
// isn't, the link that adds it. The link holds only the application and server IDs and works
// only for a member with Manage Server on that server.
type Setup struct {
	Known     bool   `json:"known"`               // false before the gateway's first READY
	InServer  bool   `json:"inServer"`            // false while not known
	InviteURL string `json:"inviteUrl,omitempty"` // only while known and not in the server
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

// Status is GET /api/status: what /status shows.
type Status struct {
	Version     string            `json:"version"`
	StartedAt   time.Time         `json:"startedAt"`
	Gateway     GatewayStatus     `json:"gateway"`
	Modules     []ModuleStatus    `json:"modules"`
	Permissions PermissionsStatus `json:"permissions"`
	Commands    CommandsStatus    `json:"commands"`
}

// CommandsStatus is the slash commands' registration for GUILD_ID.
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
	Module string        `json:"module"`
	State  string        `json:"state"`  // "ok", "degraded" or "down"
	Detail string        `json:"detail"` // "" when OK
	Shadow bool          `json:"shadow"` // runs in shadow mode: records, doesn't act
	Fields []HealthField `json:"fields"`
	Host   HostStats     `json:"host"`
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
	Dropped     int64 `json:"dropped"`
	Discarded   int64 `json:"discarded"`
	JobRestarts int64 `json:"jobRestarts"`
}
