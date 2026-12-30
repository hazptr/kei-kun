package settings

import (
	"encoding/json"
	"slices"

	"github.com/hazptr/kei-kun/internal/core"
)

// ModulesGroup is the name of the group holding each feature module's mode (ADR 0020 §3).
const ModulesGroup = "modules"

// Modules is the modules group: each feature module's mode, applied at the next start. Its
// fields are the feature modules the bot has; ModulesSpec lists the ones it is given.
type Modules struct {
	Antispam    core.Mode
	Modlog      core.Mode
	Tags        core.Mode
	Autoresp    core.Mode
	Sticky      core.Mode
	Botmsg      core.Mode
	Updates     core.Mode
	Welcome     core.Mode
	Levels      core.Mode
	GitHub      core.Mode
	Extannounce core.Mode
	Extlookup   core.Mode
	Mod         core.Mode
	Emoji       core.Mode
	Reports     core.Mode
	Quotes      core.Mode
	Starboard   core.Mode
}

// Validate accepts every value: each mode is checked on decode against its module's choices.
func (Modules) Validate() error { return nil }

// Feature is a feature module as the modules group sees it: its name, the group's key, and
// whether it offers Shadow.
type Feature struct {
	Name   string
	Shadow bool
}

// modeFields are Modules' fields by the feature module's name.
func modeFields() map[string]func(*Modules) *core.Mode {
	return map[string]func(*Modules) *core.Mode{
		"antispam":    func(m *Modules) *core.Mode { return &m.Antispam },
		"modlog":      func(m *Modules) *core.Mode { return &m.Modlog },
		"tags":        func(m *Modules) *core.Mode { return &m.Tags },
		"autoresp":    func(m *Modules) *core.Mode { return &m.Autoresp },
		"sticky":      func(m *Modules) *core.Mode { return &m.Sticky },
		"botmsg":      func(m *Modules) *core.Mode { return &m.Botmsg },
		"updates":     func(m *Modules) *core.Mode { return &m.Updates },
		"welcome":     func(m *Modules) *core.Mode { return &m.Welcome },
		"levels":      func(m *Modules) *core.Mode { return &m.Levels },
		"github":      func(m *Modules) *core.Mode { return &m.GitHub },
		"extannounce": func(m *Modules) *core.Mode { return &m.Extannounce },
		"extlookup":   func(m *Modules) *core.Mode { return &m.Extlookup },
		"mod":         func(m *Modules) *core.Mode { return &m.Mod },
		"emoji":       func(m *Modules) *core.Mode { return &m.Emoji },
		"reports":     func(m *Modules) *core.Mode { return &m.Reports },
		"quotes":      func(m *Modules) *core.Mode { return &m.Quotes },
		"starboard":   func(m *Modules) *core.Mode { return &m.Starboard },
	}
}

// ModulesSpec is the spec of the modules group over features, in their order: one enum per
// feature module, off and on (and shadow between them for one that offers it), default off.
// None is Protected: the group's own capability is an admin's (ADR 0032 §6). A feature Modules has
// no field for gets none, and CheckSpec reports the field of Modules no feature reached.
// Its text is locales/en/modules.json's.
func ModulesSpec(features []Feature) Spec[Modules] {
	ptrs := modeFields()
	fields := make([]Field[Modules], 0, len(features))
	for _, f := range features {
		ptr, ok := ptrs[f.Name]
		if !ok {
			continue
		}
		choices := []Choice{{Value: string(core.ModeOff)}}
		if f.Shadow {
			choices = append(choices, Choice{Value: string(core.ModeShadow)})
		}
		choices = append(choices, Choice{Value: string(core.ModeOn)})
		fields = append(fields, Enum(f.Name, ptr, choices, Opts{Section: "features", Search: true}))
	}
	return Spec[Modules]{
		Name:    ModulesGroup,
		Module:  "core",
		Default: DefaultModules,
		Fields:  fields,
	}
}

// DefaultModules is every feature module Off: a fresh install does nothing until an admin turns
// modules on.
func DefaultModules() Modules {
	return Modules{
		Antispam: core.ModeOff, Modlog: core.ModeOff, Tags: core.ModeOff, Autoresp: core.ModeOff, Sticky: core.ModeOff,
		Levels: core.ModeOff, GitHub: core.ModeOff, Extannounce: core.ModeOff, Extlookup: core.ModeOff, Mod: core.ModeOff,
		Emoji: core.ModeOff, Welcome: core.ModeOff, Reports: core.ModeOff, Quotes: core.ModeOff,
		Botmsg: core.ModeOff, Updates: core.ModeOff, Starboard: core.ModeOff,
	}
}

// ModesOf reads the modules group's document key by key (ADR 0020 §3), so one bad value
// doesn't turn every module off: each field's stored mode, Off for a key the document lacks or
// whose value isn't one of the field's choices. problems name each such value and each stored
// key no field has (ignored), in fields' order, then the unknown keys sorted. fields are the
// group's (Group.Fields).
func ModesOf(fields []FieldInfo, values map[string]json.RawMessage) (modes map[string]core.Mode, problems []core.FieldError) {
	modes = make(map[string]core.Mode, len(fields))
	known := make(map[string]bool, len(fields))
	for i := range fields {
		f := &fields[i]
		known[f.Key] = true
		modes[f.Key] = core.ModeOff
		raw, ok := values[f.Key]
		if !ok {
			continue
		}
		v, err := decodeEnum[core.Mode](*f, raw)
		if err != nil {
			problems = append(problems, fieldError(f.Key, err))
			continue
		}
		modes[f.Key] = v
	}
	var unknown []string
	for key := range values {
		if !known[key] {
			unknown = append(unknown, key)
		}
	}
	slices.Sort(unknown)
	for _, key := range unknown {
		problems = append(problems, core.ErrUnknownSetting(key))
	}
	return modes, problems
}
