package settings

import (
	"reflect"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// grantRecord and grantGroup exercise the record kinds the access group needs (ADR 0018 §7):
// bool, roles and names inside records, and a bootstrap leaf (`settings:"-"`) Validate reads.
type grantRecord struct {
	Capability string
	Groups     []string
	Roles      []snowflake.ID
	Hand       bool
}

type grantGroup struct {
	Grants []grantRecord
	Tags   []string
	guild  snowflake.ID `settings:"-"`
}

func (g grantGroup) Validate() error {
	for n, r := range g.Grants {
		for _, id := range r.Roles {
			if id == g.guild {
				return core.ErrText(core.ItemField("grants", n+1, "roles"), "names @everyone")
			}
		}
	}
	return nil
}

func grantSpec(guild snowflake.ID) Spec[grantGroup] {
	return Spec[grantGroup]{
		Name: "grantkinds", Module: "grantkinds", Default: func() grantGroup { return grantGroup{guild: guild} },
		Fields: []Field[grantGroup]{
			NameList("tags", func(g *grantGroup) *[]string { return &g.Tags }, Opts{Section: "main"}),
			Records("grants", func(g *grantGroup) *[]grantRecord { return &g.Grants }, []Field[grantRecord]{
				String("capability", func(r *grantRecord) *string { return &r.Capability }, Opts{NaturalKey: true, MaxLen: 64}),
				NameList("groups", func(r *grantRecord) *[]string { return &r.Groups }, Opts{}),
				Roles("roles", func(r *grantRecord) *[]snowflake.ID { return &r.Roles }, Opts{}),
				Bool("hand", func(r *grantRecord) *bool { return &r.Hand }, Opts{}),
			}, Opts{Section: "main", MaxItems: 128}),
		},
	}
}

func grantEnglish(tb testing.TB) English {
	tb.Helper()
	ids := map[core.MsgID]string{"grantkinds.settings.section.main": "Main", "grantkinds.settings.title": "Kinds"}
	for _, k := range []string{"tags", "grants", "grants.capability", "grants.groups", "grants.roles", "grants.hand"} {
		ids[core.MsgID("grantkinds.settings."+k+".label")] = k
		ids[core.MsgID("grantkinds.settings."+k+".help")] = k + "."
	}
	return func(id core.MsgID) (string, bool) {
		s, ok := ids[id]
		return s, ok
	}
}

// TestRecordKinds: bool, roles and names record fields decode, round-trip through the text form,
// take their zero values when left out, and the bootstrap leaf survives decoding for Validate.
func TestRecordKinds(t *testing.T) {
	t.Parallel()
	const guild = snowflake.ID(900)
	s := grantSpec(guild)
	if err := CheckSpec(s, grantEnglish(t)); err != nil {
		t.Fatalf("CheckSpec = %v", err)
	}
	doc := parseDoc(t, `{"tags": ["a-1", "b.c"], "grants": [
		{"capability": "mod.ban", "groups": ["helpers"], "roles": ["5", "6"], "hand": true},
		{"capability": "tags.manage"}]}`)
	got, _, _, problems := load(s, doc)
	want := grantGroup{
		Tags: []string{"a-1", "b.c"},
		Grants: []grantRecord{
			{Capability: "mod.ban", Groups: []string{"helpers"}, Roles: []snowflake.ID{5, 6}, Hand: true},
			{Capability: "tags.manage"},
		},
		guild: guild,
	}
	if len(problems) != 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("load = %+v, %v; want %+v", got, problems, want)
	}
	fields, err := Fields(s, grantEnglish(t))
	if err != nil {
		t.Fatal(err)
	}
	text, err := FormatText(fields[1], doc["grants"])
	if want := "'mod.ban' groups=helpers roles=5,6 hand=true; 'tags.manage' groups='' roles='' hand=false"; err != nil || text != want {
		t.Errorf("FormatText = %q, %v; want %q", text, err, want)
	}
	raw, err := ParseText(fields[1], text)
	if err != nil || !SameValue(fields[1], raw, doc["grants"]) {
		t.Errorf("ParseText(%q) = %s, %v", text, raw, err)
	}
	if raw, err := ParseText(fields[0], "x, y z"); err != nil || string(raw) != `["x","y","z"]` {
		t.Errorf("ParseText names = %s, %v", raw, err)
	}

	bad := []struct{ doc, want string }{
		{`{"tags": ["Upper"]}`, `tags: contains "Upper", not a name`},
		{`{"tags": [""]}`, `tags: contains "", not a name`},
		{`{"tags": "x"}`, "tags: must be a list of names"},
		{`{"grants": [{"capability": "x", "hand": "yes"}]}`, "grants.1.hand: must be true or false"},
		{`{"grants": [{"capability": "x", "roles": ["900"]}]}`, "grants.1.roles: names @everyone"},
	}
	for _, b := range bad {
		_, _, _, problems := load(s, parseDoc(t, b.doc))
		if len(problems) != 1 || !strings.Contains(problems[0].Error(), b.want) {
			t.Errorf("%s: problems %v, want %q", b.doc, problems, b.want)
		}
	}
}
