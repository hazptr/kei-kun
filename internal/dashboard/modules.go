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

// capSettingsView is the settings section's view capability (settingsapi.CapView), which the
// Features page shares (ADR 0020 §5): the dashboard doesn't import the section.
const capSettingsView core.CapID = "settings.view"

// minRestartUptime is how long the bot runs before POST /api/restart is taken: a restart loop
// started by a bad click or a stale tab stops there.
const minRestartUptime = time.Minute

// ErrShuttingDown is what a Restarter's Restart returns once the bot is shutting down, a
// restart already asked for included.
var ErrShuttingDown = errors.New("shutting down")

// ModuleMode is one feature module as the Features page shows it (main's view over the modules
// group, the running modes and the last runs).
type ModuleMode struct {
	Name  string
	Label core.Msg // the modules group's label for it
	Modes []core.Mode
	// Running is the mode the module was built in; Stored the modules group's value now.
	Running, Stored core.Mode
	Since           time.Time // since when it runs so; zero: not recorded yet
	Group           string    // its settings group; "" none
	// Posting are the log categories it posts to now (their settings labels); nil for a module
	// without log categories, empty when none is set.
	Posting []core.Msg
	// OffNote is what its mode control shows under Off: what switching it off leaves behind;
	// zero for none.
	OffNote core.Msg
	// OnNote is what it shows under On: what the module does from the restart on; zero for none.
	OnNote core.Msg
}

// modulesView gives the Features page the feature modules, in the modules group's order, and
// the group's problems (main's).
type modulesView interface {
	Modules() (mods []ModuleMode, problems []core.FieldError)
}

// restarter restarts the process (main's): Available reports whether the container's restart
// policy starts it again; Restart begins the normal shutdown, after which the process exits for
// a restart, or returns ErrShuttingDown.
type restarter interface {
	Available() bool
	Restart() error
}

// modules answers GET /api/modules: each feature module's modes, running and stored, since
// when it runs so and its health row; the modules group's problems; the other health rows as
// core services; and whether a restart can be asked for.
func (d *Dashboard) modules(w http.ResponseWriter, r *http.Request) error {
	p := d.locales.ForRequest(r)
	out := Modules{Features: []FeatureModule{}, Problems: []string{}, Services: []ServiceModule{}}
	var mods []ModuleMode
	var problems []core.FieldError
	if d.modes != nil {
		mods, problems = d.modes.Modules()
	}
	for _, e := range problems {
		out.Problems = append(out.Problems, e.Render(nil, p.Text))
	}
	rows := d.health.Health(r.Context())
	for i := range mods {
		out.Features = append(out.Features, d.featureModule(p, &mods[i], rows))
	}
	for i := range rows {
		row := &rows[i]
		if row.Mode != "" || slices.ContainsFunc(mods, func(m ModuleMode) bool { return m.Name == row.Module }) {
			continue
		}
		out.Services = append(out.Services, ServiceModule{
			Name: row.Module, Label: p.Text(row.Label), State: row.State.String(), Problems: d.healthProblems(p, row.Health.Problems),
		})
	}
	out.Restart.Available = d.restart != nil && d.restart.Available()
	out.Restart.StartedAt = d.started
	return writeJSON(w, out)
}

// featureModule is m's row of GET /api/modules, its health from rows (OK when it has none).
func (d *Dashboard) featureModule(p *i18n.Printer, m *ModuleMode, rows []core.ModuleHealth) FeatureModule {
	f := FeatureModule{
		Name: m.Name, Label: p.Text(m.Label), Modes: make([]string, len(m.Modes)),
		Running: string(m.Running), Stored: string(m.Stored), State: core.StateOK.String(), Problems: []HealthProblem{},
		Silent: []SilentSwitch{}, Group: m.Group,
	}
	if m.OffNote.ID != "" || m.OffNote.Pattern != "" {
		f.OffNote = p.Text(m.OffNote)
	}
	if m.OnNote.ID != "" || m.OnNote.Pattern != "" {
		f.OnNote = p.Text(m.OnNote)
	}
	if m.Posting != nil {
		posting := make([]string, len(m.Posting))
		for i, c := range m.Posting {
			posting[i] = p.Text(c)
		}
		f.Posting = &posting
	}
	for i, mode := range m.Modes {
		f.Modes[i] = string(mode)
	}
	if !m.Since.IsZero() {
		since := m.Since
		f.Since = &since
	}
	if i := slices.IndexFunc(rows, func(h core.ModuleHealth) bool { return h.Module == m.Name }); i >= 0 {
		f.State, f.Problems = rows[i].State.String(), d.healthProblems(p, rows[i].Health.Problems)
		f.Silent = d.silentSwitches(p, rows[i].Health.Silent)
	}
	return f
}

// silentSwitches are keys, a health row's Silent, with their labels rendered by p (Deps.Silent);
// [] none.
func (d *Dashboard) silentSwitches(p *i18n.Printer, keys []string) []SilentSwitch {
	out := make([]SilentSwitch, len(keys))
	for i, k := range keys {
		label := core.Literal(k)
		if d.silent != nil {
			label = d.silent(k)
		}
		out[i] = SilentSwitch{Key: k, Label: p.Text(label)}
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
