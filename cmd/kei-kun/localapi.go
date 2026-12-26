package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/hazptr/kei-kun/internal/clisock"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
)

// The CLI's side of the running bot (ADR 0043): what the bot does for a command over the socket, and
// the command's request for it.

// installSettings returns dashboard.Deps.Install over groups: Group.Set with an empty change on no
// version always conflicts, which puts the stored row in use and writes nothing. restart is the
// settings page's rule (settingsapi.API.Restart).
func installSettings(groups []*settings.Group, restart func(settingsapi.Editor, settings.Doc) bool,
) func(ctx context.Context, group string) (bool, error) {
	return func(ctx context.Context, group string) (bool, error) {
		for _, g := range groups {
			if g.Name() != group {
				continue
			}
			doc, err := g.Set(ctx, settings.Actor{Via: settings.ViaCLI}, settings.Patch{})
			if err != nil && !errors.Is(err, settings.ErrConflict) {
				return false, fmt.Errorf("read settings group: %w", err)
			}
			return restart(g, doc), nil
		}
		return false, dashboard.ErrNoGroup
	}
}

// applySettings is settingscli.Apply over the bot's socket.
func applySettings(ctx context.Context, socket, group string) (bool, error) {
	target := strings.Replace(dashboard.PathInstall, "{group}", url.PathEscape(group), 1)
	answer, err := botOn(socket).Call(ctx, http.MethodPost, target, nil)
	if errors.Is(err, clisock.ErrNotRunning) {
		return false, nil
	}
	if err != nil {
		return false, err //nolint:wrapcheck // Call names what failed
	}
	var done dashboard.Installed
	if err := json.Unmarshal(answer, &done); err != nil {
		return false, fmt.Errorf("read the bot's answer: %w", err)
	}
	return !done.Restart, nil
}
