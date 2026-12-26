package apicli_test

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/apicli"
	"github.com/hazptr/kei-kun/internal/clisock"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The API under test: jars with a name, a number the API must be given, and an object.
type (
	jar struct {
		ID        int64                          `json:"id"`
		Name      string                         `json:"name"`
		Size      int                            `json:"size"`
		Lid       *lid                           `json:"lid"`
		Note      *string                        `json:"note"`
		In        []snowflake.ID                 `json:"in"`
		UpdatedAt time.Time                      `json:"updatedAt"`
		Owner     snowflake.ID                   `json:"owner"`
		Roles     []snowflake.ID                 `json:"roles,omitempty"`
		Sealed    bool                           `json:"sealed,omitzero"`
		People    map[snowflake.ID]people.Person `json:"people"`
	}
	lid struct {
		Color int   `json:"color"`
		Knob  *knob `json:"knob,omitempty"`
		Seal  *seal `json:"seal,omitempty"`
	}
	knob struct {
		Mark string `json:"mark,omitempty"`
	}
	seal struct {
		Mark string `json:"mark,omitempty"`
	}
	jars struct {
		Items []jar  `json:"items"`
		Next  string `json:"next"`
	}
	fillForm struct {
		Kind    string `json:"kind" default:"any"`
		DryRun  bool   `json:"dryRun"`
		Replace bool   `json:"replace"`
	}
	filled struct {
		DryRun  bool     `json:"dryRun"`
		Skipped int      `json:"skipped" cli:"left out"`
		Notes   []string `json:"notes" cli:"left out"`
	}
	addJar struct {
		Name   string         `json:"name"`
		Size   int            `json:"size"`
		Shape  string         `json:"shape" default:"round"`
		Until  time.Time      `json:"until,omitzero"`
		Lid    *lid           `json:"lid"`
		Note   *string        `json:"note"`
		In     []snowflake.ID `json:"in"`
		Roles  []snowflake.ID `json:"roles,omitempty"`
		Sealed bool           `json:"sealed,omitempty"`
	}
	editJar struct {
		Name          string    `json:"name"`
		Size          int       `json:"size"`
		Lid           *lid      `json:"lid"`
		Note          *string   `json:"note"`
		BaseUpdatedAt time.Time `json:"baseUpdatedAt"`
	}
)

type provider struct {
	name string
	api  func(r *webapi.Router)
}

func (p provider) Name() string         { return p.name }
func (provider) Title() core.Msg        { return core.Literal("Jars") }
func (provider) Cap() core.CapID        { return webapi.CapUse }
func (p provider) API(r *webapi.Router) { p.api(r.Need(webapi.CapUse)) }

func section(t *testing.T, name string, api func(r *webapi.Router)) *webapi.Section {
	t.Helper()
	s, err := webapi.Collect(provider{name, api})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func none(core.CapID) bool { return false }

// bot serves the jars and keeps what it was sent.
type bot struct {
	t    *testing.T
	sent []string // "POST /api/m/jars/jars {...}"
	by   []string // each request's ByHeader
	// lose drops the answers of changes, drop all that a new jar was sent but its name.
	lose, drop bool
	// fail is the status of every answer but the table, failWith its body; 0 for the bot's own.
	fail     int
	failWith string
	left     int    // what an import says it skipped
	form     string // the last import's parts, "size=1 file=..."
}

func (b *bot) jars(r *webapi.Router) {
	note := "n"
	one := func(id int64, name string) jar {
		return jar{
			ID: id, Name: name, Size: 3, Lid: &lid{Color: 5}, Note: &note, In: []snowflake.ID{9}, Owner: 9, UpdatedAt: time.Unix(id, 7).UTC(),
			People: map[snowflake.ID]people.Person{9: {ID: 9, Name: "ann\x1b[2J\u202e"}},
		}
	}
	r.Home("/jars")
	webapi.Get(r, "/jars", func(r *http.Request) (jars, error) {
		if r.URL.Query().Get("before") == "" {
			return jars{Items: []jar{one(1, "big jar"), one(2, "404"), one(3, "twin")}, Next: "more"}, nil
		}
		return jars{Items: []jar{one(4, "last"), one(5, "twin")}}, nil
	})
	webapi.Post(r, "/jars", func(_ *http.Request, a addJar) (jar, error) {
		out := one(6, a.Name)
		if !b.drop {
			out.Size, out.Lid, out.Note, out.In = a.Size, a.Lid, a.Note, a.In
		}
		return out, nil
	})
	webapi.Post(r, "/odd", func(*http.Request, struct{}) (jar, error) { return one(6, "new\nline\u009b\U0001F3F4\U000E0067"), nil })
	webapi.GetPlain(r, "/jars/{id}", func(*http.Request) (jar, error) { return one(4, "last"), nil })
	webapi.Patch(r, "/jars/{id}", func(_ *http.Request, e editJar) (jar, error) {
		out := one(4, e.Name)
		out.Size, out.Lid, out.Note = e.Size, e.Lid, e.Note
		return out, nil
	})
	webapi.Delete(r, "/jars/{id}", func(*http.Request) (struct{}, error) { return struct{}{}, nil })
	webapi.Delete(r, "/jars/{id}/labels/{name}", func(*http.Request) (struct{}, error) { return struct{}{}, nil })
	webapi.Raw(r.Need("jars.fill"), http.MethodPost, "/fill", b.fill, webapi.RawOpts{
		BodyLimit: 2 << 20, Multipart: true, Req: reflect.TypeFor[fillForm](), Resp: reflect.TypeFor[filled](),
	})
	webapi.Raw(r, http.MethodGet, "/photo", func(w http.ResponseWriter, _ *http.Request) error {
		_, err := io.WriteString(w, photo)
		return err
	}, webapi.RawOpts{Files: true})
	webapi.Delete(r, "/shake", func(*http.Request) (struct{}, error) { return struct{}{}, nil })
	webapi.Post(r.Confirm(), "/tasters/{user}/feed", func(*http.Request, struct{}) (struct{}, error) { return struct{}{}, nil })
	webapi.Get(r, "/some", func(*http.Request) (pickers.Channels, error) { return pickers.Channels{}, nil })
	webapi.Get(r, "/guild/channels", func(*http.Request) (pickers.Channels, error) {
		return pickers.Channels{Channels: []pickers.Channel{{ID: 21, Name: "rules"}, {ID: 22, Name: "both"}, {ID: 23, Name: "both"}}}, nil
	})
}

// photo is a file no text output leaves as it is.
const photo = "\x89PNG\x00\x1b[2J\r\n\xff\u202e"

// fill takes a file as the imports do.
func (b *bot) fill(w http.ResponseWriter, r *http.Request) error {
	b.form = ""
	out := filled{Skipped: b.left, Notes: []string{}}
	err := webapi.ReadForm(r, func(p *multipart.Part) error {
		v, err := io.ReadAll(p)
		b.form += p.FormName() + "=" + string(v) + " "
		out.DryRun = out.DryRun || p.FormName() == "dryRun" && string(v) == "true" && !b.drop
		return err
	}, "file")
	if err != nil {
		return err
	}
	return webapi.WriteJSON(w, http.StatusOK, out)
}

// RoundTrip implements http.RoundTripper.
func (b *bot) RoundTrip(r *http.Request) (*http.Response, error) {
	b.t.Helper()
	s := section(b.t, "jars", b.jars)
	w := httptest.NewRecorder()
	if r.URL.Path == apicli.PathCommands {
		table, err := apicli.NewTable([]*webapi.Section{s}, nil, func(c core.CapID) bool { return c == "jars.fill" })
		if err != nil {
			b.t.Fatal(err)
		}
		if r.Header.Get(apicli.ByHeader) != "" {
			b.t.Error("the table was asked for as a member")
		}
		if err := webapi.WriteJSON(w, http.StatusOK, table); err != nil {
			b.t.Fatal(err)
		}
		return w.Result(), nil
	}
	if id, ok := strings.CutPrefix(r.URL.Path, "/api/cli/members/"); ok {
		who := map[string]apicli.Who{"5": {Name: "ann\nx\x1b"}, "6": {Left: true}, "7": {Left: true, Loading: true}}[id]
		if err := webapi.WriteJSON(w, http.StatusOK, who); err != nil {
			b.t.Fatal(err)
		}
		return w.Result(), nil
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		b.t.Fatal(err)
	}
	b.sent = append(b.sent, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
	b.by = append(b.by, r.Header.Values(apicli.ByHeader)...)
	if b.fail != 0 {
		w.WriteHeader(b.fail)
		_, _ = w.WriteString(b.failWith) // a recorder takes everything
		return w.Result(), nil
	}
	mux := http.NewServeMux()
	for _, e := range s.Endpoints {
		mux.HandleFunc(e.Method+" "+webapi.SectionPrefix+s.Name+e.Path, func(w http.ResponseWriter, r *http.Request) {
			r.Body = io.NopCloser(strings.NewReader(string(body)))
			if err := e.Serve(w, r); err != nil {
				http.Error(w, err.Error(), http.StatusTeapot)
			}
		})
	}
	mux.ServeHTTP(w, r)
	if b.lose && r.Method != http.MethodGet {
		return nil, io.ErrUnexpectedEOF
	}
	return w.Result(), nil
}

func (b *bot) run(stdin string, args ...string) (code int, out, errOut string) {
	var o, e strings.Builder
	code = apicli.Run(b.t.Context(), args, apicli.Bot{Client: &http.Client{Transport: b}}, []string{"bind"}, strings.NewReader(stdin), &o, &e)
	return code, o.String(), e.String()
}

// TestRequests: what a command line sends, its last request.
func TestRequests(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		line, stdin, want string // line's words are separated by "|"
	}{
		{"jars|add|--name|a|--size|2", "", `POST /api/m/jars/jars {"name":"a","size":2,"shape":"round"}`},
		{"jars|add|--size=0x10|--shape=|--name=--yes", "", `POST /api/m/jars/jars {"name":"--yes","size":16,"shape":""}`},
		{"jars|add|--name|-|--size|2", "two\nlines\r\n", `POST /api/m/jars/jars {"name":"two\nlines","size":2,"shape":"round"}`},
		{"jars|add|--size|2|--in|channel:rules, 7|--color|1|--note|null", "", `POST /api/m/jars/jars {"size":2,"shape":"round","in":["21","7"],"lid":{"color":1},"note":null}`},
		{"jars|add|--size|2|--lid|{\"color\":1}|--knob-mark|x", "", `POST /api/m/jars/jars {"size":2,"shape":"round","lid":{"color":1,"knob":{"mark":"x"}}}`},
		{"jars|add|--size|2|--knob-mark|x|--lid|{\"color\":1}", "", `POST /api/m/jars/jars {"size":2,"shape":"round","lid":{"color":1,"knob":{"mark":"x"}}}`},
		{"jars|add|--size|2|--name=null", "", `POST /api/m/jars/jars {"name":"null","size":2,"shape":"round"}`},
		{"jars|add|--size|2|--name|-", "null\n", `POST /api/m/jars/jars {"name":"null","size":2,"shape":"round"}`},
		{"jars|shake|--yes", "", `DELETE /api/m/jars/shake`},
		{"jars|edit|last|--si|4", "", `PATCH /api/m/jars/jars/4 {"name":"last","size":4,"lid":{"color":5},"note":"n","baseUpdatedAt":"1970-01-01T00:00:04.000000007Z"}`},
		{"jars|edit|4|--lid|null|--note|", "", `PATCH /api/m/jars/jars/4 {"name":"last","size":3,"lid":null,"note":"","baseUpdatedAt":"1970-01-01T00:00:04.000000007Z"}`},
		{"jars|show|big jar", "", `GET /api/m/jars/jars/1`},
		{"jars|show|--|last", "", `GET /api/m/jars/jars/4`},
		{"jars|list|--q|a b|--limit=5", "", `GET /api/m/jars/jars?limit=5&q=a+b`},
		{"jars|delete|7|--yes", "", `DELETE /api/m/jars/jars/7`},
		{"jars|labels|7|channel:rules|--yes", "", `DELETE /api/m/jars/jars/7/labels/channel:rules`},
	} {
		b := &bot{t: t}
		code, _, errOut := b.run(tt.stdin, strings.Split(tt.line, "|")...)
		if code != 0 || len(b.sent) == 0 {
			t.Errorf("%s = %d, %s", tt.line, code, errOut)
			continue
		}
		got := b.sent[len(b.sent)-1]
		if i := strings.Index(tt.want, "{"); i < 0 && got != tt.want || i >= 0 && !sameJSON(t, got[min(i, len(got)):], tt.want[i:]) || !strings.HasPrefix(got, tt.want[:max(i, 0)]) {
			t.Errorf("%s sent\n%s, want\n%s", tt.line, got, tt.want)
		}
	}
	b := &bot{t: t}
	if code, _, errOut := b.run("", "jars", "edit", "last", "--size", "4", "--by", "40"); code != 0 || !slices.Equal(b.by, []string{"40", "40", "40", "40"}) {
		t.Errorf("--by = %d, %s; sent as %q", code, errOut, b.by)
	}
}

func sameJSON(t *testing.T, a, b string) bool {
	t.Helper()
	var out [2]string
	for i, s := range []string{a, b} {
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		sorted, err := json.Marshal(v, json.Deterministic(true))
		if err != nil {
			t.Fatal(err)
		}
		out[i] = string(sorted)
	}
	return out[0] == out[1]
}

// TestRefusedLines: a command line that is wrong or names nothing changes nothing and says what is.
func TestRefusedLines(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		line string
		code int
		want string
	}{
		{"jars|add|--name|a", 2, "missing --size"},
		{"jars|add|--size|", 2, `--size: "" is no number`},
		{"jars|add|--size|two", 2, `--size: "two" is no number`},
		{"jars|add|--size|010x", 2, `is no number`},
		{"jars|add|--size|1|--lid|{", 2, "--lid: not JSON"},
		{"jars|add|--size|1|--lid|[]|--color|1", 2, "--color: lid is given as null or no object"},
		{"jars|add|--size|1|--knob-mark|x", 2, "missing --color"},
		{"jars|add|--size|1|--mark|x", 2, "unknown flag --mark"},
		{"jars|add|--size|1|--color|5|--lid|null", 2, "--color: lid is given as null or no object"},
		{"jars|add|--size|1|--lid||--color|5", 2, "--lid: it is empty: write null to clear it"},
		{"jars|edit|last|--lid|null|--color|5", 2, "--color: lid is given as null or no object"},
		{"jars|add|--size|1|--color|5|--lid|{\"color\":1}", 2, "--color: given in the object too"},
		{"jars|add|--size|1|--lid|{\"knob\":{}}", 2, "missing --color"},
		{"jars|edit|last|--lid|", 2, "--lid: it is empty: write null to clear it"},
		{"jars|add|--size|1|--in|", 2, "--in: it is empty: write null to clear it"},
		{"jars|add|--size|1|--roles|", 2, "--roles: it is empty: write null to clear it"},
		{"jars|add|--size|1|--roles|21", 2, "--roles: 21 is a channel, not a role"},
		{"jars|edit|last|--name|null", 2, "--name: write '' to clear it, or --name=null for the word"},
		{"jars|add|--size|1|--sealed|false", 2, "--sealed is a switch: write --sealed=false"},
		{"jars|add|--s|1", 2, "--s could be --size, --shape, --lid-seal, --lid-seal-mark, --sealed"},
		{"jars|add|--bad|1", 2, "unknown flag --bad"},
		{"jars|add|--size|1|--size|2", 2, "--size given twice"},
		{"jars|add|--name|--size|1", 2, "--name: no value"},
		{"jars|add|--size", 2, "--size: no value"},
		{"jars|add|--size|1|--in|7,,8", 2, `--in: "" is no ID`},
		{"jars|add|--size|1|--in|ann", 2, `--in: "ann" is no ID`},
		{"jars|add|--size|1|--in|channel:both", 1, `--in: "channel:both" names several, give an ID: 22, 23`},
		{"jars|add|--size|1|--in|channel:none", 1, `--in: nothing named "channel:none"`},
		{"jars|add|--size|1|--in|role:Mods", 2, `--in: "role:Mods" is no ID`},
		{"jars|add|--size|1|--roles|role:Mods", 2, "role:Mods: nothing lists them; give the ID"},
		{"jars|add|--size|1|--roles|channel:rules", 2, `--roles: "channel:rules" is no ID`},
		{"jars|add|--size|1|--name|-|--note|-", 2, "reads standard input, once a command"},
		{"jars|add|--size|1|--name|\xff", 2, "--name: not UTF-8 text"},
		{"jars|add|--size|1|extra", 2, `unexpected "extra"`},
		{"jars|edit|last", 2, "nothing to change"},
		{"jars|edit|last|--base-updated-at|x", 2, "nothing to change"},
		{"jars|edit|last|--size|null", 2, "is no number"},
		{"jars|edit|--size|1", 2, "missing id"},
		{"jars|edit||--size|1", 2, "empty argument"},
		{"jars|edit|twin|--size|1", 1, `"twin" names several, give an ID: 3, 5`},
		{"jars|edit|Last|--size|1", 1, `nothing named "Last"`},
		{"jars|delete|404|--yes", 2, "404 is an ID and the name of ID 2"},
		{"jars|delete|last", 2, "jars delete needs --yes"},
		{"jars|delete|last|--ye", 2, "unknown flag --ye"},
		{"jars|delete|last|--yes=true", 2, "--yes takes no value"},
		{"jars|delete|last|--yes|--by|", 2, "--by: want one user ID"},
		{"jars|delete|last|--yes|--by=", 2, "--by: want one user ID"},
		{"jars|delete|last|--yes|--by|0", 2, "--by: want one user ID"},
		{"jars|delete|last|--yes|--by|4|--by|5", 2, "--by: want one user ID"},
		{"jars|del|last", 2, "no command \"jars …\"\njars list\n"},
		{"jugs", 2, "no command \"jugs\"\ncommands: jars, bind"},
	} {
		b := &bot{t: t}
		code, out, errOut := b.run("in", strings.Split(tt.line, "|")...)
		if code != tt.code || out != "" || !strings.Contains(errOut, tt.want) {
			t.Errorf("%q = %d, %s%s; want %d, %s", tt.line, code, out, errOut, tt.code, tt.want)
		}
		if slices.ContainsFunc(b.sent, func(s string) bool { return !strings.HasPrefix(s, "GET ") }) {
			t.Errorf("%q sent %q", tt.line, b.sent)
		}
	}
	b := &bot{t: t}
	for in, want := range map[string]string{
		"": "nothing on standard input (docker exec needs -i)", "\n": "nothing on standard input", "a\x00b": "--name: not UTF-8 text",
	} {
		if code, _, errOut := b.run(in, "jars", "add", "--size", "1", "--name", "-"); code != 2 || !strings.Contains(errOut, want) {
			t.Errorf("input %q = %d, %s; want %s", in, code, errOut, want)
		}
	}
	if code, _, errOut := b.run(strings.Repeat("a", 1<<20+1), "jars", "add", "--size", "1", "--name", "-"); code != 1 || !strings.Contains(errOut, "over 1 MiB") {
		t.Errorf("long input = %d, %s", code, errOut)
	}
}

// TestOutput: an answer as text, with nothing in it that a terminal would act on, and as it came.
func TestOutput(t *testing.T) {
	t.Parallel()
	const n, version = "\n", "updatedAt: 1970-01-01T00:00:06.000000007Z\n"
	for _, tt := range []struct{ line, out, errOut string }{
		{"jars|odd", "id: 6\nname: new\n  line\\u009b🏴\\udb40\\udc67\nsize: 3\nlid.color: 5\nnote: n\nin: 9\n" + version + "owner: 9\n", ""},
		{"jars|edit|last|--name|b\nc|--lid|null", "- name: last\n- lid.color: 5\n+ name: b\n  c\n+ lid: -\n", ""},
		{"jars|edit|last|--name|last", "unchanged\n", ""},
		{"jars|delete|last|--yes", "deleted: last\n", ""},
		{"jars|shake|--yes", "deleted: jars shake\n", ""},
		{"jars|guild|channels", "channels:\nid  name   type  position\n21  rules  0     0\n22  both   0     0\n23  both   0     0\n", ""},
		{"jars|list|--before|x", "", ""},
		{"jars|list", "", "more: --before more\n"},
		{"jars|guild|channels|--json", `{"channels":[{"id":"21","name":"rules","type":0,"position":0,"parentId":null},{"id":"22","name":"both","type":0,"position":0,"parentId":null},{"id":"23","name":"both","type":0,"position":0,"parentId":null}]}` + n, ""},
	} {
		code, out, errOut := (&bot{t: t}).run("", strings.Split(tt.line, "|")...)
		if code != 0 || tt.out != "" && out != tt.out || errOut != tt.errOut {
			t.Errorf("%q = %d\n%q\n%q\nwant\n%q\n%q", tt.line, code, out, errOut, tt.out, tt.errOut)
		}
		if strings.ContainsAny(out, "\x1b\u009b\u202e") {
			t.Errorf("%q prints what a terminal acts on: %q", tt.line, out)
		}
	}
	if code, out, errOut := (&bot{t: t, lose: true}).run("", "jars", "add", "--size", "1"); code != 1 || out != "" || !strings.Contains(errOut, "no answer: unexpected EOF; it may have been done") {
		t.Errorf("a lost answer = %d, %s%s", code, out, errOut)
	}
}

type down struct{ err error }

func (d down) RoundTrip(*http.Request) (*http.Response, error) { return nil, d.err }

// TestNoBot: without a bot a command says so, and what works without one; any other failure is its own.
func TestNoBot(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		err  error
		want string
	}{
		{clisock.ErrNotRunning, "kei-kun: bot not running; without it: bind\n"},
		{errors.New("mode 0750, want 0700"), "kei-kun: no answer: mode 0750, want 0700\n"},
	} {
		var out, errOut strings.Builder
		b := apicli.Bot{Client: &http.Client{Transport: down{tt.err}}}
		if code := apicli.Run(t.Context(), []string{"--help"}, b, []string{"bind"}, strings.NewReader(""), &out, &errOut); code != 1 || errOut.String() != tt.want {
			t.Errorf("= %d, %q", code, errOut.String())
		}
	}
}

// TestRefusedError: a refusal names each field, else its message and what to do.
func TestRefusedError(t *testing.T) {
	t.Parallel()
	for want, r := range map[string]apicli.Refused{
		"the bot answered 500 Internal Server Error":                        {Status: "500 Internal Server Error"},
		"conflict: Changed.":                                                {ErrorBody: webapi.ErrorBody{Code: "conflict", Message: "Changed."}},
		"internal: Internal error. Request ABC in the log.":                 {ErrorBody: webapi.ErrorBody{Code: "internal", Message: "Internal error.", RequestID: "ABC"}},
		"validation: No channel.\nchannel-id: No channel.\nname: Too long.": {ErrorBody: webapi.ErrorBody{Code: "validation", Message: "No channel.", Fields: []webapi.FieldError{{Field: "channelId", Message: "No channel."}, {Field: "name", Message: "Too long."}}}},
		"validation: Too many.":                                             {ErrorBody: webapi.ErrorBody{Code: "validation", Message: "Too many.", Fields: []webapi.FieldError{{Message: "Too many."}}}},
	} {
		if got := r.Error(); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

type (
	odd struct {
		F float64 `json:"f"`
	}
	unnamed  struct{ Name string }
	stranger struct {
		Name    string    `json:"name"`
		Unknown string    `json:"unknown"`
		Base    time.Time `json:"baseUpdatedAt"`
	}
	based struct {
		Name  string `json:"name"`
		Size  int    `json:"size"`
		BaseV int64  `json:"baseVersion"`
	}
	patch struct {
		Name string `json:"name,omitempty"`
		Size int    `json:"size"`
	}
)

func to[Req any](*http.Request, Req) (jar, error) { return jar{}, nil }
func get(*http.Request) (jar, error)              { return jar{}, nil }

// TestTableRefuses: a route without a sound command is an error, named.
func TestTableRefuses(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		api  func(r *webapi.Router)
		want string
	}{
		"type": {func(r *webapi.Router) { webapi.Post(r, "/x", to[odd]) }, "no command line form for float64"},
		"raw":  {func(r *webapi.Router) { webapi.Raw(r, http.MethodPost, "/x", nil, webapi.RawOpts{}) }, "a raw route without a type"},
		"other answer": {func(r *webapi.Router) {
			webapi.Get(r, "/x", get)
			webapi.Patch(r, "/x", func(*http.Request, patch) (lid, error) { return lid{}, nil })
		}, "answered with something else than its read"},
		"no limit": {func(r *webapi.Router) {
			webapi.Raw(r, http.MethodPost, "/x", nil, webapi.RawOpts{Multipart: true, Resp: reflect.TypeFor[jar]()})
		}, "an upload without a limit"},
		"no name":     {func(r *webapi.Router) { webapi.Post(r, "/x", to[unnamed]) }, "no JSON name"},
		"no read":     {func(r *webapi.Router) { webapi.Patch(r, "/x/{id}", to[editJar]) }, "an edit without a read"},
		"list's read": {func(r *webapi.Router) { webapi.Get(r, "/x", get); webapi.Patch(r, "/x/{id}", to[editJar]) }, "an edit without a read"},
		"no source":   {func(r *webapi.Router) { webapi.Get(r, "/x", get); webapi.Patch(r, "/x", to[stranger]) }, "unknown: nothing in the answer"},
		"rows": {func(r *webapi.Router) {
			webapi.Post(r, "/x", to[struct {
				Rows []based `json:"rows"`
			}])
		}, "a number missing in a row"},
		"no version": {func(r *webapi.Router) { webapi.Get(r, "/x", get); webapi.Post(r, "/x", to[based]) }, "baseVersion: no version"},
		"two of a name": {func(r *webapi.Router) {
			r.Home("/x")
			webapi.Get(r, "/x/y", get)
			webapi.Get(r, "/y", get)
		}, `a second command "s y"`},
	} {
		if _, err := apicli.NewTable([]*webapi.Section{section(t, "s", tt.api)}, nil, none); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %s", name, err, tt.want)
		}
	}
}

// TestTableNames: the commands of the shapes a path has, what each needs, and a field left out of an edit.
func TestTableNames(t *testing.T) {
	t.Parallel()
	s := section(t, "s", func(r *webapi.Router) {
		webapi.Get(r, "/cards", get)
		webapi.Patch(r, "/cards", to[patch])
		webapi.Delete(r, "/cards", get)
		webapi.Post(r, "/users/{user}/warn", to[why])
		webapi.Get(r, "/users/{user}", get)
		webapi.Post(r.Need("s.danger"), "/purge", to[why])
		webapi.Query(r.Need("s.danger"), "/preview", to[why])
		webapi.Post(r.Confirm(), "/close", to[why])
	})
	own := []webapi.Endpoint{
		{Method: http.MethodGet, Path: "/api/people", Resp: reflect.TypeFor[jars]()},
		{Method: http.MethodPost, Path: "/api/people/{user}/forget", Kind: webapi.KindChange, Confirm: true, Resp: reflect.TypeFor[jar]()},
		{Method: http.MethodGet, Path: "/api/me"}, // skipped
	}
	table, err := apicli.NewTable([]*webapi.Section{s}, own,
		func(c core.CapID) bool { return c == "s.danger" })
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(table.Commands))
	for _, c := range table.Commands {
		got = append(got, fmt.Sprint(strings.Join(c.Words, " "), " ", len(c.Args), " ", c.Confirm, " ", c.Read))
		if len(c.Fields) == 2 && (c.Fields[0].From != "" || c.Fields[1].From != "size") {
			t.Errorf("%+v", c.Fields)
		}
	}
	want := []string{
		"s cards show 0 false ", "s cards edit 0 false /api/m/s/cards", "s cards delete 0 true ", "s users warn 1 false ",
		"s users 1 false ", "s purge 0 true ", "s preview 0 false ",
		"s close 0 true ", "people 0 false ", "people forget 1 true ",
	}
	if !slices.Equal(got, want) {
		t.Errorf("commands %q\nwant %q", got, want)
	}
}

type why struct {
	Reason string `json:"reason"`
}

// TestNotKept: what was sent and isn't in the answer is named, whatever way it went, and the command fails.
func TestNotKept(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ line, want string }{
		{"jars|add|--size|3|--color|5|--knob-mark|x", "--lid-knob-mark"},
		{"jars|add|--size|3|--color|5|--roles|8", "--roles"},
		{"jars|add|--size|3|--color|5|--sealed", "--sealed"},
		{"jars|add|--size|3|--color|5|--in|9,9|--name|other", ""},
		{"jars|edit|last|--knob-mark|x|--size|7", ""},
	} {
		code, out, errOut := (&bot{t: t, drop: true}).run("", strings.Split(tt.line, "|")...)
		if tt.want == "" && (code != 0 || errOut != "") ||
			tt.want != "" && (code != 1 || out == "" || errOut != "kei-kun: not kept: "+tt.want+" (the rest is saved)\n") {
			t.Errorf("%s = %d, %s; want %q", tt.line, code, errOut, tt.want)
		}
	}
}

// TestAnyStatus: any 2xx is a success, so that nothing done is reported as failed and done again.
func TestAnyStatus(t *testing.T) {
	t.Parallel()
	for status, fails := range map[int]bool{200: false, 201: false, 202: false, 302: true, 409: true} {
		w := httptest.NewRecorder()
		w.WriteHeader(status)
		b := apicli.Bot{Client: &http.Client{Transport: answered{w}}}
		if _, err := b.Call(t.Context(), http.MethodPost, "/", nil); (err != nil) != fails {
			t.Errorf("%d: %v", status, err)
		}
	}
}

// TestUnsureFailure: after a change the bot failed at, the outcome is open; after one it refused, or a read,
// it isn't.
func TestUnsureFailure(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		status int
		body   string
		args   []string
		unsure bool
	}{
		{500, `{"error":{"code":"internal","message":"Internal error.","fields":[]}}`, []string{"add", "--size", "1"}, true},
		{503, `{"error":{"code":"timeout","message":"Took too long.","fields":[]}}`, []string{"add", "--size", "1"}, true},
		{502, "", []string{"add", "--size", "1"}, true},
		{502, `{"error":{"code":"discord_no_answer","message":"No answer.","fields":[]}}`, []string{"add", "--size", "1"}, true},
		{503, `{"error":{"code":"busy","message":"Busy.","fields":[]}}`, []string{"add", "--size", "1"}, false},
		{409, `{"error":{"code":"conflict","message":"Changed.","fields":[]}}`, []string{"add", "--size", "1"}, false},
		{500, `{"error":{"code":"internal","message":"Internal error.","fields":[]}}`, []string{"list"}, false},
	} {
		b := &bot{t: t, fail: tt.status, failWith: tt.body}
		code, _, errOut := b.run("", append([]string{"jars"}, tt.args...)...)
		if code != 1 || strings.Contains(errOut, "it may have been done") != tt.unsure {
			t.Errorf("%d %s to %q = %d, %s", tt.status, tt.body, tt.args, code, errOut)
		}
	}
}

// TestWho: a change to a member says who it is about, whatever way it goes, and before --yes.
func TestWho(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		line, out, errOut string
		code              int
		lose              bool
	}{
		{line: "5|--yes", out: "member: 5 (ann\\nx\\u001b)\ndone\n"},
		{line: "6|--yes", out: "member: 6 (not in the server)\ndone\n"},
		{line: "7|--yes", out: "member: 7 (unknown: the bot is still reading the members)\ndone\n"},
		{line: "6|--yes|--json", out: "{}\n", errOut: "member: 6 (not in the server)\n"},
		{line: "6", code: 2, errOut: "kei-kun: jars tasters feed needs --yes\nmember: 6 (not in the server)\n"},
		{line: "6|--yes", lose: true, code: 1, errOut: "member: 6 (not in the server)\nkei-kun: no answer: unexpected EOF; it may have been done\n"},
	} {
		b := &bot{t: t, lose: tt.lose}
		code, out, errOut := b.run("", strings.Split("jars|tasters|feed|"+tt.line, "|")...)
		if code != tt.code || out != tt.out || errOut != tt.errOut {
			t.Errorf("%s = %d, %q, %q; want %d, %q, %q", tt.line, code, out, errOut, tt.code, tt.out, tt.errOut)
		}
		if tt.code == 2 && len(b.sent) != 0 {
			t.Errorf("%s: sent %q", tt.line, b.sent)
		}
	}
}

type answered struct{ w *httptest.ResponseRecorder }

func (a answered) RoundTrip(*http.Request) (*http.Response, error) { return a.w.Result(), nil }

// TestUpload: a file goes out whole or not at all, after the fields that say what to do with it; only a dry
// run needs no --yes; and what the import left out fails the command.
func TestUpload(t *testing.T) {
	t.Parallel()
	const file = "{\"jars\": [\"\u00e4\", \"\\ud83d\", {\"a\": 1}]}\n"
	big := `{"a":"` + strings.Repeat("x", 2<<20) + `"}`
	for _, tt := range []struct {
		line, in string
		left     int
		drop     bool
		code     int
		form     string // what the bot read; "" for nothing sent
		errOut   string
	}{
		{line: "jars|fill|--yes", in: file, form: "kind=any file=" + file + " "},
		{line: "jars|fill|--dry-run", in: file, left: 2, form: "kind=any dryRun=true file=" + file + " "},
		{line: "jars|fill|--dry|--replace|--kind|x", in: photo, form: "kind=x dryRun=true replace=true file=" + photo + " "},
		{line: "jars|fill|--yes", in: file, left: 2, code: 1, form: "kind=any file=" + file + " ", errOut: "kei-kun: left out: skipped: 2 (the rest is done)\n"},
		{line: "jars|fill|--dry-run", in: file, drop: true, code: 1, form: "kind=any dryRun=true file=" + file + " ", errOut: "not kept: --dry-run"},
		{line: "jars|fill", in: file, code: 2, errOut: "jars fill needs --yes"},
		{line: "jars|fill|--replace", in: file, code: 2, errOut: "jars fill needs --yes"},
		{line: "jars|fill|--dry-run=false", in: file, code: 2, errOut: "jars fill needs --yes"},
		{line: "jars|fill|--dry-run|false", in: file, code: 2, errOut: "write --dry-run=false"},
		{line: "jars|fill|--dry-run=yes|--yes", in: file, code: 2, errOut: "neither true nor false"},
		{line: "jars|fill|--yes|jars.json", in: file, code: 2, errOut: `unexpected "jars.json"`},
		{line: "jars|fill|--yes|--kind|-", in: file, code: 2, errOut: "reads standard input, once a command"},
		{line: "jars|fill|--yes", code: 2, errOut: "nothing on standard input (docker exec needs -i)"},
		{line: "jars|fill|--yes", in: file + file, code: 2, errOut: "no whole JSON file"},
		{line: "jars|fill|--yes", in: `{"a":1,"a":2}`, code: 2, errOut: "no whole JSON file"},
		{line: "jars|fill|--yes", in: "{\"a\":\"\xff\"}", code: 2, errOut: "no whole JSON file"},
		{line: "jars|fill|--yes", in: big, code: 1, errOut: "standard input over 2 MiB"},
		{line: "jars|fill|--yes", in: big[:2<<20-1] + `"}`, code: 1, errOut: "standard input over 2 MiB"},
	} {
		b := &bot{t: t, left: tt.left, drop: tt.drop}
		code, _, errOut := b.run(tt.in, strings.Split(tt.line, "|")...)
		if code != tt.code || b.form != tt.form || !strings.Contains(errOut, tt.errOut) || (tt.errOut == "") != (errOut == "") {
			t.Errorf("%s = %d, %s; sent %.200q", tt.line, code, errOut, b.form)
		}
		if (tt.form == "") != (len(b.sent) == 0) {
			t.Errorf("%s sent %d requests", tt.line, len(b.sent))
		}
	}
	for n := range strings.TrimSpace(file) { // a stream that ends early, wherever
		b := &bot{t: t}
		if code, _, errOut := b.run(file[:n], "jars", "fill", "--yes"); code != 2 || len(b.sent) != 0 {
			t.Errorf("cut at %d = %d, %s", n, code, errOut)
		}
	}
	b := &bot{t: t}
	var errOut strings.Builder
	in := io.MultiReader(strings.NewReader(file), iotest.ErrReader(errors.New("gone")))
	if code := apicli.Run(t.Context(), []string{"jars", "fill", "--yes"}, apicli.Bot{Client: &http.Client{Transport: b}}, nil, in, io.Discard, &errOut); code != 1 ||
		len(b.sent) != 0 || !strings.Contains(errOut.String(), "read standard input: gone") {
		t.Errorf("a failing stream = %d, %s", code, errOut.String())
	}
}

type full struct{}

func (full) Write([]byte) (int, error) { return 0, errors.New("no space left") }

// TestDownload: a file is written byte for byte, and one that can't be written whole fails the command.
func TestDownload(t *testing.T) {
	t.Parallel()
	for _, line := range [][]string{{"jars", "photo"}, {"jars", "photo", "--json"}} {
		if code, out, errOut := (&bot{t: t}).run("", line...); code != 0 || out != photo || errOut != "" {
			t.Errorf("%q = %d, %q, %s", line, code, out, errOut)
		}
	}
	var errOut strings.Builder
	b := apicli.Bot{Client: &http.Client{Transport: &bot{t: t}}}
	if code := apicli.Run(t.Context(), []string{"jars", "photo"}, b, nil, strings.NewReader(""), full{}, &errOut); code != 1 || errOut.String() != "kei-kun: write the answer: no space left\n" {
		t.Errorf("a full disk = %d, %s", code, errOut.String())
	}
}
