package carl

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"
)

// Synthetic IDs and names; Carl's shapes only.
const (
	roleA = snowflake.ID(1215000000000000100)
	roleB = snowflake.ID(1215000000000000102)
	chanA = snowflake.ID(1215000000000000200)
)

func server(exact bool) *Server {
	return NewServer(
		[]Named{{ID: json.RawMessage(`"` + roleA.String() + `"`), Name: "Helpers"}, {ID: json.RawMessage(`"` + roleB.String() + `"`), Name: "Staff"}},
		[]Named{{ID: json.RawMessage(`"` + chanA.String() + `"`), Name: "general"}},
		exact,
	)
}

func TestEndpoint(t *testing.T) {
	t.Parallel()
	bare := `{"tags": [], "n": 1215000000000000123}`
	for _, c := range []struct {
		name, data string
		raw        string
		exact      bool
		err        string
	}{
		{"bare body", bare, bare, true, ""},
		{"snapshot raw", `{"guild":"1","endpoints":{"tags":{"status":200,"body":{"tags":[]},"body_raw":"{\"tags\":[1]}"}}}`, `{"tags":[1]}`, true, ""},
		{"snapshot parsed", `{"endpoints":{"tags":{"status":200,"body":{"tags":[2]}}}}`, `{"tags":[2]}`, false, ""},
		{"other endpoint", `{"endpoints":{"triggers":{"status":200,"body":{}}}}`, "", false, "no tags endpoint"},
		{"failed endpoint", `{"endpoints":{"tags":{"status":403,"body":{}}}}`, "", false, "answered 403"},
		{"neither", `{"x":1}`, "", false, "neither a snapshot"},
		{"not JSON", `[`, "", false, "neither a snapshot"},
	} {
		b, err := Endpoint([]byte(c.data), "tags", "tags")
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: err %v, want %q", c.name, err, c.err)
			}
			continue
		}
		if err != nil || string(b.Raw) != c.raw || b.Exact != c.exact {
			t.Errorf("%s: %s exact %v, %v", c.name, b.Raw, b.Exact, err)
		}
	}
	// Decode keeps numbers as written.
	var v struct {
		N json.RawMessage `json:"n"`
	}
	if err := (Body{Raw: json.RawMessage(bare)}).Decode(&v); err != nil || string(v.N) != "1215000000000000123" {
		t.Errorf("decode %s, %v", v.N, err)
	}
}

func TestIDs(t *testing.T) {
	t.Parallel()
	exact, rounded := server(true), server(false)
	if id, lossy, ok := exact.UserID(json.RawMessage("1215000000000000123")); !ok || lossy || id != 1215000000000000123 {
		t.Errorf("exact user %v %v %v", id, lossy, ok)
	}
	if _, lossy, ok := rounded.UserID(json.RawMessage("1215000000000000123")); ok || !lossy {
		t.Errorf("rounded user ok %v lossy %v", ok, lossy)
	}
	if id, lossy, ok := rounded.UserID(json.RawMessage(`"1215000000000000123"`)); !ok || lossy || id != 1215000000000000123 {
		t.Errorf("string user %v %v %v", id, lossy, ok)
	}
	// 1215000000000000100 and …102 round to the same float64: ambiguous.
	if id, ok := rounded.RoleID(json.RawMessage("1215000000000000100")); ok {
		t.Errorf("ambiguous rounded role = %v", id)
	}
	one := NewServer([]Named{{ID: json.RawMessage(`"` + roleB.String() + `"`), Name: "Staff"}}, nil, false)
	if id, ok := one.RoleID(json.RawMessage("1215000000000000000")); !ok || id != roleB {
		t.Errorf("rounded role = %v, %v", id, ok)
	}
	if id, ok := exact.RoleID(json.RawMessage("1215000000000000000")); !ok || id != 1215000000000000000 {
		t.Errorf("exact role = %v, %v", id, ok)
	}
}

func TestRoles(t *testing.T) {
	t.Parallel()
	s := server(true)
	ids, why := s.Roles([]string{"<@&" + roleA.String() + ">", roleB.String(), "staff", "Helpers", "<#" + chanA.String() + ">", "General", "Nope", "1215000000000000999"})
	if want := []snowflake.ID{roleA, roleB, roleB, roleA}; !slices.Equal(ids, want) {
		t.Errorf("ids %v, want %v", ids, want)
	}
	want := []string{
		"channel " + chanA.String() + " not carried (no per-channel rules)",
		`channel "General" not carried (no per-channel rules)`,
		`unknown role "Nope"`,
		"unknown role ID 1215000000000000999",
	}
	if !slices.Equal(why, want) {
		t.Errorf("unresolved %q", why)
	}
	// With nothing to check against, an ID is taken as it is.
	if ids, _ := NewServer(nil, nil, true).Roles([]string{"1215000000000000999"}); !slices.Equal(ids, []snowflake.ID{1215000000000000999}) {
		t.Errorf("unchecked ID %v", ids)
	}
}

// Names with invisible characters, in the list or on the server, resolve when one role fits.
func TestInvisibleNames(t *testing.T) {
	t.Parallel()
	id := func(n string) json.RawMessage { return json.RawMessage(`"` + n + `"`) }
	s := NewServer([]Named{
		{ID: id("1"), Name: "\u200eHelper"},
		{ID: id("2"), Name: "Staff"},
		{ID: id("3"), Name: "\u200eTwin"},
		{ID: id("4"), Name: "Twin\u200b"},
		{ID: id("5"), Name: "\u200e"},
	}, nil, true)
	for item, want := range map[string]snowflake.ID{
		"Helper": 1, "\u200eHelper": 1, "helper": 1, "\u200eStaff": 2, "\u200e staff": 2,
		"\u200eTwin": 3, "Twin": 0, "\u200b": 0,
	} {
		ids, why := s.Roles([]string{item})
		if want == 0 && (len(ids) != 0 || len(why) != 1) || want != 0 && !slices.Equal(ids, []snowflake.ID{want}) {
			t.Errorf("Roles(%q) = %v, %q", item, ids, why)
		}
	}
}

// Matches misses no role or channel an entry may name.
func TestMatches(t *testing.T) {
	t.Parallel()
	ch := func(id, name, typ, parent string) Named {
		return Named{ID: json.RawMessage(id), Name: name, Type: json.RawMessage(typ), ParentID: json.RawMessage(parent)}
	}
	s := NewServer(
		[]Named{ch(`"1"`, "helper", "", ""), ch(`"2"`, "Helper", "", ""), ch(`"3"`, "Twin", "", ""), ch(`"4"`, "\u200eTwin", "", ""), ch(`"5"`, "general", "", "")},
		[]Named{
			ch(`"10"`, "general", "0", `"20"`), ch(`"11"`, "General", "0", "null"), ch(`"20"`, "Lounge", "4", "null"),
			ch(`"12"`, "news", "5", `"20"`), ch(`"21"`, "Attic", "4", "null"),
		}, true)
	for item, want := range map[string][2][]snowflake.ID{
		"HELPER":  {{1, 2}, nil},
		"helper":  {{1, 2}, nil},
		"Twin":    {{3, 4}, nil},
		"General": {{5}, {10, 11}},
		"<@&1>":   {{1}, nil},
		"<#11>":   {nil, {11}},
		"2":       {{2}, nil},
		"12":      {nil, {12}},
		"20":      {nil, {10, 12}},
		"<#20>":   {nil, {10, 12}},
		"Lounge":  {nil, nil}, // a category's name
		"21":      {nil, nil},
		"<#1>":    {nil, nil},
		"99":      {nil, nil},
		"\u200b":  {nil, nil},
	} {
		if roles, channels, _ := s.Matches(item); !slices.Equal(roles, want[0]) || !slices.Equal(channels, want[1]) {
			t.Errorf("Matches(%q) = %v, %v", item, roles, channels)
		}
	}
	// A role's name to the letter isn't a channel's in another case; in the same case it is both.
	exact := NewServer(
		[]Named{ch(`"1"`, "\u200eHelpers", "", ""), ch(`"2"`, "news", "", "")},
		[]Named{ch(`"10"`, "helpers", "0", "null"), ch(`"11"`, "news", "0", "null"), ch(`"12"`, "News", "0", "null")}, true)
	for _, c := range []struct {
		item            string
		roles, channels []snowflake.ID
		passed          bool
	}{
		{"Helpers", []snowflake.ID{1}, []snowflake.ID{}, true},
		{"HELPERS", []snowflake.ID{1}, []snowflake.ID{10}, false},
		{"helpers", []snowflake.ID{1}, []snowflake.ID{10}, false},
		{"news", []snowflake.ID{2}, []snowflake.ID{11}, true},
		{"News", []snowflake.ID{2}, []snowflake.ID{11, 12}, false},
	} {
		roles, channels, passed := exact.Matches(c.item)
		if !slices.Equal(roles, c.roles) || !slices.Equal(channels, c.channels) || passed != c.passed {
			t.Errorf("Matches(%q) = %v, %v, %t", c.item, roles, channels, passed)
		}
	}
	if in, ok := s.Expand(21); !ok || len(in) != 0 {
		t.Errorf("empty category = %v, %v", in, ok)
	}
	if in, ok := s.Expand(99); ok {
		t.Errorf("unlisted channel = %v", in)
	}
	// Nothing listed: a bare ID may be either, a role mention is a role.
	none := NewServer(nil, nil, true)
	if roles, channels, _ := none.Matches("99"); !none.Empty() || roles != nil || channels != nil {
		t.Errorf("unchecked ID = %v, %v", roles, channels)
	}
	if roles, _, _ := none.Matches("<@&99>"); !slices.Equal(roles, []snowflake.ID{99}) {
		t.Errorf("unchecked mention = %v", roles)
	}
}

func TestChannelID(t *testing.T) {
	t.Parallel()
	list := []Named{{ID: json.RawMessage(`"1215000000000000100"`), Name: "general"}}
	for _, c := range []struct {
		raw   string
		exact bool
		want  snowflake.ID
	}{
		{`"1215000000000000999"`, false, 1215000000000000999},
		{`1215000000000000999`, true, 1215000000000000999},
		{`1215000000000000000`, false, 1215000000000000100}, // the one that rounds to it
		{`1315000000000000000`, false, 0},
		{`"general"`, true, 0},
	} {
		if got, ok := NewServer(nil, list, c.exact).ChannelID(json.RawMessage(c.raw)); got != c.want || ok != (c.want != 0) {
			t.Errorf("ChannelID(%s), exact %v = %v, %v", c.raw, c.exact, got, ok)
		}
	}
}

func TestSplitAndParse(t *testing.T) {
	t.Parallel()
	got := Split("a {b} c {d{e}f} {g")
	want := []Piece{{"a ", false}, {"{b}", true}, {" c ", false}, {"{d{e}f}", true}, {" {g", false}}
	if !slices.Equal(got, want) {
		t.Errorf("Split = %+v", got)
	}
	for in, want := range map[string]Block{
		"{delete}":         {Name: "delete", LName: "delete"},
		"{if(a(b)):x|y}":   {Name: "if", LName: "if", Param: "a(b)", Payload: "x|y", HasParam: true, HasPayload: true},
		"{require:A,B}":    {Name: "require", LName: "require", Payload: "A,B", HasPayload: true},
		"{=():}":           {Name: "=", LName: "=", HasParam: true, HasPayload: true},
		"{rule{num}}":      {Name: "rule{num}", LName: "rule{num}"},
		"{embed(Color):x}": {Name: "embed", LName: "embed", Param: "Color", Payload: "x", HasParam: true, HasPayload: true},
		"{a(b":             {Name: "a(b", LName: "a(b"},
	} {
		if got := Parse(in + map[bool]string{true: "}", false: ""}[!strings.HasSuffix(in, "}")]); got != want {
			t.Errorf("Parse(%q) = %+v", in, got)
		}
	}
	if got := SplitTop("a,{b,c},(d,e),f", ','); !slices.Equal(got, []string{"a", "{b,c}", "(d,e)", "f"}) {
		t.Errorf("SplitTop %q", got)
	}
}

func TestIdioms(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		block           string
		del, ping, lead bool
	}{
		{"{delete}", true, false, false},
		{"{del}", true, false, false},
		{"{delete(x)}", false, false, false},
		{"{if({user(id)}!={target(id)}):<@{target(id)}>}", false, true, false},
		{"{if({target(id)} != {user(id)}):{target(mention)},}", false, true, false},
		{"{if({user(id)}!={target(id)}):<@{target(id)}>|else}", false, false, false},
		{"{if({user(id)}=={target(id)}):<@{target(id)}>}", false, false, false},
		{"{target(mention)}", false, false, true},
	} {
		b := Parse(c.block)
		if IsDelete(b) != c.del || IsReplyPing(b) != c.ping || IsLeadingTargetMention(b) != c.lead {
			t.Errorf("%s: delete %v ping %v lead %v", c.block, IsDelete(b), IsReplyPing(b), IsLeadingTargetMention(b))
		}
	}
	if !IsEmptyAssignment(Parse("{=():}")) || IsEmptyAssignment(Parse("{=(x):1}")) {
		t.Error("empty assignment")
	}
}

func TestRoleList(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]RoleList{
		"{require:Staff, <@&1>,}":   {Kind: KindRequire, Items: []string{"Staff", "<@&1>"}},
		"{require(Not for you.):A}": {Kind: KindRequire, Message: "Not for you.", Items: []string{"A"}},
		"{blacklist(Nope):Muted,2}": {Kind: KindBlacklist, Message: "Nope", Items: []string{"Muted", "2"}},
		"{blacklist:{if(x):y},Z}":   {Kind: KindBlacklist, Items: []string{"{if(x):y}", "Z"}},
		"{BlackList:a}":             {Kind: KindBlacklist, Items: []string{"a"}},
	} {
		got, ok := RoleListOf(Parse(in))
		if !ok || got.Kind != want.Kind || got.Message != want.Message || !slices.Equal(got.Items, want.Items) {
			t.Errorf("RoleListOf(%q) = %+v, %v", in, got, ok)
		}
	}
	if _, ok := RoleListOf(Parse("{delete}")); ok {
		t.Error("delete read as a role list")
	}
}

func TestReasonAndTidy(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"{random:a~b}":     "{random}: random choice",
		"{if(a):b}":        "{if}: conditional logic",
		"{c:ban}":          "{command}: runs a Carl command",
		"{urlencode(+):x}": "{urlencode(+)}: no equivalent",
	} {
		if got := Reason(Parse(in)); got != want {
			t.Errorf("Reason(%q) = %q", in, got)
		}
	}
	if got := Tidy(Removed + "\nhi " + Removed + "\n\n\n" + Removed + "\nthere\n"); got != "hi\n\nthere" {
		t.Errorf("Tidy = %q", got)
	}
}
