package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/clisock"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/webapi"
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

// applyLimit bounds applySettings' request; the bot's own limit for it is shorter.
const applyLimit = 30 * time.Second

// applySettings is settingscli.Apply over the bot's socket.
func applySettings(ctx context.Context, socket, group string) (bool, error) {
	target := "http://kei-kun" + strings.Replace(dashboard.PathInstall, "{group}", url.PathEscape(group), 1)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, http.NoBody)
	if err != nil {
		return false, fmt.Errorf("request: %w", err)
	}
	resp, err := clisock.Client(socket, applyLimit).Do(req)
	if errors.Is(err, clisock.ErrNotRunning) {
		return false, nil
	}
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return false, ue.Err // without the made-up address
	}
	if err != nil {
		return false, fmt.Errorf("ask the bot: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only
	if resp.StatusCode != http.StatusOK {
		var env webapi.Envelope
		_ = json.NewDecoder(resp.Body).Decode(&env) // without one, the status says enough
		return false, fmt.Errorf("the bot answered %s: %s", resp.Status, env.Error.Message)
	}
	var out dashboard.Installed
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return false, fmt.Errorf("read the bot's answer: %w", err)
	}
	return !out.Restart, nil
}
