package tags

import (
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/tagtext"
)

// TestSource: other features read the tags as a member calling them without arguments sees them,
// whatever the tag's roles, and count no use.
func TestSource(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOpts{noLoad: true})
	src := e.m.Source()
	if src.State() != tagtext.StateLoading || src.Tags() != nil {
		t.Errorf("before the first load: state %v, tags %v", src.State(), src.Tags())
	}
	if _, ok := src.Answer(1, tagtext.Caller{}); ok || src.MayUse(e.viewer(staffID), 1) {
		t.Error("an answer before the first load")
	}
	e.load()
	e.createWith("inner", "x", Options{AllowedRoles: []snowflake.ID{mgrRole}})
	id := e.createBody("guide", Body{
		Content: "{user} {mention} {channel} [{args}] {avatar}",
		Embed:   &Embed{Title: "For {user}{args}", Thumbnail: &reply.EmbedImage{URL: "{avatar}"}, Description: "{mention}"},
	})
	if got := src.Tags(); src.State() != tagtext.StateReady || len(got) != 2 || got[0] != (tagtext.Tag{ID: id, Name: "guide"}) {
		t.Errorf("state %v, tags %+v", src.State(), got)
	}
	inner := src.Tags()[1].ID
	who := tagtext.Caller{Name: "*Ann* <@5>", Mention: "<@7>", Channel: "<#8>", Avatar: "https://cdn.example/a.png"}
	a, ok := src.Answer(id, who)
	if !ok || a.Content != `\*Ann\* <@5\> <@7> <#8> [] https://cdn.example/a.png` || !a.Mentions ||
		a.Template != "{user} <@7> <#8> [] https://cdn.example/a.png" {
		t.Errorf("answer %+v", a)
	}
	if a.Embed == nil || a.Embed.Title != `For \*Ann\* <@5\>` || a.Embed.Description != "<@7>" || a.Embed.Thumbnail.URL != who.Avatar {
		t.Errorf("embed %+v", a.Embed)
	}
	if a, ok = src.Answer(inner, who); !ok || a.Content != "x" || a.Embed != nil || a.Mentions {
		t.Errorf("a restricted tag's answer %+v, %v", a, ok)
	}
	if !src.MayUse(e.viewer(managerID), inner) || src.MayUse(e.viewer(memberID), inner) || !src.MayUse(e.viewer(memberID), id) {
		t.Error("a viewer sees other tags than on the Tags page")
	}
	if tg, _ := e.tag(id); tg.Uses != 0 {
		t.Errorf("%d uses", tg.Uses)
	}

	ctx := t.Context()
	p, refusal, err := e.m.PrepareDelete(ctx, e.actor(staffID), id)
	if err != nil || refused(refusal) {
		t.Fatalf("%v, %q", err, refusal.English())
	}
	if _, refusal, err = p.Run(ctx); err != nil || refused(refusal) {
		t.Fatalf("%v, %q", err, refusal.English())
	}
	e.m.Reload(ctx)
	if _, ok = src.Tag(id); ok || strings.Contains(src.Tags()[0].Name, "guide") {
		t.Error("a deleted tag is still there")
	}
}

// TestSourceNamed: a tag by its name or an alias, whatever the case; none before the first load.
func TestSourceNamed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOpts{noLoad: true})
	src := e.m.Source()
	if _, ok := src.Named("guide"); ok {
		t.Error("a tag before the first load")
	}
	e.load()
	id := e.create("guide", "x", "help")
	want := tagtext.Tag{ID: id, Name: "guide"}
	for _, name := range []string{"guide", " Guide", "HELP"} {
		if got, ok := src.Named(name); !ok || got != want {
			t.Errorf("%q: %+v, %v", name, got, ok)
		}
	}
	for _, name := range []string{"", "guid"} {
		if got, ok := src.Named(name); ok {
			t.Errorf("%q: %+v", name, got)
		}
	}
}
