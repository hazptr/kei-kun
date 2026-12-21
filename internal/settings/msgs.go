package settings

import (
	"slices"
	"strings"

	"github.com/hazptr/kei-kun/internal/core"
)

// English gives the English pattern of a catalog message and whether English has it
// ((*i18n.Catalog).English): the source of settings text, which has no accessors (ADR 0007 §5).
type English func(id core.MsgID) (pattern string, ok bool)

// The namespace of the section Shadow comes with, owned by this package; no group may take its
// name (CheckSpec).
const builtinNamespace = "settings"

// MessageIDs are the IDs of s's text, each once, in spec order: the title
// <group>.settings.title; each section <group>.settings.section.<key> (section "mode"
// settings.settings.section.mode), a scope line's section among them; each field's
// <group>.settings.<key>.label and .help, a silent field's .silent (none for Shadow, whose label
// it is), a field with a placeholder's .placeholder, an enum's choices
// <group>.settings.<key>.<value> (none for a LiteralEnum's), and a records field's record fields
// <group>.settings.<key>.<item>.label, .help and .<value>. The English catalog must have each
// (CheckSpec).
func MessageIDs[T core.Settings](s Spec[T]) []core.MsgID {
	var ids []core.MsgID
	seen := map[core.MsgID]bool{}
	resolve(s, func(id core.MsgID) (string, bool) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
		return "", true
	})
	return ids
}

// Fields describes s's fields with their text resolved from english, as a group's Fields does,
// without a registry: for tests reading labels and choices. The error is CheckSpec's.
func Fields[T core.Settings](s Spec[T], english English) ([]FieldInfo, error) {
	if err := CheckSpec(s, english); err != nil {
		return nil, err
	}
	return resolve(s, english).fields, nil
}

// resolution is a spec's text resolved: its title, fields and scope lines, and the IDs the
// English catalog lacks or has with an empty or blank pattern, in spec order.
type resolution struct {
	title   core.Msg
	fields  []FieldInfo
	scopes  []ScopeInfo
	missing []core.MsgID
}

// resolve is s's title, fields and scope lines with their text from english, and the IDs
// english lacks or has with an empty or blank pattern, in spec order (such a message's Msg has
// the pattern english gave, if any).
func resolve[T core.Settings](s Spec[T], english English) resolution {
	r := resolver{english: english}
	title := r.msg(core.MsgID(s.Name + ".settings.title"))
	fields := make([]FieldInfo, len(s.Fields))
	for i, f := range s.Fields {
		info := f.Info()
		section := s.Name
		if info.section == sectionMode {
			section = builtinNamespace
		}
		info.Section = r.msg(core.MsgID(section + ".settings.section." + info.section))
		fields[i] = r.field(s.Name+".settings."+info.Key, info)
		switch {
		case info.Shadow:
			fields[i].Silent = fields[i].Label
		case info.silent:
			fields[i].Silent = r.msg(core.MsgID(s.Name + ".settings." + info.Key + ".silent"))
		}
		if info.placeholder {
			fields[i].Placeholder = r.msg(core.MsgID(s.Name + ".settings." + info.Key + ".placeholder"))
		}
	}
	scopes := make([]ScopeInfo, len(s.Scopes))
	for i, sc := range s.Scopes {
		scopes[i] = ScopeInfo{Scope: sc.Scope, Section: r.msg(core.MsgID(s.Name + ".settings.section." + sc.Section))}
	}
	return resolution{title: title, fields: fields, scopes: scopes, missing: r.missing}
}

// resolver looks up messages in english and keeps the IDs it lacks or has blank.
type resolver struct {
	english English
	missing []core.MsgID
}

func (r *resolver) msg(id core.MsgID) core.Msg {
	pattern, ok := r.english(id)
	if (!ok || strings.TrimSpace(pattern) == "") && !slices.Contains(r.missing, id) {
		r.missing = append(r.missing, id)
	}
	return core.Msg{ID: id, Pattern: pattern}
}

// field is info with its label, help and choice labels under base, and its record fields'
// under base.<item>.
func (r *resolver) field(base string, info FieldInfo) FieldInfo {
	info.Label = r.msg(core.MsgID(base + ".label"))
	info.Help = r.msg(core.MsgID(base + ".help"))
	for i := range info.Choices {
		if !info.literal {
			info.Choices[i].Label = r.msg(core.MsgID(base + "." + info.Choices[i].Value))
		}
	}
	for i := range info.Items {
		info.Items[i] = r.field(base+"."+info.Items[i].Key, info.Items[i])
	}
	return info
}
