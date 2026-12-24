package dashboard

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// capSettingsView is the settings section's view capability (settingsapi.CapView), which
// /api/modules shares (ADR 0020 §5): the dashboard doesn't import the section.
const capSettingsView core.CapID = "settings.view"

// minRestartUptime is how long the bot runs before POST /api/restart is taken: a restart loop
// started by a bad click or a stale tab stops there.
const minRestartUptime = time.Minute

// ErrShuttingDown is what a Restarter's Restart returns once the bot is shutting down, a
// restart already asked for included.
var ErrShuttingDown = errors.New("shutting down")

// ModuleModes are the feature modules' modes: what each runs in, and what the modules group
// stores for the next start.
type ModuleModes struct {
	Features []ModuleMode // in the modules group's order
	Version  int64        // the modules group's
	// Problems are the group's stored values that don't read, each on its module's name, and its
	// keys no module has.
	Problems []core.FieldError
}

// ModuleMode is one feature module (main's view over the modules group and the running modes).
type ModuleMode struct {
	Name  string
	Label core.Msg // the modules group's label for it
	Modes []core.Mode
	// Running is the mode the module was built in; Stored the modules group's value now.
	Running, Stored core.Mode
	Group           string // its settings group; "" none
	Access          bool   // it declares a capability or a scope
	// OffNote is what switching it off leaves behind; zero for none.
	OffNote core.Msg
	// OnNote is what the module does from the restart on; zero for none.
	OnNote core.Msg
}

// modulesView gives the feature modules and their modes (main's).
type modulesView interface {
	Modules() ModuleModes
}

// restarter restarts the process (main's): Available reports whether the container's restart
// policy starts it again; Restart begins the normal shutdown, after which the process exits for
// a restart, or returns ErrShuttingDown.
type restarter interface {
	Available() bool
	Restart() error
}

// modules answers GET /api/modules: each feature module's modes, running and stored, and what its
// health row says it needs; the modules group's version and problems; and whether a restart can
// be asked for.
func (d *Dashboard) modules(w http.ResponseWriter, r *http.Request) error {
	p := d.locales.ForRequest(r)
	mods := d.modes.Modules()
	out := Modules{
		Version: mods.Version, Features: make([]FeatureModule, len(mods.Features)), Problems: make([]ModeProblem, len(mods.Problems)),
		Restart: RestartState{Available: d.restart != nil && d.restart.Available(), StartedAt: d.started},
	}
	label := func(key, value string) (core.Msg, bool) {
		i := slices.IndexFunc(mods.Features, func(m ModuleMode) bool { return m.Name == key })
		if i < 0 || value != "" {
			return core.Msg{}, false
		}
		return mods.Features[i].Label, true
	}
	for i, e := range mods.Problems {
		out.Problems[i].Text = p.Sentence(p.FieldError(e, label))
		if _, known := label(e.Field(), ""); known {
			out.Problems[i].Key = e.Field()
		}
	}
	rows := d.health.Health(r.Context())
	for i := range mods.Features {
		out.Features[i] = d.featureModule(p, &mods.Features[i], rows)
	}
	return writeJSON(w, out)
}

// featureModule is m's row of GET /api/modules, with the problems and silent switches of its
// health row in rows (none when it has no row).
func (d *Dashboard) featureModule(p *i18n.Printer, m *ModuleMode, rows []core.ModuleHealth) FeatureModule {
	f := FeatureModule{
		Name: m.Name, Label: p.Text(m.Label), Modes: make([]string, len(m.Modes)),
		Running: string(m.Running), Stored: string(m.Stored), Problems: []HealthProblem{}, Silent: []SilentSwitch{},
	}
	if m.OffNote.ID != "" || m.OffNote.Pattern != "" {
		f.OffNote = p.Text(m.OffNote)
	}
	if m.OnNote.ID != "" || m.OnNote.Pattern != "" {
		f.OnNote = p.Text(m.OnNote)
	}
	for i, mode := range m.Modes {
		f.Modes[i] = string(mode)
	}
	if i := slices.IndexFunc(rows, func(h core.ModuleHealth) bool { return h.Module == m.Name }); i >= 0 {
		f.Problems = d.healthProblems(p, rows[i].Health.Problems)
		f.Silent = d.silentSwitches(p, rows[i].Health.Silent)
	}
	return f
}

// features are the feature modules v can open something of (Me.Features).
func (d *Dashboard) features(p *i18n.Printer, v webapi.Viewer) []Feature {
	out := []Feature{}
	if d.modes == nil {
		return out
	}
	settings := v.Can(capSettingsView)
	mods := d.modes.Modules().Features
	for i := range mods {
		m := &mods[i]
		if settings || slices.ContainsFunc(d.sections, func(s *webapi.Section) bool { return s.Name == m.Name && v.Can(s.Cap) }) {
			out = append(out, Feature{Name: m.Name, Title: p.Text(m.Label), Mode: string(m.Running), Group: m.Group, Access: m.Access})
		}
	}
	return out
}

// silentSwitches are keys, a health row's Silent, with their labels rendered by p (Deps.Silent);
// [] none.
func (d *Dashboard) silentSwitches(p *i18n.Printer, keys []string) []SilentSwitch {
	out := make([]SilentSwitch, len(keys))
	for i, k := range keys {
		name, state := core.Literal(k), core.Literal(k)
		if d.silent != nil {
			name, state = d.silent(k)
		}
		out[i] = SilentSwitch{Key: k, Name: p.Text(name), Label: p.Text(state)}
	}
	return out
}

// restartNow answers POST /api/restart: 202 and the restart begun, audited; 409 restart_refused
// while the bot runs for less than a minute, once it is shutting down, or when its restart policy
// wouldn't start it again (nothing to restart it then).
func (d *Dashboard) restartNow(w http.ResponseWriter, r *http.Request) error {
	webapi.SetAuditSummary(r, d.serverText(msgAuditRestartRefused()))
	refuse := func(m core.Msg) error {
		return &webapi.Error{Status: http.StatusConflict, Code: CodeRestartRefused, Msg: m}
	}
	switch {
	case d.restart == nil || !d.restart.Available():
		return refuse(msgRestartUnavailable())
	case d.now().Sub(d.started) < minRestartUptime:
		return refuse(msgRestartTooEarly())
	}
	if err := d.restart.Restart(); err != nil {
		if errors.Is(err, ErrShuttingDown) {
			return refuse(msgRestartShuttingDown())
		}
		return err //nolint:wrapcheck // main's restarter names its own failure
	}
	webapi.SetAuditSummary(r, d.serverText(msgAuditRestart()))
	if err := webapi.WriteJSON(w, http.StatusAccepted, struct{}{}); err != nil {
		return err //nolint:wrapcheck // the answer's write, as writeJSON's
	}
	return nil
}
