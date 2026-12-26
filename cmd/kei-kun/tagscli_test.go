package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/tags"
)

// tagsCLI runs `kei-kun tags args…` with get's environment.
func tagsCLI(t *testing.T, get func(string) string, args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, e strings.Builder
	code = command(t.Context(), append([]string{"tags"}, args...), get, &o, &e, time.Now())
	return code, o.String(), e.String()
}

func writeFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "tags.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseImportArgs(t *testing.T) {
	t.Parallel()
	ia, err := parseImportArgs([]string{"import", "--format", "kei", "--dry-run", "--replace", "--owner", "1215000000000000020", "f.json"})
	if err != nil || ia.format != tags.FormatKei || !ia.opts.DryRun || !ia.opts.Replace || ia.opts.Owner != 1215000000000000020 || ia.file != "f.json" {
		t.Errorf("parse = %+v, %v", ia, err)
	}
	if ia, err := parseImportArgs([]string{"import", "f.json"}); err != nil || ia.format != tags.FormatAuto {
		t.Errorf("default format = %+v, %v", ia, err)
	}
	for _, bad := range [][]string{
		nil,
		{"export"},
		{"import"},
		{"import", "a", "b"},
		{"import", "--owner", "x", "f"},
		{"import", "--owner", "0", "f"},
		{"import", "--nope", "f"},
	} {
		if _, err := parseImportArgs(bad); err == nil {
			t.Errorf("parse %q succeeded", bad)
		}
	}
}

func TestTagsCommandOffline(t *testing.T) {
	t.Parallel()
	get := env(map[string]string{})
	if code, _, errOut := tagsCLI(t, get, "import"); code != exitUsage || !strings.Contains(errOut, tagsUsage) {
		t.Errorf("no file: %d %q", code, errOut)
	}
	if code, _, errOut := tagsCLI(t, get, "import", filepath.Join(t.TempDir(), "missing.json")); code != exitFailed ||
		!strings.Contains(errOut, "kei-kun tags: open:") {
		t.Errorf("missing file: %d %q", code, errOut)
	}
	bad := writeFile(t, `{"tags":[{"name":"guide","content":"x","embed":1}]}`)
	if code, _, errOut := tagsCLI(t, get, "import", "--format", "kei", bad); code != exitFailed || !strings.Contains(errOut, "read tags file") {
		t.Errorf("unknown field: %d %q", code, errOut)
	}
	if code, _, errOut := tagsCLI(t, get, "import", "--format", "yaml", bad); code != exitFailed || !strings.Contains(errOut, "unknown format") {
		t.Errorf("unknown format: %d %q", code, errOut)
	}
}

func TestTagsImportCLI(t *testing.T) {
	t.Parallel()
	_, get := cliDB(t)
	// A Carl snapshot as the browser script saves it: the server's text kept in body_raw.
	raw := `{"guild_roles": [], "channels": [], "tags": [
		{"name": "guide", "content": "{delete}\nRead the guide {if({user(id)} != {target(id)}):<@{target(id)}>}", "embed": "{}",
		 "owner_id": 1215000000000000020},
		{"name": "script", "content": "{random:a,b}", "embed": null},
		{"name": "", "content": "x"}]}`
	snap, err := json.Marshal(map[string]any{"guild": "1", "endpoints": map[string]any{
		"tags": map[string]any{"status": 200, "body": map[string]any{}, "body_raw": raw},
	}})
	if err != nil {
		t.Fatal(err)
	}
	file := writeFile(t, string(snap))
	code, out, errOut := tagsCLI(t, get, "import", "--dry-run", "--owner", "1215000000000000021", file)
	if code != exitOK || !strings.Contains(errOut, "warning: entry 3: no name, skipped") {
		t.Fatalf("dry run: %d\n%s\n%s", code, out, errOut)
	}
	want := "created: guide\n  translated: {delete}: Delete command message; reply-target mention: dropped (reply ping)\n" +
		"created: script (review: {random}: random choice)\n" +
		"tags import: 2 created, 0 replaced, 0 unchanged, 0 conflicts, 0 skipped, 0 aliases added; dry run, nothing written\n"
	if out != want {
		t.Errorf("dry run output:\n%s\nwant:\n%s", out, want)
	}
	if code, out, _ = tagsCLI(t, get, "import", "--owner", "1215000000000000021", file); code != exitOK || !strings.Contains(out, "2 created") ||
		strings.Contains(out, "dry run") {
		t.Fatalf("import: %d\n%s", code, out)
	}
	if code, out, _ = tagsCLI(t, get, "import", "--owner", "1215000000000000021", file); code != exitOK ||
		!strings.HasSuffix(out, "tags import: 0 created, 0 replaced, 2 unchanged, 0 conflicts, 0 skipped, 0 aliases added\n") {
		t.Errorf("second import: %d\n%s", code, out)
	}
}
