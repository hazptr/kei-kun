// Package apicli is the CLI over the dashboard's API (ADR 0043 §8): its commands come from the routes the
// sections register, so a feature writes no CLI code. The running bot builds the table of commands
// (NewTable) and the client (Run), a process of its own that knows no types, asks for it over the socket,
// turns the command line into a request and prints the answer.
package apicli

import "slices"

// PathCommands answers GET with the Table. Only the socket has it.
const PathCommands = "/api/cli/commands"

// PathMember answers GET with Who the member {user} is, from the member cache. Only the socket has it.
const PathMember = "/api/cli/members/{user}"

// Who is PathMember's answer.
type Who struct {
	Name string `json:"name"`
	// Left is one who isn't in the server; Loading that the bot has no whole list of members yet.
	Left    bool `json:"left"`
	Loading bool `json:"loading"`
}

// Table is what the running bot's API offers the CLI.
type Table struct {
	Commands []Command `json:"commands"`
	// Channels and Roles are the paths that list the server's, to look up "channel:rules" and "role:Mods".
	Channels string `json:"channels"`
	Roles    string `json:"roles"`
}

// Command is one route as a command.
type Command struct {
	Words  []string `json:"words"` // "autoresp", "edit"
	Args   []Arg    `json:"args"`  // the path's parameters, in order
	Method string   `json:"method"`
	Path   string   `json:"path"` // "/api/m/autoresp/rules/{id}"
	// Read is the path an edit reads its fields from first; "" for no edit.
	Read    string  `json:"read"`
	Fields  []Field `json:"fields,omitzero"` // the request's; nil for one without a body
	Confirm bool    `json:"confirm"`
	// Upload is the most bytes the form of a command that sends a file may have; 0 for any other command.
	Upload int64 `json:"upload"`
	// Download is an answer that is a file, written as it came.
	Download bool     `json:"download"`
	Undone   []Undone `json:"undone"`
	Help     string   `json:"help"`
}

// Undone is a field of the answer that says what a change didn't do, from its tag: cli:"left out", or
// cli:"not done=partial,failed" for one that says so with these values only.
type Undone struct {
	Path []string `json:"path"` // its name, or a list's and the name in the list's rows
	Says string   `json:"says"`
	Only []string `json:"only"`
}

// Arg is a parameter of a command's path.
type Arg struct {
	Name string `json:"name"`
	// List is the path of the list whose rows have a name to find the parameter by; "" for none.
	List string `json:"list"`
}

// Kind is what a field's value is on the command line.
type Kind string

// The kinds.
const (
	KindText   Kind = "text"
	KindNumber Kind = "number"
	KindSwitch Kind = "switch"
	KindID     Kind = "id"
	KindTime   Kind = "time"
	KindJSON   Kind = "json"   // an object or a list of them; an object's Fields can be given one by one
	KindGroup  Kind = "group"  // an object that is always there: only its Fields are given
	KindSecret Kind = "secret" // from standard input alone, and never shown
)

// Field is a field of a request.
type Field struct {
	Name string `json:"name"`
	Kind Kind   `json:"kind"`
	List bool   `json:"list"` // values of Kind, separated by commas
	Null bool   `json:"null"` // may be null
	// Optional fields may be left out of the request and mean something then.
	Optional bool     `json:"optional"`
	Default  string   `json:"default"` // for a command that isn't an edit; Random makes one up
	Help     string   `json:"help"`
	Values   []string `json:"values"` // the ones a text may have, where they are known
	// From is the answer's field that holds this one: an edit is filled from it, and every change checked
	// against it. "" for none, as in a group whose Fields have their own.
	From string `json:"from"`
	// Base marks the version an edit started from.
	Base   bool    `json:"base"`
	Fields []Field `json:"fields"`
	// Rows are the fields each object of a list must have: the API reads one left out as nobody, or off.
	Rows []string `json:"rows"`
}

// Random is the default of an ID that names one press: sent again, it doesn't act again.
const Random = "random"

// needed reports whether the field must be given a value: the API reads a missing number as 0.
func (f *Field) needed() bool {
	return !f.List && !f.Null && !f.Optional && slices.Contains([]Kind{KindNumber, KindID, KindTime, KindSecret}, f.Kind)
}

// Skipped are the routes without a command, each with the reason.
func Skipped() map[string]string {
	const (
		browser  = "about the browser's session"
		settings = "`kei-kun settings` does it, without the bot too"
		picker   = "only fills a field's choices"
		form     = "only tries an unsaved form"
	)
	return map[string]string{
		"GET /api/me":      browser,
		"POST /api/logout": browser,
		"GET /api/setup":   "the sign-in page's",
		"GET /api/brand":   "the sign-in page's",
		"GET /api/emoji":   picker,

		"GET /api/m/settings/groups":                              settings,
		"PATCH /api/m/settings/groups/{group}":                    settings,
		"GET /api/m/settings/history":                             settings,
		"GET /api/m/settings/groups/{group}/revisions/{revision}": settings,
		"GET /api/m/settings/guild/channels":                      picker,
		"GET /api/m/settings/guild/roles":                         picker,
		"GET /api/m/settings/bot/description":                     "Discord shows it",

		"POST /api/m/autoresp/test-image": form,
		"GET /api/m/levels/cards/preview": form,
	}
}
