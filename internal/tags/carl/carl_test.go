package carl

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

func TestParseList(t *testing.T) {
	t.Parallel()
	const export = `[
		{"name": "cf", "content": "Cloudflare {user}", "uses": 12, "owner_id": "1215000000000000020",
		 "created_at": "2024-03-01T10:00:00Z", "aliases": ["cloudflare"]},
		{"name": "ua", "text": "User agent", "use_count": "3", "owner": {"id": 1215000000000000021}, "created": 1709287200},
		{"name": "rules", "body": "Rules", "author_id": 1215000000000000022, "created": 1709287200000},
		{"name": "CF2", "alias_of": "CF"},
		{"name": "ghost", "aliased_to": "nowhere"},
		{"name": "", "content": "nameless"},
		{"name": "bad", "content": "x", "uses": -1, "user_id": "abc", "created_at": "yesterday", "extra": true}
	]`
	tags, warnings, err := Parse([]byte(export))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2024, 3, 1, 10, 0, 0, 0, time.UTC)
	want := []Tag{
		{Name: "cf", Content: "Cloudflare {user}", Aliases: []string{"cloudflare", "CF2"}, OwnerID: 1215000000000000020, Uses: 12, CreatedAt: &at},
		{Name: "ua", Content: "User agent", OwnerID: 1215000000000000021, Uses: 3, CreatedAt: &at},
		{Name: "rules", Content: "Rules", OwnerID: 1215000000000000022, CreatedAt: &at},
		{Name: "bad", Content: "x"},
	}
	if len(tags) != len(want) {
		t.Fatalf("tags %+v", tags)
	}
	for i := range want {
		g, w := tags[i], want[i]
		if g.Name != w.Name || g.Content != w.Content || !reflect.DeepEqual(g.Aliases, w.Aliases) || g.OwnerID != w.OwnerID ||
			g.Uses != w.Uses || (g.CreatedAt == nil) != (w.CreatedAt == nil) || (g.CreatedAt != nil && !g.CreatedAt.Equal(*w.CreatedAt)) {
			t.Errorf("tag %d = %+v, want %+v", i, g, w)
		}
	}
	joined := strings.Join(warnings, "\n")
	for _, w := range []string{
		`alias "ghost": tag "nowhere" not in the export`,
		"entry 6: no name",
		"entry 7 (bad): uses",
		"entry 7 (bad): owner",
		"entry 7 (bad): created",
	} {
		if !strings.Contains(joined, w) {
			t.Errorf("warnings lack %q:\n%s", w, joined)
		}
	}
}

func TestParseWrapped(t *testing.T) {
	t.Parallel()
	tags, warnings, err := Parse([]byte(`{"tags": [{"name": "cf", "content": "x", "owner_id": 1215000000000000020}]}`))
	if err != nil || len(warnings) != 0 || len(tags) != 1 || tags[0].OwnerID != snowflake.ID(1215000000000000020) {
		t.Errorf("Parse = %+v, %q, %v", tags, warnings, err)
	}
	for _, bad := range []string{`{}`, `{"tags": null}`, `"text"`, `[1, 2]`, `not json`} {
		if _, _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("Parse(%s) succeeded", bad)
		}
	}
}
