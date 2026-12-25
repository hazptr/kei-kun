package tags

import (
	"github.com/hazptr/kei-kun/internal/tagtext"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// source is the tags as other features read them (tagtext.Source, ADR 0023 amendment
// autoresp-tag), from the index.
type source struct {
	index    *index
	renderer renderer
}

var _ tagtext.Source = source{}

// Source is m's tags for other features, whatever m's mode: Shadow silences what the module
// answers itself.
func (m *Module) Source() tagtext.Source { return source{index: m.index, renderer: m.renderer} }

// State implements tagtext.Source.
func (s source) State() tagtext.State {
	if s.index.get() == nil {
		return tagtext.StateLoading
	}
	return tagtext.StateReady
}

// Tag implements tagtext.Source.
func (s source) Tag(id int64) (tagtext.Tag, bool) {
	t, ok := s.index.get().tag(id)
	if !ok {
		return tagtext.Tag{}, false
	}
	return tagtext.Tag{ID: t.id, Name: t.name}, true
}

// Named implements tagtext.Source.
func (s source) Named(name string) (tagtext.Tag, bool) {
	t, ok := s.index.get().lookup(cleanName(name))
	if !ok {
		return tagtext.Tag{}, false
	}
	return tagtext.Tag{ID: t.id, Name: t.name}, true
}

// Tags implements tagtext.Source.
func (s source) Tags() []tagtext.Tag {
	snap := s.index.get()
	if snap == nil {
		return nil
	}
	out := make([]tagtext.Tag, len(snap.primaries))
	for i, t := range snap.primaries {
		out[i] = tagtext.Tag{ID: t.id, Name: t.name}
	}
	return out
}

// Answer implements tagtext.Source.
func (s source) Answer(id int64, c tagtext.Caller) (tagtext.Answer, bool) {
	t, ok := s.index.get().tag(id)
	if !ok {
		return tagtext.Answer{}, false
	}
	r := s.renderer.render(t, c, "")
	return tagtext.Answer{Content: r.text, Embed: r.embed, Mentions: r.mention, Template: r.template}, true
}

// MayUse implements tagtext.Source, by the Tags page's rule.
func (s source) MayUse(v webapi.Viewer, id int64) bool {
	t, ok := s.index.get().tag(id)
	if !ok {
		return false
	}
	as := viewerOf(v)
	return as.may(t.roles)
}
