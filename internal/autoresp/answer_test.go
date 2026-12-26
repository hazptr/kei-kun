package autoresp

import (
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/tagtext"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// fakeTag is a stored tag: {user}, {mention} and {avatar} are filled in its texts.
type fakeTag struct {
	id               int64
	name             string
	content          string
	embedTitle       string // "": no embed
	staffRestriction bool   // only staffID may use it
}

// fakeTags is the tags' source.
type fakeTags struct {
	state tagtext.State
	tags  []fakeTag // by name
}

var _ tagtext.Source = (*fakeTags)(nil)

func (f *fakeTags) find(id int64) (fakeTag, bool) {
	i := slices.IndexFunc(f.tags, func(t fakeTag) bool { return t.id == id })
	if f.state != tagtext.StateReady || i < 0 {
		return fakeTag{}, false
	}
	return f.tags[i], true
}

func (f *fakeTags) State() tagtext.State { return f.state }

func (f *fakeTags) Tag(id int64) (tagtext.Tag, bool) {
	t, ok := f.find(id)
	return tagtext.Tag{ID: t.id, Name: t.name}, ok
}

func (f *fakeTags) Named(name string) (tagtext.Tag, bool) {
	i := slices.IndexFunc(f.tags, func(t fakeTag) bool { return t.name == name })
	if i < 0 {
		return tagtext.Tag{}, false
	}
	return f.Tag(f.tags[i].id)
}

func (f *fakeTags) Tags() []tagtext.Tag {
	out := make([]tagtext.Tag, len(f.tags))
	for i, t := range f.tags {
		out[i] = tagtext.Tag{ID: t.id, Name: t.name}
	}
	return out
}

func (f *fakeTags) Answer(id int64, c tagtext.Caller) (tagtext.Answer, bool) {
	t, ok := f.find(id)
	if !ok {
		return tagtext.Answer{}, false
	}
	template := strings.NewReplacer("{mention}", c.Mention, "{channel}", c.Channel, "{avatar}", c.Avatar).Replace
	fill := func(s string) string { return strings.ReplaceAll(template(s), "{user}", discordfmt.Escape(c.Name)) }
	out := tagtext.Answer{Content: fill(t.content), Mentions: strings.Contains(t.content, "{mention}"), Template: template(t.content)}
	if t.embedTitle != "" {
		out.Embed = &discord.Embed{Title: fill(t.embedTitle)}
	}
	return out, true
}

func (f *fakeTags) MayUse(v webapi.Viewer, id int64) bool {
	t, ok := f.find(id)
	return ok && (!t.staffRestriction || v.UserID == staffID)
}

// tagged is input answering with tag id.
func tagged(name, pattern string, id int64) RuleInput {
	in := input(name, pattern, "")
	in.TagID = &id
	return in
}

// named posts content by memberID, whose nickname is nick.
func (e *env) named(nick, content string) discord.MessageCreate {
	e.t.Helper()
	if v := e.step(chanA, content, func(_ *core.Message, dm *discord.Message) { dm.Member.Nick = &nick }); v != core.Claim {
		e.t.Errorf("%q: verdict %v, want claim", content, v)
	}
	e.settle()
	return e.last()
}

// deletes is how many messages were deleted.
func (e *env) deletes() int {
	n := 0
	for _, m := range e.rest.Methods() {
		if m == discordtest.MethodDeleteMessage {
			n++
		}
	}
	return n
}

// TestTagAnswers: a rule posts its tag as it is now: renamed, edited, deleted, the module off.
func TestTagAnswers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tags.tags = []fakeTag{{id: 7, name: "guide", content: "Hi {mention}", embedTitle: "Guide"}}
	in := tagged("help", "help", 7)
	in.Reply, in.DeleteMessage, in.Cooldown = true, true, "10s"
	id := e.add(in)
	if r, _ := e.rule(id); r.TagID != 7 || r.Response != "" {
		t.Fatalf("stored tag %d, response %q", r.TagID, r.Response)
	}
	e.start()
	got := e.named("Ann", "help")
	if got.Content != "Hi <@"+memberID.String()+">" || len(got.Embeds) != 1 || got.Embeds[0].Title != "Guide" {
		t.Errorf("sent %q, embeds %+v", got.Content, got.Embeds)
	}
	if !reflect.DeepEqual(got.AllowedMentions, &discord.AllowedMentions{Users: []snowflake.ID{memberID}}) || got.MessageReference == nil {
		t.Errorf("allowed mentions %+v, reference %v", got.AllowedMentions, got.MessageReference)
	}
	if n := e.deletes(); n != 1 {
		t.Errorf("%d messages deleted, want the matched one", n)
	}
	e.named("Ann", "help")
	e.wantSent("in the cooldown", 1)

	e.clk.Advance(maxCooldown)
	e.tags.tags[0].name, e.tags.tags[0].content = "renamed", "New"
	if got = e.named("Ann", "help"); got.Content != "New" || got.AllowedMentions.Users != nil {
		t.Errorf("after a rename and an edit %q, allowed %+v", got.Content, got.AllowedMentions)
	}

	e.clk.Advance(maxCooldown)
	kept := e.tags.tags
	for name, gone := range map[string]fakeTags{
		"deleted":    {state: tagtext.StateReady},
		"off":        {state: tagtext.StateOff},
		"not loaded": {state: tagtext.StateLoading, tags: kept},
	} {
		*e.tags = gone
		e.named("Ann", "help")
		e.wantSent(name, 2)
	}
	if n := e.deletes(); n != 2 {
		t.Errorf("%d messages deleted, want none without an answer", n)
	}
	*e.tags = fakeTags{state: tagtext.StateReady, tags: kept}
	e.named("Ann", "help")
	e.wantSent("the tag back, no cooldown started without it", 3)
}

func TestTagShadow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tags.tags = []fakeTag{{id: 7, name: "guide", content: "x"}}
	e.add(tagged("help", "help", 7))
	e.m.EnterShadow()
	e.step(chanA, "help")
	if logs := e.logs.String(); !strings.Contains(logs, `msg="would answer"`) || !strings.Contains(logs, "tag=guide") {
		t.Errorf("no line with the tag:\n%s", logs)
	}
	e.would.Want(t, shadowlog.Entry{
		Kind: shadowlog.KindAutoResponse, Channel: chanA, Message: shadowlogtest.AnyMessage, Content: "help", Users: []snowflake.ID{memberID},
		Detail: shadowlog.Detail{Name: "help", Text: "x"},
	})
	e.tags.state = tagtext.StateOff
	e.step(chanA, "help")
	if logs := e.logs.String(); strings.Count(logs, "would answer") != 1 || !strings.Contains(logs, "auto response tag unavailable") {
		t.Errorf("tags off:\n%s", logs)
	}
	e.would.Want(t)
}

// TestTagMemberName: what a member puts in their name pings no one and previews nothing, and an
// embed stays.
func TestTagMemberName(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tags.tags = []fakeTag{
		{id: 1, name: "embed", content: "{user} https://own.example <https://own.example>", embedTitle: "For {user}"},
		{id: 2, name: "text", content: "{user} https://own.example"},
		{id: 3, name: "joined", content: "https://{user}", embedTitle: "x"},
		{id: 4, name: "alone", embedTitle: "{user}"},
	}
	for _, tg := range e.tags.tags {
		e.add(tagged(tg.name, "say "+tg.name, tg.id))
	}
	e.start()
	const suppress = discord.MessageFlagSuppressEmbeds
	for _, tt := range []struct {
		say, nick, content, title string
		flags                     discord.MessageFlags
	}{
		{"embed", "Ann", "Ann https://own.example <https://own.example>", "For Ann", 0},
		{"embed", "@everyone <@5> <@&6>", `@everyone <@5\> <@&6\> https://own.example <https://own.example>`, `For @everyone <@5\> <@&6\>`, 0},
		{"embed", "https://evil.example", "<https://evil.example> https://own.example <https://own.example>", "For https://evil.example", 0},
		{"text", "Ann", "Ann https://own.example", "", 0},
		{"text", "https://evil.example", "https://evil.example https://own.example", "", suppress},
		{"joined", "evil.example", "<https://evil.example>", "x", 0},
		{"alone", "@everyone", "", "@everyone", 0},
	} {
		got := e.named(tt.nick, "say "+tt.say)
		title := ""
		if len(got.Embeds) == 1 {
			title = got.Embeds[0].Title
		}
		if got.Content != tt.content || title != tt.title || got.Flags != tt.flags {
			t.Errorf("%s by %q: %q, title %q, flags %v", tt.say, tt.nick, got.Content, title, got.Flags)
		}
		if !reflect.DeepEqual(got.AllowedMentions, &discord.AllowedMentions{}) {
			t.Errorf("%s by %q: allowed mentions %+v", tt.say, tt.nick, got.AllowedMentions)
		}
	}
}

// TestTagLines: the extension's line and the image's go under the content, or are it, and only the
// content makes room.
func TestTagLines(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.seedExtensions()
	e.tags.tags = []fakeTag{
		{id: 1, name: "long", content: strings.Repeat("x", MaxResponse), embedTitle: "Card"},
		{id: 2, name: "alone", embedTitle: "Card"},
	}
	long, alone := tagged("long", "HTTP error 403", 1), tagged("alone", "HTTP error 404", 2)
	for _, in := range []*RuleInput{&long, &alone} {
		in.ShowExtension, in.ImagesIn = true, []snowflake.ID{chanA}
		e.add(*in)
	}
	e.start()
	card := func(when string, got discord.MessageCreate) string {
		t.Helper()
		if len(got.Embeds) != 1 || got.Embeds[0].Title != "Card" || got.Flags != 0 {
			t.Errorf("%s: embeds %+v, flags %v", when, got.Embeds, got.Flags)
		}
		if n := discordfmt.Units(got.Content); n > MaxResponse {
			t.Errorf("%s: %d units", when, n)
		}
		return got.Content
	}
	if got := card("long", e.named("Ann", "Example Scans HTTP error 403")); !strings.HasSuffix(got, "x…\n"+exampleLine) ||
		discordfmt.Units(got) != MaxResponse {
		t.Errorf("long: %q", got[max(0, len(got)-300):])
	}
	if got := card("alone", e.named("Ann", "Example Scans HTTP error 404")); got != exampleLine {
		t.Errorf("alone: %q", got)
	}
	if got := card("no extension", e.named("Ann", "HTTP error 404")); got != "" {
		t.Errorf("no extension: %q", got)
	}
	e.images.says("Example Scans", "HTTP error 404")
	e.post(chanA, "")
	if got := card("image", e.last()); got != exampleLine+"\n-# From the image" {
		t.Errorf("image: %q", got)
	}
}

// TestCut: a cut never opens a link that is in <…>.
func TestCut(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		s    string
		room int
		want string
	}{
		{"see <https://a.example/x>", 25, "see <https://a.example/x>"},
		{"see <https://a.example/x>", 24, "see …"},
		{"see <HTTPS://a.example/x>", 14, "see …"},
		{"see <https://a.example> and more", 27, "see <https://a.example> an…"},
		{"see https://a.example/x", 20, "see https://a.examp…"},
	} {
		if got := cut(tt.s, tt.room); got != tt.want {
			t.Errorf("cut(%q, %d) = %q, want %q", tt.s, tt.room, got, tt.want)
		}
	}
}

func TestCleanAnswer(t *testing.T) {
	t.Parallel()
	tag := func(id int64) *int64 { return &id }
	for _, tt := range []struct {
		response string
		tag      *int64
		field    string
		want     core.Msg
	}{
		{response: "x"},
		{response: " \n", tag: tag(3)},
		{"x", tag(3), fieldTag, msgAnswerBoth()},
		{"", tag(0), fieldTag, msgTagEmpty()},
		{"", tag(-1), fieldTag, msgTagEmpty()},
		{"", nil, fieldResponse, msgResponseEmpty()},
	} {
		a, bad := cleanAnswer(tt.response, tt.tag)
		if tt.field != "" {
			wantRefusal(t, bad, tt.field, tt.want)
			continue
		}
		if len(bad) != 0 || (a.tag != 0) == (a.text != "") {
			t.Errorf("%q, %v: %+v, %v", tt.response, tt.tag, a, bad)
		}
	}
}

// TestAnswerConstraint: the table holds exactly one answer, whoever writes it.
func TestAnswerConstraint(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.add(input("a", "a", "x"))
	for _, set := range []string{"response_tag_id = 3", "response_text = NULL"} {
		if _, err := e.pool.Exec(t.Context(), "UPDATE autoresponses SET "+set+" WHERE id = $1", id); err == nil {
			t.Errorf("%s accepted", set)
		}
	}
}

// TestSectionTags: the picker, the list, a rule and its changes know the tags the viewer may use,
// and a rule keeps the tag it has.
func TestSectionTags(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tags.tags = []fakeTag{{id: 7, name: "guide", content: "x"}, {id: 8, name: "inner", content: "x", staffRestriction: true}}
	pick := func(viewer snowflake.ID) Tags {
		t.Helper()
		out, _ := get[Tags](e, request{method: http.MethodGet, pattern: PathTags, viewer: viewer})
		return out
	}
	if got := pick(staffID); !reflect.DeepEqual(got, Tags{State: TagStateReady, Tags: []Tag{{7, "guide"}, {8, "inner"}}}) {
		t.Errorf("staff picks from %+v", got)
	}
	if got := pick(modID); !reflect.DeepEqual(got, Tags{State: TagStateReady, Tags: []Tag{{7, "guide"}}}) {
		t.Errorf("a moderator picks from %+v", got)
	}

	refusedTag := func(q request, want core.Msg) {
		t.Helper()
		body := errorOf(e, q, http.StatusUnprocessableEntity, webapi.CodeValidation)
		if len(body.Fields) != 1 || body.Fields[0].Field != fieldTag || body.Fields[0].Message != want.English() {
			t.Errorf("%s %s: %+v, want %q", q.method, q.pattern, body.Fields, want.English())
		}
	}
	create := func(id int64, viewer snowflake.ID) request {
		return request{method: http.MethodPost, pattern: PathRules, body: tagged("rule", "help", id), viewer: viewer}
	}
	refusedTag(create(8, modID), msgTagUnavailable())
	refusedTag(create(9, staffID), msgTagUnavailable())
	refusedTag(create(0, staffID), msgTagEmpty())
	r, _ := get[Rule](e, create(8, staffID))
	if r.TagID == nil || *r.TagID != 8 || r.Response != "" || !reflect.DeepEqual(r.Tag, &TagRef{ID: 8, Name: "inner", State: TagStateReady}) {
		t.Errorf("created %+v, tag %+v", r, r.Tag)
	}

	edit := func(tag int64, viewer snowflake.ID) request {
		return request{
			method: http.MethodPatch, pattern: PathRule, id: r.ID, viewer: viewer,
			body: EditRule{Rule: tagged("edited", "help", tag), BaseUpdatedAt: e.base(r.ID)},
		}
	}
	if got, _ := get[Rule](e, edit(8, modID)); got.Name != "edited" {
		t.Errorf("a moderator keeping the tag: %+v", got)
	}
	refusedTag(edit(9, modID), msgTagUnavailable())

	list := func(q string) []RuleRow {
		t.Helper()
		if q != "" {
			q = "q=" + url.QueryEscape(q)
		}
		out, _ := get[Rules](e, request{method: http.MethodGet, pattern: PathRules, query: q, viewer: modID})
		return out.Items
	}
	if got := list("INN"); len(got) != 1 || got[0].Preview != "" || got[0].Tag == nil || got[0].Tag.Name != "inner" {
		t.Errorf("found by the tag's name %+v", got)
	}
	if got := list("guide"); len(got) != 0 {
		t.Errorf("found by another tag's name %+v", got)
	}
	for _, tt := range []struct {
		tags fakeTags
		want TagState
	}{
		{fakeTags{state: tagtext.StateReady}, TagStateMissing},
		{fakeTags{state: tagtext.StateLoading}, TagStateLoading},
		{fakeTags{state: tagtext.StateOff}, TagStateOff},
	} {
		*e.tags = tt.tags
		if got := list(""); len(got) != 1 || !reflect.DeepEqual(got[0].Tag, &TagRef{ID: 8, State: tt.want}) {
			t.Errorf("%s: %+v", tt.want, got)
		}
		if got, _ := get[Rule](e, edit(8, staffID)); got.Tag == nil || got.Tag.State != tt.want {
			t.Errorf("%s: edited %+v", tt.want, got.Tag)
		}
	}
	refusedTag(create(7, staffID), msgTagsOff())

	// Back to a text.
	in := input("edited", "help", "Hi")
	got, _ := get[Rule](e, request{
		method: http.MethodPatch, pattern: PathRule, id: r.ID,
		body: EditRule{Rule: in, BaseUpdatedAt: e.base(r.ID)},
	})
	if got.TagID != nil || got.Tag != nil || got.Response != "Hi" {
		t.Errorf("back to a text %+v", got)
	}
}

func TestSectionTestTag(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tags.tags = []fakeTag{
		{id: 7, name: "guide", content: "Hi {user} {mention} {channel} {1}", embedTitle: "For {user}"},
		{id: 8, name: "inner", content: "x", staffRestriction: true},
	}
	ask := func(id int64, viewer snowflake.ID) request {
		return request{method: http.MethodPost, pattern: PathTest, viewer: viewer, body: Test{MatchType: MatchRegex, Pattern: "h(.)lp", TagID: &id, Message: "help"}}
	}
	got, _ := get[Tested](e, ask(7, modID))
	if !got.Matches || !strings.HasPrefix(got.Response, `Hi view\_er @view_er #channel`) || !strings.HasSuffix(got.Response, "{1}") ||
		got.Embed == nil || got.Embed.Title != `For view\_er` {
		t.Errorf("tested %+v, embed %+v", got, got.Embed)
	}
	for _, tt := range []struct {
		id     int64
		viewer snowflake.ID
	}{{8, modID}, {9, staffID}} {
		body := errorOf(e, ask(tt.id, tt.viewer), http.StatusUnprocessableEntity, webapi.CodeValidation)
		if len(body.Fields) != 1 || body.Fields[0].Field != fieldTag || body.Fields[0].Message != msgTagUnavailable().English() {
			t.Errorf("tag %d: %+v", tt.id, body.Fields)
		}
		rule := Test{MatchType: MatchContains, Pattern: "HTTP error", TagID: &tt.id}
		body = decode[webapi.Envelope](t, e.uploadTestAs(tt.viewer, [2]string{ImageTestRule, ruleJSON(t, rule)}, [2]string{ImageTestFile, "png"}),
			http.StatusUnprocessableEntity).Error
		if len(body.Fields) != 1 || body.Fields[0].Field != fieldTag || len(e.images.read) != 0 {
			t.Errorf("tag %d on an image: %+v", tt.id, body.Fields)
		}
	}
}

// TestTagHealth: each enabled rule whose tag is gone is named; tags not loaded are their module's
// to report.
func TestTagHealth(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tags.tags = []fakeTag{{id: 7, name: "guide", content: "x"}}
	e.add(tagged("help", "help", 7))
	e.add(input("text", "text", "x"))
	off := tagged("off", "off", 9)
	off.Enabled = false
	e.add(off)
	for _, tt := range []struct {
		name string
		tags fakeTags
		want string
	}{
		{"ready", *e.tags, ""},
		{"loading", fakeTags{state: tagtext.StateLoading}, ""},
		{"deleted", fakeTags{state: tagtext.StateReady}, "help: Tag missing"},
		{"off", fakeTags{state: tagtext.StateOff}, "help: Tags off"},
	} {
		*e.tags = tt.tags
		h := e.m.Health(t.Context())
		want := core.StateOK
		if tt.want != "" {
			want = core.StateDegraded
		}
		if got := healthtest.Problems(&h); got != tt.want || h.Worst() != want {
			t.Errorf("%s: %v %q, want %q", tt.name, h.Worst(), got, tt.want)
		}
	}
}

// TestImportOverTag: a trigger with a tag rule's name differs in its response, and replaces the tag.
func TestImportOverTag(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	rules := []imported{{rule: input("help", "help", "Hi")}}
	id := e.add(tagged("help", "help", 7))
	rep, err := e.m.importRules(t.Context(), staffID, rules, importOptions{})
	if err != nil || len(rep.Lines) != 1 || rep.Lines[0].Detail != "differs: response" {
		t.Fatalf("report %+v, %v", rep, err)
	}
	if _, err = e.m.importRules(t.Context(), staffID, rules, importOptions{replace: true}); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.rule(id); r.TagID != 0 || r.Response != "Hi" {
		t.Errorf("replaced %+v", r.fields)
	}
	_, err = e.m.create(t.Context(), staffID, new(tagged("both", "x", 0)))
	if bad, ok := errors.AsType[webapi.Refusals](err); !ok || bad[0].Field != fieldTag {
		t.Errorf("create without a tag: %v", err)
	}
}
