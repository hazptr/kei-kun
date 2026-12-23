package botprofile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/failtext"
	"github.com/hazptr/kei-kun/internal/restlimit"
)

const (
	// maxReason bounds Discord's reason in the health, in characters.
	maxReason = 200
	// The wait after a temporary failure, doubling from first to max.
	retryFirst = time.Minute
	retryMax   = time.Hour
)

// written is the last description handled: text is in Discord, or failed on the group's revision.
type written struct {
	text     string
	failed   bool
	revision int64
	// wait and retry are a temporary failure's: the last wait, and the next try. Zero: only a
	// save brings one.
	wait  time.Duration
	retry time.Time
}

// due is whether want, set on the group's revision rev, needs a try at now.
func (w *written) due(want string, rev int64, now time.Time) bool {
	if want != w.text {
		return true
	}
	return w.failed && (rev != w.revision || !w.retry.IsZero() && !now.Before(w.retry))
}

// Description is the bot's description in Discord now.
func (m *Module) Description(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	app, err := m.rest.GetCurrentApplication(rest.WithCtx(ctx))
	if err != nil {
		return "", fmt.Errorf("read application: %w", err)
	}
	if app == nil {
		return "", errors.New("read application: empty answer")
	}
	return app.Description, nil
}

// writeDescription writes the description set, once per value: on the first run and after a save,
// and only when Discord has another one. Unset, nothing is read or written. A refused write is
// tried again after the next save of the shared group, a temporary failure also by itself, with a
// growing wait.
func (m *Module) writeDescription(ctx context.Context) error {
	// The revision first: a save in between is then a change still to come, not a missed one.
	rev := m.revision()
	want := m.settings.Current().Bot.Description
	if want == "" {
		m.written = written{}
		m.setProblem(nil)
		return nil
	}
	last := m.written
	if !last.due(want, rev, m.now()) {
		return nil
	}
	err := m.putDescription(ctx, want)
	if ctx.Err() != nil {
		return nil //nolint:nilerr // stopping: the next start writes it
	}
	m.written = written{text: want, failed: err != nil, revision: rev}
	if err == nil {
		m.setProblem(nil)
		return nil
	}
	m.log.WarnContext(ctx, "write description", slog.Any("err", err))
	p := &core.Problem{State: core.StateDegraded, Subject: msgHealthDescription(), Text: reason(err)}
	if temporary(err) {
		m.written.wait = retryFirst
		if want == last.text && rev == last.revision && last.wait > 0 {
			m.written.wait = min(2*last.wait, retryMax)
		}
		m.written.retry = m.now().Add(m.written.wait)
		p.Retry = m.written.retry
	} else {
		p.Fix = core.FixSetting("shared", core.KeyBotDescription)
	}
	m.setProblem(p)
	return nil
}

// temporary is whether the same call may work later without a change here.
func temporary(err error) bool {
	switch discorderr.Classify(err).Kind {
	case discorderr.RateLimited, discorderr.ServerError, discorderr.Timeout, discorderr.Network:
		return true
	case discorderr.Refused, discorderr.Cancelled, discorderr.Other:
	}
	return false
}

func (m *Module) putDescription(ctx context.Context, want string) error {
	has, err := m.Description(ctx)
	if err != nil || has == want {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	// The description alone: every field left out of the update stays as it is in Discord.
	if _, err = m.rest.UpdateCurrentApplication(discord.ApplicationUpdate{Description: &want}, rest.WithCtx(ctx)); err != nil {
		return fmt.Errorf("update application: %w", err)
	}
	m.log.InfoContext(ctx, "description written")
	return nil
}

func (m *Module) setProblem(p *core.Problem) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.problem = p
}

// reason is a failed call for the health, a refusal in Discord's own words.
func reason(err error) core.Msg {
	if errors.Is(err, restlimit.ErrNotSent) { // still within the wait of an earlier 429
		return failtext.Msg("HTTP 429")
	}
	f := discorderr.Classify(err)
	switch f.Kind {
	case discorderr.Refused:
		if text := discordText(err); text != "" {
			return msgHealthRefused(text)
		}
		return failtext.Msg("HTTP " + strconv.Itoa(f.Status))
	case discorderr.RateLimited, discorderr.ServerError:
		return failtext.Msg("HTTP " + strconv.Itoa(f.Status))
	case discorderr.Timeout:
		return failtext.Msg("timeout")
	case discorderr.Network:
		return failtext.Msg("connection failed")
	case discorderr.Cancelled, discorderr.Other:
	}
	return failtext.Msg("bad response body")
}

// discordText is what Discord says is wrong with the description, else with the call; "" for
// nothing.
func discordText(err error) string {
	var re *rest.Error
	if !errors.As(err, &re) || re == nil {
		return ""
	}
	text := re.Message
	var form struct {
		Description struct {
			Errors []struct {
				Message string `json:"message"`
			} `json:"_errors"`
		} `json:"description"`
	}
	if json.Unmarshal(re.Errors, &form) == nil && len(form.Description.Errors) > 0 {
		text = form.Description.Errors[0].Message
	}
	if r := []rune(text); len(r) > maxReason {
		text = string(r[:maxReason-1]) + "…"
	}
	return text
}
