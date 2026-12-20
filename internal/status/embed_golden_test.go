package status

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// goldenRows are /status rows over each state and mode, a detail, silent switches and fields from health, each
// counter of the host, and queue sizes at each unit's boundaries.
func goldenRows() []core.ModuleHealth {
	size := func(module string, n int64) core.ModuleHealth {
		return core.ModuleHealth{Module: module, Host: core.HostStats{Queued: 1, QueuedBytes: n}}
	}
	return []core.ModuleHealth{
		{Module: "modlog", Health: core.Health{Fields: []core.Field{{Name: "Cached messages", Value: "~12"}}}},
		{Module: "status"},
		{
			Module: "logpost",
			Health: core.Health{State: core.StateDegraded, Detail: "last post failed: 403 *Missing* Access"},
			Host:   core.HostStats{Dropped: 3, JobRestarts: 1},
		},
		{Module: "x", Health: core.Health{State: core.StateDown, Detail: "gone"}},
		{Module: "off", Mode: core.ModeOff, Health: core.Health{Detail: "Off"}},
		{Module: "shadow", Mode: core.ModeShadow},
		{Module: "silent", Mode: core.ModeOn, Health: core.Health{Silent: []string{"tags.shadow"}}},
		{Module: "host", Host: core.HostStats{
			Handled: 1234567, Errors: 2, Panics: 1, Queued: 7496, QueuedBytes: 19 << 20, Dropped: 120,
			DroppedProtected: 4, Discarded: 5, JobRestarts: 6,
		}},
		size("one byte", 1),
		size("bytes", 512),
		size("most bytes", 1023),
		size("a KiB", 1024),
		size("KiB", 2458),
		size("most KiB", 1048524),
		size("KiB rounding to a MiB", 1048525),
		size("most MiB", 1<<30-1<<10),
		size("GiB", 5<<30+1<<29),
	}
}

// TestEmbedGolden: the /status embed in English over goldenRows, then the gateway ping at each
// unit's boundaries, against testdata/embed.golden (GOLDEN_UPDATE=1 rewrites it).
func TestEmbedGolden(t *testing.T) {
	t.Parallel()
	en := i18ntest.Catalog(t).Printer()
	var b strings.Builder
	e := Embed(en, "v1.2", started(), 42*time.Millisecond+400*time.Microsecond, goldenRows(), testSilent)
	fmt.Fprintf(&b, "title: %q\ncolour: %#x\n", e.Title, e.Color)
	for _, f := range e.Fields {
		fmt.Fprintf(&b, "%q = %q (inline %v)\n", f.Name, f.Value, f.Inline != nil && *f.Inline)
	}
	for _, ping := range []time.Duration{
		0, 400 * time.Microsecond, 999 * time.Millisecond, 999*time.Millisecond + 600*time.Microsecond,
		1500 * time.Millisecond, 59 * time.Second, 90 * time.Minute, 23*time.Hour + 59*time.Minute + 59*time.Second,
		25 * time.Hour,
	} {
		f := Embed(en, "v1.2", started(), ping, nil, nil).Fields[1]
		fmt.Fprintf(&b, "ping %s: %q = %q\n", ping, f.Name, f.Value)
	}
	golden(t, filepath.Join("testdata", "embed.golden"), b.String())
}

// golden compares got with the file at p, or writes it with GOLDEN_UPDATE=1.
func golden(t *testing.T, p, got string) {
	t.Helper()
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n%s", p, got)
	}
}
