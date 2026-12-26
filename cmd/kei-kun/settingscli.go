package main

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"time"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/redact"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingscli"
)

// cliConnectTimeout bounds the CLI's one attempt to reach the database: unlike the bot, it
// doesn't wait for Postgres to come up.
const cliConnectTimeout = 5 * time.Second

// settingsCommand runs `kei-kun settings args…` (internal/settingscli) on the groups of
// settingsList, for the server bound in the database get's environment names. The groups' text
// is the English of the catalogs in catalogs (locales.FS), loaded once the command line parses
// and before anything else, so a broken catalog fails the command without reaching the database.
func settingsCommand(ctx context.Context, args []string, get func(string) string, catalogs fs.FS, out, errOut io.Writer,
) int {
	var socket string
	open := func(ctx context.Context) ([]settingscli.Editor, func(), error) {
		catalog, err := i18n.Load(catalogs)
		if err != nil {
			return nil, nil, fmt.Errorf("load message catalogs: %w", err)
		}
		cfg, err := LoadCLIConfig(get)
		if err != nil {
			return nil, nil, fmt.Errorf("config: %w", err)
		}
		socket = cfg.CLISocket
		pool, err := db.Connect(ctx, cfg.DatabaseURL, cliConnectTimeout)
		if err != nil {
			return nil, nil, err
		}
		guild, err := cliBoundServer(ctx, pool)
		if err != nil {
			pool.Close()
			return nil, nil, err
		}
		log := slog.New(redact.NewHandler(slog.NewTextHandler(errOut, &slog.HandlerOptions{Level: slog.LevelWarn}),
			cfg.Secrets...))
		eds, err := describeGroups(settings.NewRegistry(pool, guild, catalog.English, log), localeChoices(catalog))
		if err != nil {
			pool.Close()
			return nil, nil, err
		}
		return eds, pool.Close, nil
	}
	apply := func(ctx context.Context, group string) (bool, error) { return applySettings(ctx, socket, group) }
	return settingscli.Run(ctx, args, open, apply, out, errOut)
}

// describeGroups adds every group of settingsList, with locales shared.locale's choices, to
// reg and returns them as editors.
func describeGroups(reg *settings.Registry, locales []settings.LiteralChoice) ([]settingscli.Editor, error) {
	groups, err := describedGroups(reg, locales)
	if err != nil {
		return nil, err
	}
	eds := make([]settingscli.Editor, len(groups))
	for i, g := range groups {
		eds[i] = g
	}
	return eds, nil
}

// describedGroups adds every group of settingsList to reg without touching the database and
// returns them.
func describedGroups(reg *settings.Registry, locales []settings.LiteralChoice) ([]*settings.Group, error) {
	for _, g := range settingsList(&botSettings{}, locales, reg.Guild()) {
		if err := g.describe(reg); err != nil {
			return nil, err
		}
	}
	return reg.Groups(), nil
}
