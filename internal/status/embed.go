package status

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// Bounds of the embed: Discord's for a field's value and for all its text together, in UTF-16
// units, and this command's own.
const (
	maxValue    = 1024
	maxChars    = 6000
	maxProblems = 15  // modules with a field of their own
	maxName     = 100 // a label, a subject, a figure's value
	maxText     = 400 // a problem's text
)

// Embed builds the status embed, rendered by p (ADR 0006, 2026-12-22): version, uptime, gateway
// ping (to the millisecond), a field per module with problems, the worst first, then the running
// features with their headline figures, the services that are OK and the features that are off.
// Problem fields that don't fit Discord's limits are counted in the footer. silent names the
// silent inner switches. The colour is the worst state of any row.
func Embed(p *i18n.Printer, version string, started time.Time, ping time.Duration, rows []core.ModuleHealth,
	silent SilentLabel,
) discord.Embed {
	r := renderer{p: p, silent: silent}
	bad, features, services, off := r.sort(rows)
	worst := core.StateOK
	if len(bad) > 0 {
		worst = bad[0].State
	}
	e := discord.NewEmbed().
		WithTitle(p.Text(msgTitle(version))).
		WithColor(map[core.State]int{
			core.StateOK: discordfmt.ColorBlue, core.StateDegraded: discordfmt.ColorOrange, core.StateDown: discordfmt.ColorRed,
		}[worst]).
		AddField(p.Text(msgUpSince()), discordfmt.Relative(started), true).
		AddField(p.Text(msgGatewayPing()), p.Text(msgPing(ping.Round(time.Millisecond))), true)
	var lists []discord.EmbedField
	for _, f := range []struct {
		name  core.Msg
		value string
	}{
		{msgFeatures(), r.lines(features)}, {msgServices(), r.names(services)}, {msgOff(), r.names(off)},
	} {
		if f.value != "" {
			lists = append(lists, discord.EmbedField{Name: p.Text(f.name), Value: f.value})
		}
	}
	// The longest the footer gets, whether or not it is needed.
	room := maxChars - discordfmt.Units(e.Title) - discordfmt.Units(p.Text(msgMoreModules(len(bad))))
	for _, f := range slices.Concat(e.Fields, lists) {
		room -= fieldUnits(f)
	}
	shown := 0
	for _, m := range bad {
		f := r.problems(m)
		if room -= fieldUnits(f); room < 0 || shown == maxProblems {
			break
		}
		e.Fields = append(e.Fields, f)
		shown++
	}
	e.Fields = append(e.Fields, lists...)
	if shown < len(bad) {
		e = e.WithFooterText(p.Text(msgMoreModules(len(bad) - shown)))
	}
	return e
}

func fieldUnits(f discord.EmbedField) int {
	return discordfmt.Units(f.Name) + discordfmt.Units(f.Value)
}

// renderer renders a report's parts in Discord's markdown.
type renderer struct {
	p      *i18n.Printer
	silent SilentLabel
}

// sort splits rows: bad those with problems, the worst first; features a line each of those running;
// services the names of those that are OK; off the names of the features that are off.
func (r *renderer) sort(rows []core.ModuleHealth) (bad []*core.ModuleHealth, features, services, off []string) {
	for i := range rows {
		m := &rows[i]
		switch m.Mode {
		case core.ModeOff:
			off = append(off, r.text(m.Label, maxName))
			continue
		case "":
			if m.State == core.StateOK {
				services = append(services, r.text(m.Label, maxName))
			}
		case core.ModeOn, core.ModeShadow:
			features = append(features, r.feature(m))
		}
		if m.State != core.StateOK {
			bad = append(bad, m)
		}
	}
	slices.SortStableFunc(bad, func(a, b *core.ModuleHealth) int { return cmp.Compare(b.State, a.State) })
	return bad, features, services, off
}

// feature is a running feature's line: its name, mode, silent switches and headline figures.
func (r *renderer) feature(m *core.ModuleHealth) string {
	parts := []string{"**" + r.text(m.Label, maxName) + "**"}
	if m.Mode == core.ModeShadow {
		parts = append(parts, r.p.Text(msgShadow()))
	}
	for _, k := range m.Health.Silent {
		parts = append(parts, r.text(r.silent.label(k), maxName))
	}
	for i := range m.Health.Groups {
		for _, f := range m.Health.Groups[i].Figures {
			if f.Headline {
				parts = append(parts, r.p.Text(msgSubject(r.text(f.Label, maxName), r.value(f.Value))))
			}
		}
	}
	return r.join(parts)
}

// problems is the field of a module with problems, a line each.
func (r *renderer) problems(m *core.ModuleHealth) discord.EmbedField {
	lines := make([]string, len(m.Health.Problems))
	for i := range m.Health.Problems {
		lines[i] = r.problem(&m.Health.Problems[i])
	}
	return discord.EmbedField{
		Name: r.p.Text(msgProblemTitle(r.text(m.Label, maxName), m.State.String())), Value: r.lines(lines),
	}
}

// problem is one problem: what it is about, what is wrong, when it is tried again and the invite
// link that fixes it.
func (r *renderer) problem(pr *core.Problem) string {
	text := r.text(pr.Text, maxText)
	if pr.Subject != nil {
		text = r.p.Text(msgSubject(r.value(pr.Subject), text))
	}
	parts := []string{text}
	if !pr.Retry.IsZero() {
		parts = append(parts, discordfmt.Relative(pr.Retry))
	}
	if f := pr.Fix; f != nil && f.Invite != "" {
		action := msgGrant()
		if f.Join {
			action = msgAdd()
		}
		parts = append(parts, link(r.text(action, maxName), f.Invite))
	}
	return r.join(parts)
}

// value is v: an ID as its mention, a time relative, a link masked.
func (r *renderer) value(v core.Value) string {
	switch v := v.(type) {
	case core.Msg:
		return r.text(v, maxName)
	case core.Count:
		return r.text(v.Msg(), maxName)
	case core.Ratio:
		return r.text(v.Msg(), maxName)
	case core.At:
		if t := time.Time(v); !t.IsZero() {
			return discordfmt.Relative(t)
		}
		return r.text(core.MsgHealthNever(), maxName)
	case core.Link:
		return link(r.text(v.Text, maxName), v.URL)
	case core.ChannelID:
		return discord.ChannelMention(snowflake.ID(v))
	case core.RoleID:
		return discord.RoleMention(snowflake.ID(v))
	case core.UserID:
		return discord.UserMention(snowflake.ID(v))
	case core.List:
		items := make([]string, len(v))
		for i := range v {
			items[i] = r.value(v[i])
		}
		return r.p.List(items)
	}
	return ""
}

// text is m, whose arguments may come from outside, on one line without a mention, a link or
// markdown of its own, in at most room UTF-16 units.
func (r *renderer) text(m core.Msg, room int) string {
	return discordfmt.Cut(discordfmt.Defuse(discordfmt.Plain(r.p.Text(m))), room, discordfmt.EscapeInline)
}

func link(text, url string) string { return "[" + text + "](" + url + ")" }

// join is parts joined by status.list, pairwise from the end: a · (b · c). parts isn't empty.
func (r *renderer) join(parts []string) string {
	m := core.Literal(parts[len(parts)-1])
	for i := len(parts) - 2; i >= 0; i-- {
		m = msgList(core.Literal(parts[i]), m)
	}
	return r.p.Text(m)
}

// lines is items, a line each, cut to a field's value: "and N more" for those that don't fit.
func (r *renderer) lines(items []string) string {
	return r.fit(items, func(s []string) string { return strings.Join(s, "\n") })
}

// names is items on one line, cut likewise.
func (r *renderer) names(items []string) string { return r.fit(items, r.p.List) }

func (r *renderer) fit(items []string, join func([]string) string) string {
	s := join(items)
	for n := len(items) - 1; discordfmt.Units(s) > maxValue && n >= 0; n-- {
		s = join(append(slices.Clone(items[:n]), r.p.Text(core.MsgHealthMore(len(items)-n))))
	}
	return s
}
