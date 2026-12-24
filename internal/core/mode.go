package core

import "context"

// Mode is a feature module's mode (ADR 0020 §1), the `modules` settings group's value for it,
// applied at start.
type Mode string

const (
	// ModeOff is the mode where nothing of the module runs. A stand-in keeps its name, its static
	// permissions and its access declarations; some modules keep their dashboard section (ADR 0032 §7).
	ModeOff Mode = "off"
	// ModeShadow is the mode where the module runs without commands or components, its chain
	// verdict is Pass, and its writes to Discord are refused but for posts to the mod log: it
	// records and logs what it would do.
	ModeShadow Mode = "shadow"
	// ModeOn is the mode where the module runs.
	ModeOn Mode = "on"
)

// Modes are the modes in the order forms list them.
func Modes() []Mode { return []Mode{ModeOff, ModeShadow, ModeOn} }

// Shadowable is a feature module that offers Shadow. The bot calls EnterShadow once, before
// registering it, when the module runs in Shadow.
type Shadowable interface{ EnterShadow() }

// Resumer is a feature module with work to skip after a time it didn't run. The bot calls
// Resume once, before registering it, when the module runs (Shadow or On) and its last run was
// Off, Down or absent; an error keeps the module down for this run.
type Resumer interface {
	Resume(ctx context.Context) error
}
