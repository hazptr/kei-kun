package main

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accessapi"
	"github.com/hazptr/kei-kun/internal/apicli"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

const cliRole = snowflake.ID(1215000000000000071)

// kk is a command line run against the bot on get's socket, with stdin.
type kk struct {
	t   *testing.T
	get func(string) string
}

func (k kk) run(stdin string, args ...string) (code int, out, errOut string) {
	k.t.Helper()
	var o, e strings.Builder
	code = apiCommand(k.t.Context(), args, k.get, strings.NewReader(stdin), &o, &e)
	return code, o.String(), e.String()
}

// ok runs args and returns the output of a command that must work.
func (k kk) ok(args ...string) string {
	k.t.Helper()
	code, out, errOut := k.run("", args...)
	if code != 0 || errOut != "" {
		k.t.Fatalf("%q = %d, %s%s", args, code, out, errOut)
	}
	return out
}

// TestCLICommands: the commands of the design on the host main builds, over its socket.
func TestCLICommands(t *testing.T) {
	t.Parallel()
	get := socketEnv(t)
	s := startSocketHost(t, get)
	k := kk{t, get}
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		args  []string
		stdin string
		code  int
		want  string // in the output of either kind
	}{
		{[]string{"autoresp", "add", "--name", "based", "--match", "exact", "--pattern", "based", "--resp", "based on what"}, "", 0, "\nmatchType: exact\n"},
		{[]string{"autoresp", "list"}, "", 0, "based on what"},
		{[]string{"autoresp", "show", "based"}, "", 0, "\ncooldown: 10s\nenabled: true\n"},
		{[]string{"autoresp", "edit", "based", "--resp", "on what?", "--cooldown", "30s"}, "", 0, "- response: based on what\n- cooldown: 10s\n- updatedBy: -\n+ response: on what?\n+ cooldown: 30s\n"},
		{[]string{"autoresp", "enabled", "based", "false"}, "", 0, "- enabled: true\n+ enabled: false\n"},
		{[]string{"autoresp", "delete", "based"}, "", 2, "autoresp delete needs --yes"},
		{[]string{"autoresp", "delete", "based", "--yes"}, "", 0, "deleted: based\n"},
		{[]string{"autoresp", "show", "based"}, "", 1, `nothing named "based"`},
		{[]string{"sticky", "add", "--channel", "channel:chat", "--title", "Rules", "--desc", "-"}, "Be kind.\nNo spam.\n", 0, "\ninput.embed.description: Be kind.\n  No spam.\n"},
		{[]string{"sticky", "list"}, "", 0, "Rules"},
		{[]string{"sticky", "edit", "channel:chat", "--desc", "-"}, "Be kind.\n", 0, "- input.embed.description: Be kind.\n  No spam.\n"},
		{[]string{"sticky", "enabled", "channel:chat", "false"}, "", 0, "+ input.enabled: false\n"},
		{[]string{"sticky", "edit", "channel:chat", "--content", "x"}, "", 1, "content: Text only with type Text."},
		{[]string{"sticky", "edit", "channel:chat", "--kind", "text", "--content", "x"}, "", 1, "embed: Embed only with type Embed."},
		{[]string{"sticky", "edit", "channel:chat", "--kind", "text", "--content", "x", "--embed", "null"}, "", 0, "+ input.kind: text\n+ input.content: x\n"},
		{[]string{"sticky", "add", "--title", "x"}, "", 2, "missing --channel-id"},
		{[]string{"sticky", "delete", "channel:chat", "--yes"}, "", 0, "deleted: channel:chat\n"},
		{[]string{"tags", "add", "--name", "faq", "--content", "-"}, "Read this\n", 0, "\ncontent: Read this\n"},
		{[]string{"tags", "list", "--q", "faq"}, "", 0, "Read this"},
		{[]string{"tags", "list", "--q", ""}, "", 2, "--q is empty"},
		{[]string{"tags", "list", "--q", "nothing"}, "", 0, "items: -\n"},
		{[]string{"tags", "edit", "faq", "--content", "See the pinned message."}, "", 0, "- content: Read this\n"},
		{[]string{"tags", "aliases", "add", "faq", "questions"}, "", 0, "\naliases: questions\n"},
		{[]string{"tags", "aliases", "delete", "faq", "questions", "--yes"}, "", 0, "deleted: faq questions\n"},
		{[]string{"tags", "show", "faq", "--bad", "1"}, "", 1, "Unknown parameter: bad"},
		{[]string{"tags", "delete", "faq", "--yes"}, "", 0, "deleted: faq\n"},
		{[]string{"tags", "edit", "9", "--content", "x"}, "", 1, "not_found"},
		{[]string{"tags", "list", "--by", "ann"}, "", 2, "--by: want one user ID"},
		{[]string{"tags", "list", "--by", ""}, "", 2, "--by: want one user ID"},
		{[]string{"mod", "warn", "1"}, "", 2, `no command "mod …"`},
		{[]string{"serve"}, "", 2, "no command \"serve\""},
		{[]string{"--help"}, "", 0, "commands: tags, autoresp, sticky, updates, levels, "},
	} {
		if code, out, errOut := k.run(tt.stdin, tt.args...); code != tt.code || !strings.Contains(out+errOut, tt.want) || (code == 0) != (errOut == "") {
			t.Errorf("%q = %d\n%s%s\nwant %d, %q", tt.args, code, out, errOut, tt.code, tt.want)
		}
	}
	k.ok("autoresp", "add", "--name", "help", "--pattern", "help", "--resp", "See the guide")
	s.say(at, "help me")
	if !waitUpTo(10*time.Second, func() bool { return s.answers("See the guide") == 1 }) {
		t.Error("the rule doesn't answer")
	}
	stopHost(t, s.h, s.posts)
	if code, _, errOut := k.run("", "tags", "list"); code != 1 || !strings.Contains(errOut, "bot not running") {
		t.Errorf("without the bot = %d, %s", code, errOut)
	}
	if errs := errorTexts(s.logs); len(errs) != 0 {
		t.Errorf("error records: %q", errs)
	}
}

// awkward is text a shell, a terminal, JSON or a decoder could spoil.
const awkward = "a \"b\" 'c' $d `e` \\n <@1> &amp; \u00a0…\n\n--yes\t- null, 0"

// valuesOf are v's values by their path, objects opened.
func valuesOf(t *testing.T, v any) map[string]string {
	t.Helper()
	out := map[string]string{}
	var walk func(at string, v any)
	walk = func(at string, v any) {
		if m, ok := v.(map[string]any); ok {
			for k, e := range m {
				walk(strings.TrimPrefix(at+"."+k, "."), e)
			}
			return
		}
		b, err := json.Marshal(v, json.Deterministic(true))
		if err != nil {
			t.Fatal(err)
		}
		out[at] = string(b)
	}
	b, ok := v.([]byte)
	if !ok {
		var err error
		if b, err = json.Marshal(v); err != nil {
			t.Fatal(err)
		}
	}
	var decoded any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	walk("", decoded)
	return out
}

// differ are the paths at which a and b differ, sorted.
func differ(a, b map[string]string) []string {
	var out []string
	for k := range a {
		if a[k] != b[k] {
			out = append(out, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// stored are the leaves of the command's --json answer, without what any edit changes.
func (k kk) stored(args ...string) map[string]string {
	k.t.Helper()
	out := valuesOf(k.t, []byte(k.ok(append(args, "--json")...)))
	maps.DeleteFunc(out, func(name, _ string) bool {
		return name == "updatedAt" || name == "updatedBy" || strings.HasPrefix(name, "people") || strings.HasPrefix(name, "post.")
	})
	return out
}

// TestCLIEditKeepsValues: each edit of a stored rule, sticky and tag whose every field holds something
// awkward changes what it names and nothing else.
func TestCLIEditKeepsValues(t *testing.T) {
	t.Parallel()
	get := socketEnv(t)
	startSocketHost(t, get)
	k := kk{t, get}
	const embed = `{"title":"T <b>","description":"line\n\n**x** \"y\"","url":"https://example.org/?a=1&b=2","color":16711935,` +
		`"fields":[{"name":"n1","value":"v1","inline":true},{"name":"n,2","value":"--v2"}],"author":{"name":"au","url":"https://example.org/a","icon_url":"https://example.org/ai"},` +
		`"footer":{"text":"fo","icon_url":"https://example.org/fi"},"image":{"url":"https://example.org/i"},"thumbnail":{"url":"https://example.org/t"}}`
	embedEdits := [][]string{
		{"title", "--title", "N"},
		{"description", "--desc", ""},
		{"description", "--desc", "D"},
		{"url", "--url", "https://example.org/n"},
		{"color", "--color", "0x10"},
		{"fields", "--fields", `[{"name":"a","value":"b"}]`},
		{"author.name", "--author-name", "N"},
		{"author.url", "--author-url", "https://example.org/n"},
		{"author.icon_url", "--author-icon-url", "https://example.org/n"},
		{"footer.text", "--footer-text", "N"},
		{"footer.icon_url", "--footer-icon-url", "https://example.org/n"},
		{"image.url", "--image-url", "https://example.org/n"},
		{"thumbnail.url", "--thumbnail-url", "https://example.org/n"},
		{"image.url", "--image", "null"},
		{"footer.icon_url footer.text", "--footer", "null"},
		{"description title", "--embed-title", "M", "--embed-description", "M"},
	}
	other := "1215000000000000042"
	k.ok("tags", "add", "--name", "other", "--content", "x")
	k.ok("tags", "add", "--name", "faq", "--content="+awkward, "--embed", embed, "--allowed-roles", "role:Mods,"+other, "--delete-call")
	// Fields in another order are a change, and each is told apart by its name.
	k.ok("tags", "add", "--name", "order", "--embed", `{"title":"T","fields":[{"name":"a","value":"1"},{"name":"b","value":"2"}]}`)
	for _, tt := range []struct{ fields, was, is string }{
		{`[{"name":"b","value":"2"},{"name":"a","value":"1"}]`, "- embed.fields: a, b\n", "+ embed.fields: b, a\n"},
		{`[{"name":"b","value":"3"},{"name":"a","value":"1"}]`, "- embed.fields.b.value: 2\n", "+ embed.fields.b.value: 3\n"},
	} {
		if out := k.ok("tags", "edit", "order", "--fields", tt.fields); !strings.HasPrefix(out, tt.was) || !strings.Contains(out, tt.is) || strings.Contains(out, "embed.fields.a") {
			t.Errorf("%s: %s", tt.fields, out)
		}
	}
	k.ok("autoresp", "add", "--name", "a, b", "--match", "word", "--pattern", "it's \"exactly\" this", "--ignore-case=false", "--resp="+awkward,
		"--only-in", "channel:chat,"+other, "--not-in", other, "--not-for", "role:Mods", "--reply=false", "--delete-message", "--cooldown", "1h30m",
		"--enabled=false", "--read-images", "--read-logs", "--show-extension")
	k.ok("sticky", "add", "--channel", "channel:chat", "--embed", embed, "--quiet", "45s", "--every", "77", "--enabled=false")
	for _, tt := range []struct {
		show  []string // the command that shows the thing
		at    string   // where its embed is
		edits [][]string
	}{
		{[]string{"tags", "show", "faq"}, "embed.", [][]string{
			{"content", "--content=" + awkward + "!"},
			{"allowedRoles", "--allowed-roles", other},
			{"deleteCall", "--delete-call=false"},
			{"allowedRoles", "--allowed-roles", "null"},
			{"content", "--content", ""},
		}},
		{[]string{"autoresp", "show", "a, b"}, "", [][]string{
			{"matchType", "--match", "contains"},
			{"pattern", "--pattern", "something else"},
			{"ignoreCase", "--ignore-case"},
			{"response", "--resp", "N"},
			{"onlyIn", "--only-in", "null"},
			{"notIn", "--not-in", "null"},
			{"notForRoles", "--not-for-roles", other},
			{"reply", "--reply"},
			{"deleteMessage", "--delete-message=false"},
			{"cooldown", "--cooldown", "5s"},
			{"enabled", "--enabled"},
			{"readImages", "--read-images=false"},
			{"readLogs", "--read-logs=false"},
			{"showExtension", "--show-extension=false"},
			{"response tag tag.id tag.name tag.state tagId", "--tag-id", "1", "--resp", ""},
			{"tag tag.id tag.name tag.state tagId response", "--tag-id", "null", "--resp", "back"},
		}},
		{[]string{"sticky", "show", "channel:chat"}, "input.embed.", [][]string{
			{"input.quiet", "--quiet", "46s"}, {"input.every", "--every", "78"}, {"input.enabled", "--enabled"},
		}},
	} {
		edit := []string{tt.show[0], "edit", tt.show[2]}
		if tt.at != "" {
			for _, e := range embedEdits {
				paths := strings.Fields(e[0])
				for i := range paths {
					paths[i] = tt.at + paths[i]
				}
				tt.edits = append(tt.edits, append([]string{strings.Join(paths, " ")}, e[1:]...))
			}
		}
		for _, e := range tt.edits {
			before := k.stored(tt.show...)
			out := k.ok(slices.Concat(edit, e[1:])...)
			want := strings.Fields(e[0])
			slices.Sort(want)
			after := k.stored(tt.show...)
			if got := differ(before, after); !slices.Equal(got, want) {
				t.Errorf("%q changed %q, want %q\n%s", e[1:], got, want, out)
			}
			var text string
			if got := after[want[0]]; len(want) == 1 && len(e) == 3 && json.Unmarshal([]byte(got), &text) == nil && text != e[2] {
				t.Errorf("%q stored %s", e[1:], got)
			}
		}
		if tt.show[0] == "tags" {
			continue
		}
		before := k.stored(tt.show...)
		k.ok(tt.show[0], "enabled", tt.show[2], "false")
		if got := differ(before, k.stored(tt.show...)); len(got) != 1 || !strings.HasSuffix(got[0], "enabled") {
			t.Errorf("%s enabled changed %q", tt.show[0], got)
		}
	}
}

// TestCLIStoresWhatWasTyped: a line whose words would store something else than they say is refused and
// changes nothing, or fails and names what isn't there.
func TestCLIStoresWhatWasTyped(t *testing.T) {
	t.Parallel()
	get := socketEnv(t)
	startSocketHost(t, get)
	k := kk{t, get}
	k.ok("tags", "add", "--name", "faq", "--content", "body", "--embed", `{"title":"T"}`, "--allowed-roles", "role:Mods")
	k.ok("tags", "aliases", "add", "faq", "channel:chat")
	k.ok("autoresp", "add", "--name", "x", "--pattern", "x", "--resp", "first", "--only-in", "channel:chat", "--not-for", "role:Mods")
	k.ok("sticky", "add", "--channel", "channel:chat", "--title", "Rules")
	for _, tt := range []struct{ line, stdin, want string }{
		{"tags|edit|faq|--name|faq2", "", "unknown flag --name"},
		{"tags|edit|faq|--text|new body", "", "unknown flag --text"},
		{"tags|add|--name|t|--text|hello", "", "unknown flag --text"},
		{"sticky|edit|channel:chat|--name|rules", "", "unknown flag --name"},
		{"tags|edit|faq|--embed-title|New|--embed|null", "", "--title: embed is given as null"},
		{"tags|edit|faq|--embed||--embed-title|New", "", "--embed: it is empty: write null to clear it"},
		{"sticky|edit|channel:chat|--embed-title|Y|--embed|{\"title\":\"Z\"}", "", "--title: given in the object too"},
		{"tags|edit|faq|--embed|", "", "write null to clear it"},
		{"tags|edit|faq|--allowed-roles|", "", "write null to clear it"},
		{"tags|add|--name|t|--content|x|--allowed-roles|", "", "write null to clear it"},
		{"autoresp|edit|x|--only-in|", "", "write null to clear it"},
		{"autoresp|edit|x|--not-for|", "", "write null to clear it"},
		{"autoresp|edit|x|--tag-id|", "", "write null to clear it"},
		{"autoresp|edit|x|--only-in|1215000000000000042,1215000000000000071", "", "1215000000000000071 is a role, not a channel"},
		{"autoresp|edit|x|--not-for|1215000000000000041", "", "1215000000000000041 is a channel, not a role"},
		{"tags|edit|faq|--allowed-roles|1215000000000000041", "", "1215000000000000041 is a channel, not a role"},
		{"tags|edit|faq|--content|null", "", "write '' to clear it"},
		{"sticky|edit|channel:chat|--description|null", "", "write '' to clear it"},
		{"autoresp|edit|x|--resp|null", "", "write '' to clear it"},
		{"tags|edit|faq|--content|-", "\n", "nothing on standard input"},
		{"tags|edit|faq|--content|-", "a\x00b", "not UTF-8 text"},
		{"autoresp|edit|x|--reply|false", "", "--reply=false"},
		{"autoresp|edit|x|--only-in|role:Mods", "", "is no ID"},
		{"autoresp|edit|x|--not-for|channel:chat", "", "is no ID"},
		{"sticky|edit|role:Mods|--every|5", "", "not_found"},
	} {
		show := map[string][]string{"tags": {"tags", "show", "faq"}, "autoresp": {"autoresp", "show", "x"}, "sticky": {"sticky", "show", "channel:chat"}}
		args := strings.Split(tt.line, "|")
		before := k.stored(show[args[0]]...)
		if code, out, errOut := k.run(tt.stdin, args...); code == 0 || out != "" || !strings.Contains(errOut, tt.want) {
			t.Errorf("%s = %d, %s%s; want %s", tt.line, code, out, errOut, tt.want)
		}
		if got := differ(before, k.stored(show[args[0]]...)); got != nil {
			t.Errorf("%s changed %q", tt.line, got)
		}
	}
	for line, want := range map[string]string{
		"tags|add|--name|two|--content|body|--color|0xff":                                                                      "--embed-color",
		"tags|edit|faq|--footer-icon-url|https://example.org/i":                                                                "--embed-footer-icon-url",
		"tags|edit|faq|--title|T|--author-url|https://example.org/i":                                                           "--embed-author-url",
		"sticky|edit|channel:chat|--embed|{\"title\":\"T\",\"footer\":{\"text\":\"\",\"icon_url\":\"https://example.org/i\"}}": "--embed-footer-icon-url",
	} {
		if code, out, errOut := k.run("", strings.Split(line, "|")...); code != 1 || out == "" || errOut != "kei-kun: not kept: "+want+" (the rest is saved)\n" {
			t.Errorf("%s = %d, %s; want %s", line, code, errOut, want)
		}
	}
	if out := k.ok("tags", "aliases", "delete", "faq", "channel:chat", "--yes"); out != "deleted: faq channel:chat\n" {
		t.Errorf("alias: %s", out)
	}
	if got := k.stored("tags", "show", "faq")["aliases"]; got != "[]" {
		t.Errorf("aliases %s", got)
	}
}

// roundTrip is an http.RoundTripper.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// through runs args against the bot do reaches.
func through(t *testing.T, do roundTrip, stdin string, args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, e strings.Builder
	bot := apicli.Bot{Client: &http.Client{Transport: do}}
	code = apicli.Run(t.Context(), args, bot, builtins(), strings.NewReader(stdin), &o, &e)
	return code, o.String(), e.String()
}

// TestCLIStaleEdit: an edit of something changed since it was read, or since the version it names, is
// refused and changes nothing, in each section.
func TestCLIStaleEdit(t *testing.T) {
	t.Parallel()
	get := socketEnv(t)
	startSocketHost(t, get)
	k := kk{t, get}
	k.ok("autoresp", "add", "--name", "x", "--pattern", "x", "--resp", "first")
	k.ok("tags", "add", "--name", "x", "--content", "first")
	k.ok("sticky", "add", "--channel", "channel:chat", "--kind", "text", "--content", "first")
	direct := botOn(get("CLI_SOCKET")).Client.Transport
	for _, tt := range []struct{ section, thing, field, flag string }{
		{"autoresp", "x", "response", "--resp"}, {"tags", "x", "content", "--content"}, {"sticky", "channel:chat", "input.content", "--content"},
	} {
		raced := false
		code, out, errOut := through(t, func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPatch && !raced {
				raced = true
				k.ok(tt.section, "edit", tt.thing, tt.flag, "theirs")
			}
			return direct.RoundTrip(r)
		}, "", tt.section, "edit", tt.thing, tt.flag, "mine")
		if code != 1 || out != "" || !strings.Contains(errOut, " changed since you opened it.") {
			t.Errorf("%s = %d, %s%s", tt.section, code, out, errOut)
		}
		if code, _, errOut = k.run("", tt.section, "edit", tt.thing, tt.flag, "mine", "--base-updated-at", "2020-01-01T00:00:00Z"); code != 1 || !strings.Contains(errOut, "conflict: ") {
			t.Errorf("%s from an old version = %d, %s", tt.section, code, errOut)
		}
		if got := k.stored(tt.section, "show", tt.thing)[tt.field]; got != `"theirs"` {
			t.Errorf("%s is %s", tt.section, got)
		}
	}
}

// unstarted is the dashboard of the host main builds with every feature On, not started, and the routes'
// types by "METHOD path".
func unstarted(t *testing.T) (*dashboard.Dashboard, map[string]webapi.Endpoint) {
	t.Helper()
	pool := testdb.Pool(t)
	built, err := buildHost(t.Context(), dashboardConfig(t), discordtest.GuildID, registeredSettings(t, pool, core.ModeOn), pool, i18ntest.Catalog(t),
		discordtest.Client(&discordtest.Rest{}), readyGateway{}, boundGuard(t, discordtest.GuildID), nil, slog.New(slog.DiscardHandler), testOps())
	if err != nil {
		t.Fatal(err)
	}
	routes := map[string]webapi.Endpoint{}
	routes["GET "+accessapi.PathAccess] = webapi.Endpoint{Resp: reflect.TypeFor[accessapi.Access]()} // the dashboard's own edit
	routes["PATCH "+accessapi.PathAccess] = webapi.Endpoint{Req: reflect.TypeFor[accessapi.Patch]()}
	for _, m := range built.host.Modules() {
		p, ok := m.(webapi.Provider)
		if !ok {
			continue
		}
		s, err := webapi.Collect(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range s.Endpoints {
			routes[e.Method+" "+webapi.SectionPrefix+s.Name+e.Path] = e
		}
	}
	return mounted(t, built.host), routes
}

// mounted is the dashboard among h's modules.
func mounted(t *testing.T, h *host.Host) *dashboard.Dashboard {
	t.Helper()
	for _, m := range h.Modules() {
		if d, ok := m.(*dashboard.Dashboard); ok {
			return d
		}
	}
	t.Fatal("no dashboard")
	return nil
}

// flagName is a JSON name, or several from the outside in, as a flag.
func flagName(names ...string) string {
	name := regexp.MustCompile(`[A-Z]`).ReplaceAllStringFunc(strings.Join(names, "-"), func(s string) string { return "-" + strings.ToLower(s) })
	return strings.ReplaceAll(name, "_", "-")
}

// TestEveryRouteHasCommand: each route of the API has a command or a reason to have none, and no reason is
// stale; and each command's help has all of its flags, none
// called like a flag of every command.
func TestEveryRouteHasCommand(t *testing.T) {
	t.Parallel()
	d, routes := unstarted(t)
	table, err := d.Commands()
	if err != nil {
		t.Fatal(err)
	}
	commands, skipped := map[string]*apicli.Command{}, apicli.Skipped()
	for i := range table.Commands {
		c := &table.Commands[i]
		commands[c.Method+" "+c.Path] = c
	}
	for _, r := range d.Routes() {
		if !strings.HasPrefix(r.Path, "/api/") {
			continue // sign-in and the privacy page
		}
		route := r.Method + " " + r.Path
		if (commands[route] == nil) == (skipped[route] == "") {
			t.Errorf("%s: want a command or a reason in apicli.Skipped", route)
		}
		delete(skipped, route)
	}
	if len(skipped) > 0 {
		t.Errorf("stale: skipped %v", skipped)
	}
	// The fields of changes that their answer doesn't repeat. The bot refuses a value it can't use.
	uncompared := map[string]string{
		"POST /api/m/sticky/stickies":                    "channelId", // answered in post
		"PATCH /api/m/sticky/stickies/{channel}/enabled": "enabled",   // answered in input
		"POST /api/m/tags/tags/{id}/aliases":             "alias",     // answered in aliases
		// How to read the file, and to replace: what isn't replaced is a conflict or a refusal.
		"POST /api/m/tags/tags/import": "format replace",
		"POST /api/m/autoresp/import":  "replace",
		"POST /api/m/levels/import":    "replace allowIncomplete",
		"POST /api/m/levels/resync":    "member", // one is queued instead of all
		// The answer is what the action did: its case, or the row of a channel's action, has the rest.
		"POST /api/m/mod/members/{user}/warn":         "reason dm once",
		"POST /api/m/mod/members/{user}/note":         "text once",
		"POST /api/m/mod/members/{user}/timeout":      "duration reason dm once",
		"POST /api/m/mod/members/{user}/untimeout":    "reason once",
		"POST /api/m/mod/members/{user}/kick":         "reason dm once",
		"POST /api/m/mod/members/{user}/ban":          "reason deleteMessages dm once",
		"POST /api/m/mod/members/{user}/tempban":      "duration reason deleteMessages dm once",
		"POST /api/m/mod/members/{user}/softban":      "reason deleteMessages dm once",
		"POST /api/m/mod/members/{user}/unban":        "reason once",
		"POST /api/m/mod/channels/{channel}/purge":    "token",
		"POST /api/m/mod/channels/{channel}/slowmode": "delay",       // in seconds
		"POST /api/m/mod/channels/{channel}/lock":     "for",         // answered in endsAt
		"POST /api/m/mod/lockdown":                    "for version", // the same
		"POST /api/m/levels/members/{user}/xp":        "op amount reason once base",
		"POST /api/m/levels/rewards":                  "level role", // answered in rewards
		"POST /api/m/botmsg/messages":                 "pingRoleId", // answered in ping
		"POST /api/m/botmsg/messages/{id}/send":       "pingRoleId",
		"POST /api/m/github/account":                  "token targets accountId", // another account is refused
		"POST /api/m/github/account/targets":          "targets accountId",
		"POST /api/m/github/account/disconnect":       "revoke", // answered in revocation
		"POST /api/m/github/button":                   "channel once",
		"POST /api/m/github/filings/{number}/close":   "comment", // its tag says whether it was sent
		"POST /api/m/github/blocks":                   "days",    // answered in until
		"POST /api/m/emoji/emoji":                     "source ref name",
		"POST /api/m/emoji/emoji/upload":              "name",
		"PATCH /api/m/emoji/emoji/{id}":               "name roles", // the emoji as Discord has it
		"POST /api/m/emoji/emoji/delete":              "ids",        // answered in results
		"POST /api/m/emoji/suggestions/{id}/add":      "name",
		"POST /api/m/emoji/votes":                     "ids days", // answered in candidates and endsAt
		// Answered in groups and declarers; what the running code wouldn't apply is refused.
		"PATCH /api/access": "staffRoles moderatorRoles groups removeGroups grants resetGrants scopes resetScopes resetKeys",
	}
	serve := func(*http.Request) (*http.Response, error) { return answerJSON(t, table), nil }
	for _, c := range table.Commands {
		_, help, _ := through(t, serve, "", append(slices.Clone(c.Words), "--help")...)
		var check func(fields []apicli.Field)
		check = func(fields []apicli.Field) {
			for _, f := range fields {
				name := flagName(f.Name)
				if f.Kind != apicli.KindGroup && !regexp.MustCompile(`(?m)^  --([a-z-]+-)?`+name+` `).MatchString(help) {
					t.Errorf("%q --help lacks --%s:\n%s", c.Words, name, help)
				}
				if slices.Contains([]string{"yes", "json", "by", "help"}, name) {
					t.Errorf("%q: --%s is every command's", c.Words, name)
				}
				check(f.Fields)
			}
		}
		check(c.Fields)
		route := c.Method + " " + c.Path
		if c.Method != http.MethodGet && routes[route].Kind != webapi.KindQuery {
			if got := strings.Join(unchecked(c.Fields), " "); got != uncompared[route] {
				t.Errorf("%s: %q aren't compared with the answer, want %q", route, got, uncompared[route])
			}
		}
	}
}

// unchecked are the fields a change isn't checked for in its answer (apicli.Field.From).
func unchecked(fields []apicli.Field) []string {
	var out []string
	for i := range fields {
		switch f := &fields[i]; {
		case f.Base || f.From != "":
		case f.Kind == apicli.KindGroup:
			out = append(out, unchecked(f.Fields)...)
		default:
			out = append(out, f.Name)
		}
	}
	return out
}

func answerJSON(t *testing.T, v any) *http.Response {
	t.Helper()
	w := httptest.NewRecorder()
	if err := webapi.WriteJSON(w, http.StatusOK, v); err != nil {
		t.Fatal(err)
	}
	return w.Result()
}

// TestEveryEditByValue: for each edit of each section, whatever flag is given, the request has every other
// field as the answer it was read from.
func TestEveryEditByValue(t *testing.T) {
	t.Parallel()
	d, routes := unstarted(t)
	table, err := d.Commands()
	if err != nil {
		t.Fatal(err)
	}
	edits := 0
	for _, c := range table.Commands {
		if c.Read == "" {
			continue
		}
		edits++
		for _, on := range []bool{true, false} {
			n := 0
			answer := reflect.New(routes["GET "+c.Read].Resp)
			setAll(t, answer.Elem(), &n, on)
			req := reflect.New(routes[c.Method+" "+c.Path].Req)
			setAll(t, req.Elem(), &n, true)
			editByValue(t, c, table, answer.Interface(), valuesOf(t, req.Interface()))
		}
	}
	// autoresp and sticky edit and enabled, tags, botmsg, emoji and access edit, updates edit and post, mod cases reason, levels cards set
	if edits != 12 {
		t.Errorf("%d edits", edits)
	}
}

// editByValue gives each flag of c in turn and compares the rest of the request, whose fields are want's
// keys, with answer.
func editByValue(t *testing.T, c apicli.Command, table apicli.Table, answer any, want map[string]string) {
	t.Helper()
	have := valuesOf(t, answer)
	args := slices.Clone(c.Words)
	for range c.Args {
		args = append(args, "9")
	}
	var each func(fields []apicli.Field, path []string)
	each = func(fields []apicli.Field, path []string) {
		for i := range fields {
			f := &fields[i]
			at := append(slices.Clone(path), f.Name)
			each(f.Fields, at)
			if f.Base || f.Kind == apicli.KindGroup {
				continue
			}
			value := map[apicli.Kind]string{apicli.KindText: "given", apicli.KindNumber: "7", apicli.KindSwitch: "true", apicli.KindJSON: "[]"}[f.Kind]
			if f.List || f.Null {
				value = "null"
			}
			var sent []byte
			code, _, errOut := through(t, func(r *http.Request) (*http.Response, error) {
				switch {
				case r.URL.Path == apicli.PathCommands:
					return answerJSON(t, table), nil
				case r.Method == http.MethodGet && !strings.Contains(r.URL.Path, "/9") && r.URL.Path != c.Read:
					return answerJSON(t, map[string]any{"items": []any{}, "next": ""}), nil
				case r.Method != http.MethodGet:
					sent, _ = io.ReadAll(r.Body) // compared below
				}
				return answerJSON(t, answer), nil
			}, "", append(args, "--"+flagName(at...)+"="+value, "--yes")...)
			if code != 0 && !strings.Contains(errOut, "not kept: ") && !strings.Contains(errOut, "may not be there") || sent == nil { // the answer stays as it was
				t.Errorf("%q --%s: %s", c.Words, flagName(at...), errOut)
				continue
			}
			got, given := valuesOf(t, sent), strings.Join(at, ".")
			for name := range want {
				if name == given || strings.HasPrefix(name, given+".") {
					continue
				}
				from := name
				if i := slices.IndexFunc(c.Fields, func(f apicli.Field) bool { return f.Optional && f.Name == name }); i >= 0 {
					if (got[name] != "") != (c.Fields[i].Base && c.Fields[i].From == given) {
						t.Errorf("%q --%s: %s is %s", c.Words, given, name, got[name])
					}
					continue
				}
				if base, ok := strings.CutPrefix(name, "base"); ok {
					from = strings.ToLower(base[:1]) + base[1:]
				}
				for have[from] == "" && strings.Contains(from, ".") { // under the answer's own name for the object, or none
					from = from[strings.Index(from, ".")+1:]
					if have["input."+from] != "" {
						from = "input." + from
					}
				}
				if have[from] == "" || got[name] != have[from] {
					t.Errorf("%q --%s: %s is %s, was %s", c.Words, given, name, got[name], have[from])
				}
			}
		}
	}
	each(c.Fields, nil)
}

// setAll sets every field in v to a value of its own; its switches to on.
func setAll(t *testing.T, v reflect.Value, n *int, on bool) {
	t.Helper()
	*n++
	switch x := v.Addr().Interface().(type) {
	case *snowflake.ID:
		*x = snowflake.ID(1<<62 + *n)
		return
	case *time.Time:
		*x = time.Date(2026, 12, 1, 12, 0, *n, 123456789, time.UTC)
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(fmt.Sprintf("%d %s", *n, awkward))
	case reflect.Bool:
		v.SetBool(on)
	case reflect.Int, reflect.Int64:
		v.SetInt(1<<53 + int64(*n))
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		setAll(t, v.Elem(), n, on)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 2, 2))
		for i := range 2 {
			setAll(t, v.Index(i), n, on)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			setAll(t, v.Field(i), n, on)
		}
	case reflect.Map: // the people named, no field of an edit
	default:
		t.Fatalf("no value for %s", v.Type())
	}
}

// TestCLIStartVote: a vote on emoji started from the command line adds one winner and keeps its poll unless told
// otherwise.
func TestCLIStartVote(t *testing.T) {
	t.Parallel()
	d, _ := unstarted(t)
	table, err := d.Commands()
	if err != nil {
		t.Fatal(err)
	}
	for want, flags := range map[string][]string{
		`{"days":3,"deletePoll":false,"ids":[1,2],"winners":1}`: nil,
		`{"days":3,"deletePoll":true,"ids":[1,2],"winners":2}`:  {"--winners", "2", "--delete-poll"},
		`{"days":3,"deletePoll":false,"ids":[1,2],"winners":0}`: {"--winners", "0"},
	} {
		sent := map[string]any{"deletePoll": false}
		_, out, errOut := through(t, func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodPost {
				return answerJSON(t, table), nil
			}
			if err := json.UnmarshalRead(r.Body, &sent); err != nil {
				t.Error(err)
			}
			return answerJSON(t, sent), nil
		}, "", append([]string{"emoji", "votes", "--ids", "1,2", "--days", "3"}, flags...)...)
		if got, err := json.Marshal(sent, json.Deterministic(true)); err != nil || string(got) != want {
			t.Errorf("%q sends %s, %v, want %s\n%s%s", flags, got, err, want, out, errOut)
		}
	}
}
