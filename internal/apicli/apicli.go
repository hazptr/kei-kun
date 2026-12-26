// Package apicli is the CLI over the dashboard's API (ADR 0043 §8): its commands come from the routes the
// sections register, so a feature writes no CLI code. The running bot builds the table of commands
// (NewTable) and the client (Run), a process of its own that knows no types, asks for it over the socket,
// turns the command line into a request and prints the answer.
package apicli

// PathCommands answers GET with the Table. Only the socket has it.
const PathCommands = "/api/cli/commands"

// Table is what the running bot's API offers the CLI.
type Table struct {
	Commands []Command `json:"commands"`
	Open     []string  `json:"open"` // the sections without commands yet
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
	Help    string  `json:"help"`
	// Channels and Roles are the paths that list the server's, to look up "channel:rules" and "role:Mods".
	Channels string `json:"channels"`
	Roles    string `json:"roles"`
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
	KindJSON   Kind = "json"  // an object or a list of them; an object's Fields can be given one by one
	KindGroup  Kind = "group" // an object that is always there: only its Fields are given
)

// Field is a field of a request.
type Field struct {
	Name string `json:"name"`
	Kind Kind   `json:"kind"`
	List bool   `json:"list"` // values of Kind, separated by commas
	Null bool   `json:"null"` // may be null
	// Optional fields may be left out of the request and mean something then.
	Optional bool     `json:"optional"`
	Default  string   `json:"default"` // for a command that isn't an edit
	Help     string   `json:"help"`
	Values   []string `json:"values"` // the ones a text may have, where they are known
	// From is the answer's field that holds this one: an edit is filled from it, and every change checked
	// against it. "" for none, as in a group whose Fields have their own.
	From string `json:"from"`
	// Base marks the version an edit started from.
	Base   bool    `json:"base"`
	Fields []Field `json:"fields"`
}

// needed reports whether the field must be given a value: the API reads a missing number as 0.
func (f *Field) needed() bool {
	return !f.List && !f.Null && !f.Optional && (f.Kind == KindNumber || f.Kind == KindID || f.Kind == KindTime)
}

// Open are the sections whose routes have no commands yet; "dashboard" stands for its own routes.
func Open() []string {
	return []string{
		"antispam", "botmsg", "dashboard", "emoji", "github", "levels", "mod", "modlog", "settings", "shadowlog", "starboard",
	}
}

// Skipped are the routes without a command in the other sections, each with the reason.
func Skipped() map[string]string {
	return map[string]string{
		"POST /api/m/autoresp/import":     "no uploads yet",
		"POST /api/m/autoresp/test-image": "only tries an unsaved form",
		"POST /api/m/tags/tags/import":    "no uploads yet",
		"GET /api/m/tags/tags/export":     "no downloads yet",
	}
}
