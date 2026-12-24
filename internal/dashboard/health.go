package dashboard

import (
	"cmp"
	"net/http"
	"slices"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// status answers GET /api/status: the host's health report and the gateway, as /status shows them,
// with every problem and figure for every viewer.
func (d *Dashboard) status(w http.ResponseWriter, r *http.Request) error {
	p := d.locales.ForRequest(r)
	rows := d.inModulesOrder(d.health.Health(r.Context()))
	out := Status{
		Version: d.version, StartedAt: d.started,
		Gateway: GatewayStatus{State: d.gateway.Status().String(), LatencyMs: d.gateway.Latency().Milliseconds()},
		Modules: make([]ModuleStatus, len(rows)),
	}
	for i := range rows {
		out.Modules[i] = d.moduleStatus(p, &rows[i])
	}
	return writeJSON(w, out)
}

// inModulesOrder is rows with the feature modules first, in the modules group's order, as the
// navigation lists them; the core services follow in the report's.
func (d *Dashboard) inModulesOrder(rows []core.ModuleHealth) []core.ModuleHealth {
	if d.modes == nil {
		return rows
	}
	mods := d.modes.Modules().Features
	at := make(map[string]int, len(mods))
	for i := range mods {
		at[mods[i].Name] = i
	}
	place := func(row *core.ModuleHealth) int {
		if i, ok := at[row.Module]; ok {
			return i
		}
		return len(mods)
	}
	out := slices.Clone(rows)
	slices.SortStableFunc(out, func(a, b core.ModuleHealth) int { return cmp.Compare(place(&a), place(&b)) })
	return out
}

func (d *Dashboard) moduleStatus(p *i18n.Printer, row *core.ModuleHealth) ModuleStatus {
	h, host := &row.Health, &row.Host
	m := ModuleStatus{
		Module: row.Module, Label: p.Text(row.Label), Mode: string(row.Mode), Group: row.Group, State: row.State.String(),
		Problems: d.healthProblems(p, h.Problems), Silent: d.silentSwitches(p, h.Silent),
		Groups: make([]HealthGroup, len(h.Groups)), Queues: make([]HealthQueue, len(h.Queues)),
		Host: HostStats{
			Handled: host.Handled, Errors: host.Errors, Panics: host.Panics, Queued: host.Queued,
			QueuedBytes: host.QueuedBytes, Dropped: host.Dropped, DroppedProtected: host.DroppedProtected,
			Discarded: host.Discarded, JobRestarts: host.JobRestarts,
		},
	}
	for i := range h.Groups {
		g := &h.Groups[i]
		m.Groups[i] = HealthGroup{Title: d.subject(p, g.Title), State: g.State.String(), Figures: make([]HealthFigure, len(g.Figures))}
		for j, f := range g.Figures {
			m.Groups[i].Figures[j] = HealthFigure{Label: p.Text(f.Label), Value: d.healthValue(p, f.Value), Headline: f.Headline, Technical: f.Technical}
		}
	}
	for i := range h.Queues {
		q := &h.Queues[i]
		m.Queues[i] = HealthQueue{
			Label: p.Text(q.Label), Waiting: q.Waiting, Max: q.Max, Bytes: int64(q.Bytes), OldestAt: orNull(q.OldestAt),
			Dropped: q.Dropped, DroppedProtected: q.DroppedProtected, Failed: q.Failed, Expired: q.Expired,
		}
	}
	return m
}

func (d *Dashboard) healthProblems(p *i18n.Printer, problems []core.Problem) []HealthProblem {
	out := make([]HealthProblem, len(problems))
	for i := range problems {
		pr := &problems[i]
		out[i] = HealthProblem{
			State: pr.State.String(), Subject: d.subject(p, pr.Subject), Text: p.Text(pr.Text), Retry: orNull(pr.Retry), Part: pr.Part,
		}
		if f := pr.Fix; f != nil {
			out[i].Fix = &HealthFix{Invite: f.Invite, Join: f.Join, Group: f.Group, Key: f.Key}
			if f.Group != "" {
				out[i].Fix.Title = p.Text(d.titles(f.Group))
			}
		}
	}
	return out
}

// subject is v as healthValue renders it; nil for none.
func (d *Dashboard) subject(p *i18n.Printer, v core.Value) *HealthValue {
	if v == nil {
		return nil
	}
	out := d.healthValue(p, v)
	return &out
}

// healthValue renders v for the request: an ID by its name in the bot's caches, never a REST call.
func (d *Dashboard) healthValue(p *i18n.Printer, v core.Value) HealthValue {
	switch v := v.(type) {
	case core.Msg:
		return HealthValue{Text: p.Text(v)}
	case core.Count:
		return HealthValue{Text: p.Text(v.Msg())}
	case core.Ratio:
		return HealthValue{Text: p.Text(v.Msg()), N: &v.N, Of: &v.Of}
	case core.At:
		if t := time.Time(v); !t.IsZero() {
			return HealthValue{At: &t}
		}
		return HealthValue{Text: p.Text(core.MsgHealthNever())}
	case core.Link:
		return HealthValue{Text: p.Text(v.Text), URL: v.URL}
	case core.ChannelID:
		if c, ok := d.names.Channel(snowflake.ID(v)); ok {
			return HealthValue{Text: "#" + c.Name()}
		}
		return HealthValue{Text: p.Text(msgUnknownChannel(snowflake.ID(v).String()))}
	case core.RoleID:
		if r, ok := d.names.Role(d.store.guildID, snowflake.ID(v)); ok {
			return HealthValue{Text: r.Name}
		}
		return HealthValue{Text: p.Text(msgUnknownRole(snowflake.ID(v).String()))}
	case core.UserID:
		if m, ok := d.names.Member(d.store.guildID, snowflake.ID(v)); ok {
			return HealthValue{Text: m.EffectiveName()}
		}
		return HealthValue{Text: p.Text(msgUnknownMember(snowflake.ID(v).String()))}
	case core.List:
		items := make([]string, len(v))
		for i := range v {
			items[i] = d.healthValue(p, v[i]).Text
		}
		return HealthValue{Text: p.List(items)}
	}
	return HealthValue{}
}

// orNull is t for JSON, null for the zero time.
func orNull(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
