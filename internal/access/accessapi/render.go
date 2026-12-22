package accessapi

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// maxPost is the most a mod-log post's text holds, in UTF-16 units: Discord's message limit.
const maxPost = 2000

// roleText names a role in a change line.
type roleText func(id snowflake.ID) string

// roleText names roles as "@name" from the cache (the ID when it isn't there), or for the mod log
// (mention) as role mentions, which the post pings nobody with; @everyone is "@everyone" either way.
func (a *API) roleText(mention bool) roleText {
	names := map[snowflake.ID]string{}
	if !mention {
		for r := range a.roles.Roles(a.guild) {
			names[r.ID] = r.Name
		}
	}
	return func(id snowflake.ID) string {
		switch {
		case id == a.guild && mention:
			return discordfmt.Defuse("@everyone")
		case id == a.guild:
			return "@everyone"
		case mention:
			return "<@&" + id.String() + ">"
		}
		if n, ok := names[id]; ok {
			return "@" + n
		}
		return id.String()
	}
}

// describe words each change from base to next, one line each, with p; resetKeys (an invalid
// document's) add a line per key when there are no changes to word.
func (a *API) describe(p *i18n.Printer, role roleText, changes []access.Change, resetKeys []string, base, next access.Settings) []string {
	var out []string
	for i := range changes {
		ch := &changes[i]
		out = append(out, p.Text(msgChange(a.subject(p, *ch, base, next), strings.Join(a.parts(p, role, ch, base, next), p.Text(msgSepParts())))))
	}
	if len(changes) == 0 {
		for _, k := range resetKeys {
			out = append(out, p.Text(msgChange(k, p.Text(msgPartReset()))))
		}
	}
	return out
}

// subject names what a change is about: a group, a capability or a scope by its label.
func (a *API) subject(p *i18n.Printer, ch access.Change, base, next access.Settings) string {
	cat := a.svc.Catalog()
	switch ch.Kind {
	case access.KindStaff:
		m, _ := access.BuiltinName(core.GroupStaff)
		return p.Text(m)
	case access.KindModerators:
		m, _ := access.BuiltinName(core.GroupModerators)
		return p.Text(m)
	case access.KindGroup:
		name := groupName(next, ch.ID)
		if ch.Removed {
			name = groupName(base, ch.ID)
		}
		return p.Text(msgSubjectGroup(name))
	case access.KindGrant:
		if cp, ok := cat.Capability(core.CapID(ch.ID)); ok {
			return p.Text(cp.Label)
		}
	case access.KindScope:
		if sc, ok := cat.Scope(core.ScopeID(ch.ID)); ok {
			return p.Text(sc.Label)
		}
	}
	return ch.ID
}

// parts words what a change did: added or removed, renamed, groups and roles gained and lost,
// hand on or off.
func (a *API) parts(p *i18n.Printer, role roleText, ch *access.Change, base, next access.Settings) []string {
	if ch.Removed {
		if ch.Kind == access.KindGroup {
			return []string{p.Text(msgPartRemoved())}
		}
		return []string{p.Text(msgPartReset())}
	}
	out := headPart(p, ch)
	group := func(id string) string {
		if m, ok := access.BuiltinName(core.GroupID(id)); ok {
			return p.Text(m)
		}
		if n := groupName(next, id); n != id {
			return n
		}
		return groupName(base, id)
	}
	for _, g := range ch.AddGroups {
		out = append(out, p.Text(msgPartAdd(group(g))))
	}
	for _, g := range ch.DropGroups {
		out = append(out, p.Text(msgPartDrop(group(g))))
	}
	for _, r := range ch.AddRoles {
		out = append(out, p.Text(msgPartAdd(role(r))))
	}
	for _, r := range ch.DropRoles {
		out = append(out, p.Text(msgPartDrop(role(r))))
	}
	if ch.Hand != nil {
		hand := msgPartHandOff()
		if *ch.Hand {
			hand = msgPartHandOn()
		}
		out = append(out, p.Text(hand))
	}
	if len(out) == 0 { // an override naming nobody: the owner and Administrators only
		out = append(out, p.Text(msgPartNobody()))
	}
	return out
}

// headPart is a change's first part: added, an override, renamed; none for another change.
func headPart(p *i18n.Printer, ch *access.Change) []string {
	switch {
	case ch.Added && ch.Kind == access.KindGroup:
		return []string{p.Text(msgPartAdded())}
	case ch.Added:
		return []string{p.Text(msgPartOverride())}
	case ch.Name != "":
		return []string{p.Text(msgPartRenamed(ch.Name))}
	}
	return nil
}

// postModLog posts a saved change to the mod log (shared.log_mod), in the server's language,
// role names as mentions that ping nobody, group names defused; nothing while the log is off or
// the shared group invalid.
func (a *API) postModLog(r *http.Request, user snowflake.ID, changes []access.Change, resetKeys []string, base, next access.Settings) {
	if a.shared == nil {
		return
	}
	ch := a.shared.Current().Logs.Mod
	if ch == 0 {
		return
	}
	server := a.locales.ForServer()
	plain := func(d access.Settings) access.Settings {
		out := d
		out.Groups = make([]access.Group, len(d.Groups))
		for i, g := range d.Groups {
			g.Name = discordfmt.Inline(g.Name)
			out.Groups[i] = g
		}
		return out
	}
	named := slices.Clone(changes)
	for i := range named {
		named[i].Name = discordfmt.Inline(named[i].Name)
	}
	lines := a.describe(server, a.roleText(true), named, resetKeys, plain(base), plain(next))
	text := server.Text(msgLogChanged(joinLines(server, lines), user.String()))
	if discordfmt.Units(text) > maxPost {
		text = discordfmt.Cut(text, maxPost, func(s string) string { return s })
	}
	ctx := context.WithoutCancel(r.Context())
	a.log.InfoContext(ctx, "access changed", slog.Uint64("by", uint64(user)), slog.Int("changes", len(lines)))
	a.posts.Enqueue(ctx, ch, logpost.Post{Content: text})
}
