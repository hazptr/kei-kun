package autoresp

import (
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/tagtext"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// What a rule answers with (ADR 0023, amendment autoresp-tag): its own text, or one of the server's
// tags, read from the tags' source at every answer.

// answer is a rule's answer: the tag with the ID tag, or, for 0, the text.
type answer struct {
	text string
	tag  int64
}

// fill is the answer to a member whose message was matched with c; the zero rendered when there is
// nothing to send, the tag being gone included.
func (m *Module) fill(a answer, f filled, c captures) rendered {
	if a.tag == 0 {
		return render(a.text, f, c)
	}
	t, ok := m.tags.Answer(a.tag, tagtext.Caller{Name: f.name, Mention: f.mention, Channel: f.channel, Avatar: f.avatar})
	if !ok {
		return rendered{}
	}
	return renderTag(&t)
}

// renderTag is a tag's answer ready to send. A link the member's name brought into its content shows
// no preview, as in a text: with SUPPRESS_EMBEDS, or, with an embed of the tag's own, which that
// would hide, in <…>.
func renderTag(t *tagtext.Answer) rendered {
	out := rendered{text: t.Content, embed: t.Embed, mention: t.Mentions}
	if strings.TrimSpace(out.text) == "" {
		if out.embed == nil {
			return rendered{}
		}
		out.text = ""
	}
	if out.embed == nil {
		out.noEmbeds = newLink(out.text, t.Template)
	} else {
		out.text = cut(reply.WrapNewLinks(out.text, t.Template), MaxResponse)
	}
	return out
}

// cutWrapped is a link in <…> at a cut text's end, its > cut off.
var cutWrapped = regexp.MustCompile(`(?i)<https?://[^\s<>]*…$`)

// cut is s in at most room UTF-16 units, ending in "…" when cut. A link in <…> that the cut would
// open, and so make Discord preview, goes whole.
func cut(s string, room int) string {
	out := discordfmt.Cut(s, room, func(s string) string { return s })
	if out == s {
		return s
	}
	return cutWrapped.ReplaceAllString(out, "…")
}

// tagRef is the rule's tag as the dashboard shows it; nil for a rule with a text.
func (m *Module) tagRef(id int64) *TagRef {
	if id == 0 {
		return nil
	}
	ref := &TagRef{ID: id, State: tagsState(m.tags.State())}
	if t, ok := m.tags.Tag(id); ok {
		ref.Name = t.Name
	} else if ref.State == TagStateReady {
		ref.State = TagStateMissing
	}
	return ref
}

func tagsState(s tagtext.State) TagState {
	switch s {
	case tagtext.StateReady:
		return TagStateReady
	case tagtext.StateLoading:
		return TagStateLoading
	case tagtext.StateOff:
	}
	return TagStateOff
}

// tagProblem is what keeps a rule with the tag id from answering; false while nothing does, or the
// tags aren't loaded yet, which is their module's to report.
func (m *Module) tagProblem(id int64) (core.Msg, bool) {
	switch ref := m.tagRef(id); {
	case ref == nil:
	case ref.State == TagStateOff:
		return msgHealthTagsOff(), true
	case ref.State == TagStateMissing:
		return msgHealthTagMissing(), true
	}
	return core.Msg{}, false
}

// tagsNamed are the IDs of the tags with q in their name, without case; none for "".
func (m *Module) tagsNamed(q string) []int64 {
	out := []int64{}
	if q == "" {
		return out
	}
	q = strings.ToLower(q)
	for _, t := range m.tags.Tags() {
		if strings.Contains(strings.ToLower(t.Name), q) {
			out = append(out, t.ID)
		}
	}
	return out
}

// pickTags answers GET /tags: the tags the viewer may use, by name.
func (m *Module) pickTags(r *http.Request) (Tags, error) {
	v := webapi.ViewerOf(r)
	out := Tags{State: tagsState(m.tags.State()), Tags: []Tag{}}
	for _, t := range m.tags.Tags() {
		if m.tags.MayUse(v, t.ID) {
			out.Tags = append(out.Tags, Tag(t))
		}
	}
	return out, nil
}

// checkTag refuses in, saved as rule id (0: a new one), when it names a tag the viewer may not use
// or that isn't there, unless the rule has that tag already. The refusals of its other fields come
// with it.
func (m *Module) checkTag(r *http.Request, id int64, in *RuleInput) error {
	if in.TagID == nil || m.tags.MayUse(webapi.ViewerOf(r), *in.TagID) {
		return nil
	}
	if id != 0 {
		var kept bool
		ctx := r.Context()
		if err := m.reader(ctx, func(q db.DBTX) error {
			cur, ok, err := getRule(ctx, q, m.guild, id)
			kept = ok && cur.TagID == *in.TagID
			return err
		}); err != nil {
			return err
		}
		if kept {
			return nil
		}
	}
	_, bad := clean(in, m.guild)
	if !slices.ContainsFunc(bad, func(b webapi.Refusal) bool { return b.Field == fieldTag }) {
		bad.Add(fieldTag, m.tagUnavailable())
	}
	return bad
}

// tagUnavailable refuses a tag that isn't there, or that the viewer may not know of.
func (m *Module) tagUnavailable() core.Msg {
	if m.tags.State() == tagtext.StateOff {
		return msgTagsOff()
	}
	return msgTagUnavailable()
}

// cleanAnswer is the answer of in as saved, one of a text and a tag, with its refusals.
func cleanAnswer(response string, tagID *int64) (answer, webapi.Refusals) {
	var bad webapi.Refusals
	text := cleanResponse(response)
	blank := strings.TrimSpace(text) == ""
	switch {
	case tagID == nil:
		if blank {
			bad.Add(fieldResponse, msgResponseEmpty())
		}
		bad.Add(fieldResponse, responseLong(text))
		return answer{text: text}, bad
	case !blank:
		bad.Add(fieldTag, msgAnswerBoth())
	case *tagID <= 0:
		bad.Add(fieldTag, msgTagEmpty())
	}
	return answer{tag: *tagID}, bad
}

// testAnswer is the unsaved answer of a test, which may have no text yet, with its refusals: a tag
// the viewer may use.
func (m *Module) testAnswer(r *http.Request, req *Test) (answer, webapi.Refusals) {
	a, bad := cleanAnswer(req.Response, req.TagID)
	bad = slices.DeleteFunc(bad, func(b webapi.Refusal) bool { return b.Msg.ID == msgResponseEmpty().ID })
	if a.tag > 0 && len(bad) == 0 && !m.tags.MayUse(webapi.ViewerOf(r), a.tag) {
		bad.Add(fieldTag, m.tagUnavailable())
	}
	return a, bad
}
