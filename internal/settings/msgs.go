package settings

import (
	"strings"

	"github.com/hazptr/kei-kun/internal/core"
)

// English gives the English pattern of a catalog message and whether English has it
// ((*i18n.Catalog).English): the source of settings text, which has no accessors (ADR 0007 §5).
type English func(id core.MsgID) (pattern string, ok bool)

// The namespace of Shadow's and ExemptRoles' messages and of the sections they come with, owned
// by this package; no group may take its name (CheckSpec).
const builtinNamespace = "settings"

// MessageIDs are the IDs of s's text, each once, in spec order: the title
// <group>.settings.title; each section <group>.settings.section.<key> (sections "mode" and
// "exemptions" settings.settings.section.<key>); each field's <group>.settings.<key>.label and
// .help (Shadow's and ExemptRoles' under settings.settings.<key>), an enum's choices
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
	_, fields, _ := resolve(s, english)
	return fields, nil
}

// resolve is s's title and fields with their text from english, and the IDs english lacks or
// has with an empty or blank pattern, in spec order (such a message's Msg has the pattern
// english gave, if any).
func resolve[T core.Settings](s Spec[T], english English) (title core.Msg, fields []FieldInfo, missing []core.MsgID) {
	r := resolver{english: english}
	title = r.msg(core.MsgID(s.Name + ".settings.title"))
	fields = make([]FieldInfo, len(s.Fields))
	for i, f := range s.Fields {
		info := f.Info()
		ns := s.Name
		if info.builtin {
			ns = builtinNamespace
		}
		section := s.Name
		if info.section == sectionMode || info.section == sectionExemptions {
			section = builtinNamespace
		}
		info.Section = r.msg(core.MsgID(section + ".settings.section." + info.section))
		fields[i] = r.field(ns+".settings."+info.Key, info)
	}
	return title, fields, r.missing
}

// resolver looks up messages in english and keeps the IDs it lacks or has blank.
type resolver struct {
	english English
	missing []core.MsgID
}

func (r *resolver) msg(id core.MsgID) core.Msg {
	pattern, ok := r.english(id)
	if !ok || strings.TrimSpace(pattern) == "" {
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
