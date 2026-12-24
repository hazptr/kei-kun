package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/access/accessapi"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// getGroups serves GET /groups of the dashboard's settings section over every group of
// settingsList (described, so each shows its defaults) to an Admin, with the Accept-Language
// header lang, and returns the response body.
func getGroups(t *testing.T, lang string) []byte {
	t.Helper()
	reg := settings.NewRegistry(nil, discordtest.GuildID, i18ntest.English(t), slog.New(slog.DiscardHandler))
	if _, err := describeGroups(reg, i18ntest.ShippedLocales[settings.LiteralChoice](t)); err != nil {
		t.Fatal(err)
	}
	cat, err := accessCatalog(i18ntest.Catalog(t), discordtest.GuildID)
	if err != nil {
		t.Fatal(err)
	}
	acc := access.New(cat, core.Fixed(access.Settings{}), nil, slog.New(slog.DiscardHandler)) // the defaults
	api, err := settingsSection(discordtest.GuildID, botSettings{groups: reg.Groups(), registry: reg}, i18n.NewLocales(i18ntest.Catalog(t), core.Fixed(settings.DefaultShared())), discordtest.Caches(), acc, noPeople{}, nil,
		func(context.Context) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	return serveGroups(t, api, lang)
}

// serveGroups serves GET /groups of api to a viewer holding every settings capability with the Accept-Language header lang.
func serveGroups(t *testing.T, api *settingsapi.API, lang string) []byte {
	t.Helper()
	s, err := webapi.Collect(api)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range s.Endpoints {
		if e.Method != http.MethodGet || e.Path != settingsapi.PathGroups {
			continue
		}
		all := api.Capabilities()
		caps := make([]core.CapID, len(all))
		for i := range all {
			caps[i] = all[i].ID
		}
		slices.Sort(caps)
		ctx := webapi.WithViewer(t.Context(), webapi.Viewer{UserID: 502, Name: "admin", Admin: true, Caps: caps})
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/x", nil)
		if lang != "" {
			r.Header.Set("Accept-Language", lang)
		}
		rec := httptest.NewRecorder()
		if err := e.Serve(rec, r); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		return rec.Body.Bytes()
	}
	t.Fatal("no GET /groups")
	return nil
}

// TestGroupsGolden: every group's GET /groups body in English, as the dashboard's settings
// section serves it, against testdata/groups.golden (GOLDEN_UPDATE=1 rewrites it).
func TestGroupsGolden(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	if err := json.Indent(&b, getGroups(t, "en"), "", "  "); err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "groups.golden", &b)
}

// checkGolden compares b, and a line's end, with testdata/name; GOLDEN_UPDATE=1 rewrites that.
func checkGolden(t *testing.T, name string, b *bytes.Buffer) {
	t.Helper()
	b.WriteByte('\n')
	got := b.String()
	p := filepath.Join("testdata", name)
	if os.Getenv("GOLDEN_UPDATE") == "1" {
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

// TestAccessGolden: GET /api/access in English over the real catalog and its defaults, as an Admin gets
// it, against testdata/access.golden (GOLDEN_UPDATE=1 rewrites it). The dashboard's search is tested on
// it and groups.golden.
func TestAccessGolden(t *testing.T) {
	t.Parallel()
	reg := settings.NewRegistry(nil, discordtest.GuildID, i18ntest.English(t), slog.New(slog.DiscardHandler))
	if _, err := describeGroups(reg, i18ntest.ShippedLocales[settings.LiteralChoice](t)); err != nil {
		t.Fatal(err)
	}
	modules, ok := reg.Group(settings.ModulesGroup)
	if !ok {
		t.Fatal("no modules group")
	}
	cat, err := accessCatalog(i18ntest.Catalog(t), discordtest.GuildID)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	api, err := accessPage(discordtest.GuildID, botSettings{groups: reg.Groups(), modulesGroup: modules},
		access.New(cat, core.Fixed(access.Settings{}), nil, log), &bot.Client{Caches: discordtest.Caches()}, nil, nil,
		i18n.NewLocales(i18ntest.Catalog(t), core.Fixed(settings.DefaultShared())), nil, log)
	if err != nil {
		t.Fatal(err)
	}
	eps := api.Endpoints()
	get := slices.IndexFunc(eps, func(e webapi.Endpoint) bool {
		return e.Method == http.MethodGet && e.Path == accessapi.PathAccess
	})
	ctx := webapi.WithViewer(t.Context(), webapi.Viewer{
		UserID: 502, Name: "admin", Admin: true, Member: core.Member{UserID: 502, Permissions: discord.PermissionAdministrator},
	})
	rec := httptest.NewRecorder()
	if err := eps[get].Serve(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, accessapi.PathAccess, nil)); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := json.Indent(&b, rec.Body.Bytes(), "", "  "); err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "access.golden", &b)
}
