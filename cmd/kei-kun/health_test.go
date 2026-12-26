package main

import (
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestHealthGoldens: every module main registers that reports health has a golden of its reports,
// which shows each of its queues, and every module that doesn't report is known here.
func TestHealthGoldens(t *testing.T) {
	t.Parallel()
	m := base()
	m["DASHBOARD_BASE_URL"] = "http://localhost:8080"
	m["DASHBOARD_LISTEN"] = "127.0.0.1:0"
	m["DASHBOARD_WEB_DIR"] = t.TempDir()
	m["DASHBOARD_CLIENT_SECRET"] = "test-client-secret"
	cfg, err := LoadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	cfg.CLISocket = "" // none
	pool := testdb.Pool(t)
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, registeredSettings(t, pool, core.ModeOn), pool, i18ntest.Catalog(t),
		discordtest.Client(&discordtest.Rest{}), readyGateway{}, boundGuard(t, discordtest.GuildID), nil, slog.New(slog.DiscardHandler), testOps())
	if err != nil {
		t.Fatal(err)
	}
	silent := map[string]bool{}
	for _, mod := range built.host.Modules() {
		if _, ok := mod.(core.Reporter); !ok {
			silent[mod.Name()] = true
			continue
		}
		dir, queues := moduleSource(t, mod)
		golden, err := os.ReadFile(filepath.Join(dir, healthtest.File))
		if err != nil {
			t.Errorf("%s has no golden of its health (healthtest.Golden): %v", mod.Name(), err)
			continue
		}
		shown := map[string]bool{}
		for line := range strings.Lines(string(golden)) {
			if rest, ok := strings.CutPrefix(line, healthtest.QueuePrefix); ok {
				label, _, _ := strings.Cut(rest, ":")
				shown[label] = true
			}
		}
		if len(shown) < queues {
			t.Errorf("%s has %d queues, its health shows %d", mod.Name(), queues, len(shown))
		}
	}
	// Bot messages does nothing on its own: whoever presses Send gets its answer.
	want := map[string]bool{"status": true, "healthcheck": true, "botmsg": true}
	if !reflect.DeepEqual(silent, want) {
		t.Errorf("modules that report no health = %v, want %v", silent, want)
	}
}

// moduleSource is the directory of mod's package and how many queues mod holds.
func moduleSource(tb testing.TB, mod core.Module) (string, int) {
	tb.Helper()
	typ := reflect.Indirect(reflect.ValueOf(mod)).Type()
	_, pkg, ok := strings.Cut(typ.PkgPath(), "/internal/")
	if !ok {
		tb.Fatalf("%s is of %s, outside internal/", mod.Name(), typ.PkgPath())
	}
	queues := 0
	if typ.Kind() == reflect.Struct {
		for f := range typ.Fields() {
			if f.Type == reflect.TypeFor[*actionq.Queue]() {
				queues++
			}
		}
	}
	return filepath.Join("..", "..", "internal", filepath.FromSlash(path.Clean(pkg))), queues
}

// TestHealthFixes: every fix a report's golden shows is a setting, or a settings group, that
// exists, and every part a setting.
func TestHealthFixes(t *testing.T) {
	t.Parallel()
	fields := testText(t).fields
	files, err := filepath.Glob("../../internal/*/" + healthtest.File)
	if err != nil {
		t.Fatal(err)
	}
	nested, err := filepath.Glob("../../internal/*/*/" + healthtest.File)
	if err != nil {
		t.Fatal(err)
	}
	fixes := 0
	for _, file := range slices.Concat(files, nested) {
		golden, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(golden)) {
			fix, isFix := strings.CutPrefix(strings.TrimSuffix(line, "\n"), healthtest.FixPrefix)
			part, isPart := strings.CutPrefix(fix, healthtest.PartPrefix)
			if !isFix && !isPart || strings.HasPrefix(fix, "https://") {
				continue
			}
			fixes++
			group, key, _ := strings.Cut(fix, "/")
			if isPart {
				group, key, _ = strings.Cut(part, ".")
			}
			known, ok := fields[group]
			if !ok || (isPart || key != "") && !slices.ContainsFunc(known, func(f settings.FieldInfo) bool { return f.Key == key }) {
				t.Errorf("%s: fix %q isn't a setting", file, fix)
			}
		}
	}
	if fixes == 0 {
		t.Error("no golden shows a fix")
	}
}
