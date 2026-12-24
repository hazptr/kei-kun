package carltags

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// Synthetic data only: the shapes of Carl's dashboard API, none of a real server's content.

const (
	roleA = snowflake.ID(1215000000000000101)
	roleB = snowflake.ID(1215000000000000102)
	chanX = snowflake.ID(1215000000000000201)
	// owner is above 2^53: a float rounds it.
	owner = "1215000000000000123"
)

// bodyJSON is a tags body with the server's roles and channels and the given tags.
func bodyJSON(t *testing.T, tags ...map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"guild_roles": []map[string]any{
			{"id": roleA.String(), "name": "Helpers"},
			{"id": roleB.String(), "name": "Staff"},
			{"id": "1215000000000000100", "name": "@everyone"},
		},
		"channels": []map[string]any{{"id": chanX.String(), "name": "support"}},
		"tags":     tags,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// tag is a tag entry as Carl sends it, content and embed given.
func tag(name, content, embed string) map[string]any {
	return map[string]any{
		"id": 1, "name": name, "content": content, "embed": embed, "owner_id": json.Number(owner), "uses": 7,
		"created_at": "Sun, 11 Feb 2024 01:20:45 GMT", "nsfw": false, "restricted": false,
		"channel_wl": []any{}, "channel_bl": []any{}, "role_wl": []any{}, "role_bl": []any{}, "location_id": 1,
	}
}

func parseOne(t *testing.T, content, embed string) Tag {
	t.Helper()
	tags, _, err := Parse([]byte(bodyJSON(t, tag("t", content, embed))))
	if err != nil || len(tags) != 1 {
		t.Fatalf("Parse = %v, %v", tags, err)
	}
	return tags[0]
}

func TestParseShapes(t *testing.T) {
	t.Parallel()
	body := bodyJSON(t, tag("guide", "Read the guide", "{}"))
	want := snowflake.MustParse(owner)

	// The bare body: the server's text, exact.
	tags, warnings, err := Parse([]byte(body))
	if err != nil || len(tags) != 1 || tags[0].OwnerID != want || tags[0].Uses != 7 || len(warnings) != 0 {
		t.Fatalf("bare body = %+v, %q, %v", tags, warnings, err)
	}
	if at := tags[0].CreatedAt; at == nil || !at.Equal(time.Date(2024, 2, 11, 1, 20, 45, 0, time.UTC)) {
		t.Errorf("created_at = %v", at)
	}

	// A snapshot with body_raw: exact, whatever its parsed body says.
	snap, _ := json.Marshal(map[string]any{"guild": "1", "endpoints": map[string]any{"tags": map[string]any{
		"status": 200, "body": json.RawMessage(`{"tags": []}`), "body_raw": body,
	}}})
	tags, warnings, err = Parse(snap)
	if err != nil || len(tags) != 1 || tags[0].OwnerID != want || len(warnings) != 0 {
		t.Fatalf("snapshot with body_raw = %+v, %q, %v", tags, warnings, err)
	}

	// A snapshot with only the parsed body: the browser rounded the owner (a number past 2^53).
	rounded := strings.Replace(body, owner, "1215000000000000100", 1)
	snap, _ = json.Marshal(map[string]any{"endpoints": map[string]any{"tags": map[string]any{
		"status": 200, "body": json.RawMessage(rounded),
	}}})
	tags, warnings, err = Parse(snap)
	if err != nil || len(tags) != 1 || tags[0].OwnerID != 0 || len(warnings) != 1 ||
		!strings.Contains(warnings[0], "lost precision") {
		t.Fatalf("parsed-only snapshot = %+v, %q, %v", tags, warnings, err)
	}
	// ... but an owner sent as a string is exact there too.
	asString := strings.Replace(body, owner, `"`+owner+`"`, 1)
	snap, _ = json.Marshal(map[string]any{"endpoints": map[string]any{"tags": map[string]any{
		"status": 200, "body": json.RawMessage(asString),
	}}})
	if tags, _, err = Parse(snap); err != nil || tags[0].OwnerID != want {
		t.Errorf("string owner = %+v, %v", tags, err)
	}

	for name, bad := range map[string]string{
		"not json":     `[`,
		"a list":       `[]`,
		"neither":      `{"x": 1}`,
		"no endpoint":  `{"endpoints": {"meta": {"status": 200, "body": {}}}}`,
		"failed":       `{"endpoints": {"tags": {"status": 403, "body": "denied"}}}`,
		"no tags list": `{"endpoints": {"tags": {"status": 200, "body": {"channels": []}}}}`,
	} {
		if _, _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

func TestParseRestrictions(t *testing.T) {
	t.Parallel()
	x := tag("locked", "x", "")
	x["role_wl"] = []any{json.Number("1215000000000000100"), roleB.String()} // rounded roleA, exact roleB
	x["channel_wl"] = []any{chanX.String()}
	x["channel_bl"] = []any{chanX.String()}
	x["role_bl"] = []any{roleA.String()}
	x["nsfw"], x["restricted"] = true, true
	x["uses"] = "many"
	noName := tag(" ", "x", "")
	snap, _ := json.Marshal(map[string]any{"endpoints": map[string]any{"tags": map[string]any{
		"status": 200, "body": json.RawMessage(bodyJSON(t, x, noName)),
	}}})
	tags, warnings, err := Parse(snap)
	if err != nil || len(tags) != 1 {
		t.Fatalf("Parse = %+v, %v", tags, err)
	}
	// 1215000000000000100 is also @everyone's exact ID; among the server's roles the rounded
	// value matches three, so it can't be placed.
	got := tags[0]
	if !slices.Equal(got.AllowedRoles, []snowflake.ID{roleB}) || !slices.Contains(got.Translated, "role allow-list: allowed roles") ||
		len(got.Review) != 1 || !strings.Contains(got.Review[0], "unknown role") {
		t.Errorf("roles %v, translated %q, review %q", got.AllowedRoles, got.Translated, got.Review)
	}
	for _, w := range []string{
		"channel allow-list (1)", "channel deny list (1)", "role deny list (1)", "nsfw flag", "restricted flag",
		"uses \"many\" is no count", "entry 2: no name",
	} {
		if !slices.ContainsFunc(warnings, func(s string) bool { return strings.Contains(s, w) }) {
			t.Errorf("no warning %q in %q", w, warnings)
		}
	}
}

func TestTranslate(t *testing.T) {
	t.Parallel()
	ping := "reply-target mention: dropped (reply ping)"
	for _, c := range []struct {
		name, content, want string
		del                 bool
		roles               []snowflake.ID
		translated, review  []string
	}{
		{name: "plain", content: "Just text.", want: "Just text."},
		{name: "delete", content: "{delete}\nHi", want: "Hi", del: true, translated: []string{"{delete}: Delete command message"}},
		{name: "del", content: "Hi {del}", want: "Hi", del: true},
		{name: "ping", content: "{if({user(id)} != {target(id)}):<@{target(id)}>}\nRead this.", want: "Read this.", translated: []string{ping}},
		{name: "ping no spaces", content: "{if({user(id)}!={target(id)}):{target(mention)}}", want: "", translated: []string{ping}},
		{name: "ping reversed", content: "{if({target(id)} != {user(id)}):<@!{target(id)}>} x", want: "x", translated: []string{ping}},
		{name: "ping with separator", content: "{if({user(id)} != {target(id)}):<@{target(id)}>, }Sorry.", want: "Sorry.", translated: []string{ping}},
		{
			name: "ping after no-op", content: "{delete}\n\n{=():}{if({user(id)}!={target(id)}):{target(mention)}}", want: "", del: true,
			translated: []string{"{delete}: Delete command message", "{=():}: no-op, dropped", ping},
		},
		{
			name: "ping with else", content: "{if({user(id)}!={target(id)}):{target(mention)}|nobody}",
			want: "{if({user(id)}!={target(id)}):{target(mention)}|nobody}", review: []string{"{if}: conditional logic"},
		},
		{
			name: "equal is no ping", content: "{if({user(id)}=={target(id)}):<@{target(id)}>}",
			want: "{if({user(id)}=={target(id)}):<@{target(id)}>}", review: []string{"{if}: conditional logic"},
		},
		{name: "leading target mention", content: "{target(mention)}, read the guide.", want: "read the guide.", translated: []string{ping}},
		{
			name: "target mention later", content: "See {target(mention)}", want: "See {target(mention)}",
			review: []string{"{target(mention)}: no equivalent"},
		},
		{
			name: "require mentions", content: "{require:<@&1215000000000000101>, <@&1215000000000000102>}\nok", want: "ok",
			roles: []snowflake.ID{roleA, roleB}, translated: []string{"{require}: allowed roles"},
		},
		{
			name: "require names and IDs", content: "{require():staff,1215000000000000101} ok", want: "ok",
			roles: []snowflake.ID{roleB, roleA}, translated: []string{"{require}: allowed roles"},
		},
		{
			name: "require message", content: "{require(Not for you):Helpers}ok", want: "ok", roles: []snowflake.ID{roleA},
			translated: []string{"{require}: allowed roles", "{require} message dropped"},
		},
		{
			name: "require channel and unknown", content: "{require:Staff,support,<#1215000000000000201>,Nobody,999}ok", want: "ok",
			roles: []snowflake.ID{roleB}, review: []string{
				`{require}: channel "support" not carried (no per-channel rules)`,
				"{require}: channel 1215000000000000201 not carried (no per-channel rules)",
				`{require}: unknown role "Nobody"`, "{require}: unknown role ID 999",
			},
		},
		{
			name: "require nothing resolved", content: "{require:Nobody}ok", want: "{require:Nobody}ok",
			review: []string{`{require}: unknown role "Nobody"`, "{require}: no role resolved, kept"},
		},
		{name: "blacklist", content: "{blacklist:Staff}x", want: "{blacklist:Staff}x", review: []string{"{blacklist}: no equivalent"}},
		{name: "color without embed", content: "{embed(color):#3a7bd5}\nx", want: "x", translated: []string{"{embed(color)}: embed color"}},
		{name: "override alone", content: "{override}x", want: "x", translated: []string{"{override}: no-op without a command block, dropped"}},
		{
			name: "override with command", content: "{override}\n{command:mute {args}}", want: "{override}\n{command:mute {args}}",
			review: []string{"{override}: no equivalent", "{command}: runs a Carl command"},
		},
		{name: "args(1)", content: "https://example.com/{args(1)}", want: "https://example.com/{args}", translated: []string{"{args(1)} → {args}"}},
		{name: "shorthand 1 and message", content: "{1} {message}", want: "{args} {args}"},
		{name: "user properties", content: "{user(name)} {user(mention)} {channel(mention)} {user}", want: "{user} {mention} {channel} {user}"},
		{name: "target as caller", content: "by {target(user)}", want: "by {user}"},
		{
			name: "logic kept", content: "{if({args}==):none|https://example.com/{args}}",
			want: "{if({args}==):none|https://example.com/{args}}", review: []string{"{if}: conditional logic"},
		},
		{name: "urlencode", content: "q={urlencode(+):{args}}", want: "q={urlencode(+):{args}}", review: []string{"{urlencode(+)}: no equivalent"}},
		{
			name: "random and range", content: "{random:a,b} {range:1-9}", want: "{random:a,b} {range:1-9}",
			review: []string{"{random}: random choice", "{range}: random number"},
		},
		{name: "variables", content: "{=(x):1}{x}", want: "{=(x):1}{x}", review: []string{"variables", "{x}: no equivalent"}},
		{name: "server and strf", content: "{server} {strf:%Y}", want: "{server} {date:YYYY}", review: []string{"{server}: no equivalent"}},
		{name: "strf", content: "{strf:%A, %-d %B %Y}", want: "{date:dddd, D MMMM YYYY}"},
		{
			name: "strf without a pattern", content: "{strf:%I %p} {strf} {strf(x):%Y}", want: "{strf:%I %p} {strf} {strf(x):%Y}",
			review: []string{"{strf}: time formatting"},
		},
		{
			name: "unclosed brace before blocks", content: "{ {user} {date} {strf:%Y}", want: "{ {user} {date} {strf:%Y}",
			review: []string{"{date}: no equivalent", "{strf}: time formatting"},
		},
		{
			name: "a block's last brace forgotten", content: "{if({args}==a):one|{if({args}==b):two}",
			want: "{if({args}==a):one|{if({args}==b):two}", review: []string{"{if}: conditional logic"},
		},
		{
			name: "unclosed brace before a block around a placeholder", content: "{ {if({args}==x):yes}",
			want: "{ {if({args}==x):yes}", review: []string{"{if}: conditional logic"},
		},
		{name: "unclosed brace", content: "a { b", want: "a { b"},
		{name: "blank lines", content: "{delete}\n\n\nA\n\n\n\nB  \n{=():}\n", want: "A\n\nB", del: true},
	} {
		got := parseOne(t, c.content, "")
		if got.Content != c.want || got.DeleteCall != c.del || !slices.Equal(got.AllowedRoles, sorted(c.roles)) {
			t.Errorf("%s: content %q del %v roles %v; want %q %v %v", c.name, got.Content, got.DeleteCall, got.AllowedRoles,
				c.want, c.del, c.roles)
		}
		for _, w := range c.translated {
			if !slices.Contains(got.Translated, w) {
				t.Errorf("%s: translated %q lacks %q", c.name, got.Translated, w)
			}
		}
		if c.review != nil && !slices.Equal(got.Review, c.review) || c.review == nil && len(got.Review) > 0 {
			t.Errorf("%s: review %q, want %q", c.name, got.Review, c.review)
		}
	}
}

func sorted(ids []snowflake.ID) []snowflake.ID {
	if len(ids) == 0 {
		return nil
	}
	return slices.Sorted(slices.Values(ids))
}

// TestTranslateNamesEveryBlock: whatever the braces, a text that still holds a block kei-kun doesn't fill in
// any tag has a review note, as the import of a file of an older version would give it.
func TestTranslateNamesEveryBlock(t *testing.T) {
	t.Parallel()
	parts := []string{"{", "}", "{if({args}==a):", "|", "x", "{user}", "{strf:%Y}", "{strf:%p}", "{random:a|b}", "\n"}
	known := strings.NewReplacer("{user}", "", "{args}", "", "{date:YYYY}", "")
	n := 0
	for i := range 100_000 {
		var b strings.Builder
		for k := i; k > 0; k /= len(parts) {
			b.WriteString(parts[k%len(parts)])
		}
		for _, got := range []translation{
			translate(b.String(), nil, nil, &env{}),
			translate("", &Embed{Title: b.String()}, nil, &env{}),
		} {
			text := got.content
			if got.embed != nil {
				text = got.embed.Title
			}
			if !textBlock.MatchString(known.Replace(text)) {
				continue
			}
			n++
			if len(got.review) == 0 {
				t.Fatalf("%q became %q without a note", b.String(), text)
			}
		}
	}
	if n == 0 {
		t.Error("no text held a block")
	}
}

func TestTranslateEmbed(t *testing.T) {
	t.Parallel()
	embed := `{"color": 3833813, "title": "Guide", "url": "https://example.com/guide",
		"description": "Read it, {user}.", "fields": [{"name": "Step", "value": "{strf:%Y} {strf:%p}", "inline": true}],
		"footer": {"text": "Sent by {user(name)}", "icon_url": "{user(icon)}"},
		"author": {"name": "{target(user)}", "icon_url": "{target(icon)}"},
		"thumbnail": {"url": "https://example.com/t.png"}, "image": {"url": "https://example.com/i.png"},
		"timestamp": "2024-01-01T00:00:00Z"}`
	got := parseOne(t, "{delete}\n{embed(color):#2e8b57}\n{embed(title):Fixed}\n{embed(description):{args}}", embed)
	e := got.Embed
	if e == nil || e.Color != 0x2e8b57 || e.Title != "Fixed" || e.Description != "Read it, {user}." ||
		e.Footer.Text != "Sent by {user}" || e.Footer.IconURL != "{avatar}" || e.Author.Name != "{user}" ||
		e.Author.IconURL != "{avatar}" || e.Thumbnail.URL == "" || e.Image.URL == "" || e.URL == "" ||
		len(e.Fields) != 1 || !e.Fields[0].Inline || e.Fields[0].Value != "{date:YYYY} {strf:%p}" {
		t.Fatalf("embed %+v", e)
	}
	if got.Content != "{embed(description):{args}}" || !got.DeleteCall {
		t.Errorf("content %q", got.Content)
	}
	want := []string{"embed timestamp: not carried", "{strf}: time formatting", "{embed(description)}: no equivalent"}
	if !slices.Equal(got.Review, want) {
		t.Errorf("review %q, want %q", got.Review, want)
	}
	for _, w := range []string{"{embed(color)}: embed color", "{embed(title)}: embed title", "{user(icon)} → {avatar}", "{strf:%Y} → {date:YYYY}"} {
		if !slices.Contains(got.Translated, w) {
			t.Errorf("translated %q lacks %q", got.Translated, w)
		}
	}

	// The embed as an object, a 3-digit color; "{}", "" and null are none.
	if got := parseOne(t, "{embed(color):#0f0}", `{"title": "x"}`); got.Embed == nil || got.Embed.Color != 0x00ff00 {
		t.Errorf("short color %+v", got.Embed)
	}
	for _, none := range []string{"{}", "", " "} {
		if got := parseOne(t, "x", none); got.Embed != nil || len(got.Review) > 0 {
			t.Errorf("embed %q = %+v %q", none, got.Embed, got.Review)
		}
	}
	x := tag("obj", "x", "")
	x["embed"] = map[string]any{"description": "d"}
	tags, _, err := Parse([]byte(bodyJSON(t, x)))
	if err != nil || tags[0].Embed == nil || tags[0].Embed.Description != "d" {
		t.Errorf("object embed %+v %v", tags, err)
	}
	if got := parseOne(t, "x", "{nope"); got.Embed != nil || !slices.Equal(got.Review, []string{"embed unreadable"}) {
		t.Errorf("bad embed %+v %q", got.Embed, got.Review)
	}
}

func TestEmbedBlocksBuildAnEmbed(t *testing.T) {
	t.Parallel()
	for _, embed := range []string{"{}", ""} {
		got := parseOne(t, "{embed(title):Guide}\n{embed(description):Read it first.}\n{embed(color):#3a7bd5}", embed)
		if got.Content != "" || got.Embed == nil || got.Embed.Title != "Guide" || got.Embed.Description != "Read it first." ||
			got.Embed.Color != 0x3a7bd5 || len(got.Review) > 0 {
			t.Errorf("embed %q: content %q embed %+v review %q", embed, got.Content, got.Embed, got.Review)
		}
	}
}

func TestRequireNarrowsTheAllowList(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, content string
		wl            []any
		want          string
		roles         []snowflake.ID
		review        []string
	}{
		{"both", "{require:Helpers,Staff}x", []any{roleB.String()}, "x", []snowflake.ID{roleB}, nil},
		{"allow-list only", "x", []any{roleA.String(), roleB.String()}, "x", []snowflake.ID{roleA, roleB}, nil},
		{"require only", "{require:Staff}x", nil, "x", []snowflake.ID{roleB}, nil},
		{
			"disjoint", "{require:Helpers}x",
			[]any{roleB.String()},
			"{require:Helpers}x",
			[]snowflake.ID{roleB},
			[]string{"{require}: no role also allowed by the role allow-list, kept"},
		},
		{"two requires", "{require:Helpers,Staff}{require:Staff}x", nil, "x", []snowflake.ID{roleB}, nil},
	} {
		x := tag("t", c.content, "")
		if c.wl != nil {
			x["role_wl"] = c.wl
		}
		tags, _, err := Parse([]byte(bodyJSON(t, x)))
		if err != nil || len(tags) != 1 {
			t.Fatalf("%s: %v %v", c.name, tags, err)
		}
		got := tags[0]
		if got.Content != c.want || !slices.Equal(got.AllowedRoles, c.roles) || !slices.Equal(got.Review, c.review) {
			t.Errorf("%s: content %q roles %v review %q", c.name, got.Content, got.AllowedRoles, got.Review)
		}
	}
}
