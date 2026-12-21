package settingsapi

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// wireGroup is doc, a document of g, as viewer v sees it: its text (title, sections, labels,
// help, choice labels) and problems rendered by p, channels named only where sees says the
// viewer may see them.
func (a *API) wireGroup(g Editor, doc settings.Doc, v webapi.Viewer, p settings.Printer, sees channelView,
) (Group, error) {
	defaults, err := g.Defaults()
	if err != nil {
		return Group{}, fmt.Errorf("defaults of settings group %s: %w", g.Name(), err)
	}
	fields := g.Fields()
	edits := v.Can(CapGroup(g.Name()))
	out := Group{
		Name: g.Name(), Module: g.Module(), Title: p.Text(g.Title()),
		Version: doc.Version, UpdatedAt: savedAt(doc.UpdatedAt), Via: doc.Via, Restart: doc.Restart || a.modeRestart(g),
		Problems: a.fieldErrors(p, fields, doc.Problems, sees),
		Sections: []Section{},
	}
	if doc.UpdatedBy != 0 {
		out.UpdatedBy = doc.UpdatedBy.String()
	}
	var ids []core.MsgID // the sections' message IDs, in out.Sections' order
	for i := range fields {
		f := &fields[i]
		def := defaults[f.Key]
		value, stored := doc.Values[f.Key]
		if !stored {
			value = def
		}
		field := Field{
			Key: f.Key, Kind: Kind(f.Kind), Label: p.Text(f.Label), Help: p.Text(f.Help),
			Value: value, Default: def,
			Stored: stored, IsDefault: settings.SameValue(*f, value, def),
			Optional: f.Optional, MaxLen: f.MaxLen, Multiline: f.Multiline,
			Shadow: f.Shadow, UnsetOff: f.UnsetOff, Protected: f.Protected, ReadOnly: !edits || f.Protected && !v.Can(CapProtected),
			Items:    make([]Item, len(f.Items)),
			MaxItems: f.MaxItems,
		}
		field.Choices = wireChoices(p, f.Choices)
		if f.Placeholder.ID != "" {
			field.Placeholder = p.Text(f.Placeholder)
		}
		for i := range f.Items {
			it := &f.Items[i]
			field.Items[i] = Item{
				Key: it.Key, Kind: Kind(it.Kind), Label: p.Text(it.Label), Help: p.Text(it.Help),
				Choices:  wireChoices(p, it.Choices),
				Optional: it.Optional, MaxLen: it.MaxLen, ChannelTypes: wireChannelTypes(it.ChannelTypes),
				NaturalKey: it.NaturalKey,
			}
		}
		field.ChannelTypes = wireChannelTypes(f.ChannelTypes)
		// CheckSpec keeps a section's fields together.
		if n := len(out.Sections); n == 0 || fields[i-1].Section.ID != f.Section.ID {
			out.Sections = append(out.Sections, Section{Title: p.Text(f.Section), Fields: []Field{}, Scopes: []ScopeLine{}})
			ids = append(ids, f.Section.ID)
		}
		s := &out.Sections[len(out.Sections)-1]
		s.Fields = append(s.Fields, field)
	}
	a.addScopes(&out, ids, g.Scopes(), p)
	return out, nil
}

// addScopes adds the group's scope lines to out: each under its section, after the fields; a
// section no field has gets a heading of its own, after the others. A scope the access service
// doesn't know (never, for a registered module: the host refuses one) shows no line.
func (a *API) addScopes(out *Group, ids []core.MsgID, scopes []settings.ScopeInfo, p settings.Printer) {
	for _, sc := range scopes {
		as, ok := a.scopes.Assignment(sc.Scope)
		if !ok {
			continue
		}
		line := ScopeLine{Scope: string(sc.Scope), Label: p.Text(as.Label), Groups: make([]string, len(as.Groups)), IsDefault: as.Default}
		for i, g := range as.Groups {
			line.Groups[i] = p.Text(g)
		}
		k := slices.Index(ids, sc.Section.ID)
		if k < 0 {
			out.Sections = append(out.Sections, Section{Title: p.Text(sc.Section), Fields: []Field{}, Scopes: []ScopeLine{}})
			ids = append(ids, sc.Section.ID)
			k = len(ids) - 1
		}
		out.Sections[k].Scopes = append(out.Sections[k].Scopes, line)
	}
}

// fieldErrors are problems as the form shows them (webapi.FieldErrors: code the message ID),
// rendered by p: settings by label, choices by label, roles by name and channels by name where
// sees allows (else the bare ID), from the cache.
func (a *API) fieldErrors(p settings.Printer, fields []settings.FieldInfo, problems []core.FieldError, sees channelView,
) []webapi.FieldError {
	errs := make([]error, len(problems))
	for i, e := range problems {
		errs[i] = e
	}
	out := webapi.FieldErrors(errors.Join(errs...), func(e core.FieldError) string {
		return settings.FormMessage(p, fields, e, a.names(sees))
	})
	if out == nil {
		return []webapi.FieldError{}
	}
	return out
}

// names gives a role's name ("@name") and, where sees allows, a channel's ("#name") from the
// cache; a hidden or unknown channel shows as its ID.
func (a *API) names(sees channelView) settings.Names {
	return func(kind settings.Kind, id snowflake.ID) (string, bool) {
		switch kind {
		case settings.KindRole, settings.KindRoles:
			if r, ok := a.cache.Role(a.guildID, id); ok {
				return "@" + r.Name, true
			}
		case settings.KindChannel, settings.KindChannels:
			if c, ok := a.cache.Channel(id); ok && c.GuildID() == a.guildID && sees(c) {
				return "#" + c.Name(), true
			}
		default:
		}
		return "", false
	}
}

// channelView reports whether the viewer may see a channel of the guild: the one predicate the
// pickers, values and messages share.
type channelView func(c discord.GuildChannel) bool

// channelView is v's: every channel for the owner or an Administrator; for another viewer a
// channel they have View Channel on, from the session member's roles (as of its last access
// check), the cached roles' permissions and the channel's overwrites. A thread has no overwrites
// of its own, so it goes by its parent: a public thread is
// seen with its parent, a private one only by those who may also manage threads there (thread
// membership isn't cached).
func (a *API) channelView(v webapi.Viewer) channelView {
	if v.Member.OwnerOrAdmin() {
		return func(discord.GuildChannel) bool { return true }
	}
	m := discord.Member{User: discord.User{ID: v.UserID}, GuildID: a.guildID, RoleIDs: v.Member.RoleIDs}
	return func(c discord.GuildChannel) bool {
		if !isThread(c.Type()) {
			return a.cache.MemberPermissionsInChannel(c, m).Has(discord.PermissionViewChannel)
		}
		p := c.ParentID()
		if p == nil {
			return false
		}
		parent, ok := a.cache.Channel(*p)
		if !ok || parent.GuildID() != a.guildID || isThread(parent.Type()) {
			return false
		}
		perms := a.cache.MemberPermissionsInChannel(parent, m)
		if c.Type() == discord.ChannelTypeGuildPrivateThread {
			return perms.Has(discord.PermissionViewChannel, discord.PermissionManageThreads)
		}
		return perms.Has(discord.PermissionViewChannel)
	}
}

// wireChoices are an enum's choices on the wire, labels rendered by p ([] for none).
func wireChoices(p settings.Printer, cs []settings.Choice) []Choice {
	out := make([]Choice, len(cs))
	for i, c := range cs {
		out[i] = Choice{Value: c.Value, Label: p.Text(c.Label)}
	}
	return out
}

// wireChannelTypes are channel types as Discord's numbers ([] for none).
func wireChannelTypes(ts []discord.ChannelType) []int {
	out := make([]int, len(ts))
	for i, t := range ts {
		out[i] = int(t)
	}
	return out
}

// savedAt is t, nil for the zero time (a group never saved).
func savedAt(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
