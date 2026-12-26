// Package apicli is the CLI over the dashboard's API (ADR 0043 §8): its commands come from the routes the
// sections register, so a feature writes no CLI code. The running bot builds the table of commands
// (NewTable) and the client (Run), a process of its own that knows no types, asks for it over the socket,
// turns the command line into a request and prints the answer.
package apicli

import (
	"slices"
	"strings"
)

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
	// Upload is the most bytes the form of a command that sends a file may have; 0 for any other command.
	Upload int64 `json:"upload"`
	// Download is an answer that is a file, written as it came.
	Download bool `json:"download"`
	// Undone are the answer's fields that say what a change didn't do, and Says is what they mean: the words of
	// their tag, cli:"left out" or cli:"nothing done".
	Undone []string `json:"undone"`
	Says   string   `json:"says"`
	Help   string   `json:"help"`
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

// Open are the sections, and the paths in one, whose routes have no commands yet; "dashboard" stands for its
// own routes.
func Open() []string {
	return []string{
		"antispam", "botmsg", "dashboard", "emoji", "github", "levels/cards", "levels/leaderboard", "levels/members",
		"levels/rewards", "mod", "modlog", "settings", "shadowlog", "starboard",
	}
}

// isOpen reports whether the route at p in section has no command yet.
func isOpen(section, p string) bool {
	return slices.ContainsFunc(Open(), func(o string) bool { return strings.HasPrefix(section+p+"/", o+"/") })
}

// Skipped are the routes without a command in the other sections, each with the reason.
func Skipped() map[string]string {
	return map[string]string{
		"POST /api/m/autoresp/test-image": "only tries an unsaved form",
	}
}
