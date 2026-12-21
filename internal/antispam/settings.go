package antispam

import (
	"errors"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys that Validate names.
const (
	keyHoneypotAction         = "honeypot_action"
	keyHoneypotDeleteMessages = "honeypot_delete_messages"
	keyHoneypotNotice         = "honeypot_notice"
	keyHoneypotNoticeText     = "honeypot_notice_text"
	keyDuplicateChannels      = "duplicate_channels"
	keyDuplicateWindow        = "duplicate_window"
	keyDuplicateMinTextLength = "duplicate_min_text_length"
	keyDuplicateTimeout       = "duplicate_timeout"
)

// Settings are anti-spam's settings.
type Settings struct {
	HoneypotChannel    snowflake.ID
	HoneypotAction     Action
	HoneypotDeleteSpan time.Duration // message history deleted with the ban
	// HoneypotNotice posts a notice in the honeypot channel saying what it is (ADR 0021).
	HoneypotNotice bool
	// HoneypotNoticeText is the notice's text, as written; "" is the default text for the
	// action, in the server language.
	HoneypotNoticeText string

	Dup           DupConfig
	DupMinTextLen int
	DupTimeout    time.Duration
	AlertRoleID   snowflake.ID // pinged on duplicate alerts; optional
}

// Validate reports values Discord or the detector can't work with, by setting key.
func (s Settings) Validate() error {
	var errs []error
	switch {
	case s.HoneypotDeleteSpan < 0 || s.HoneypotDeleteSpan > duration.MaxBanDelete:
		errs = append(errs, core.ErrBetween(keyHoneypotDeleteMessages, 0, duration.MaxBanDelete))
	case s.HoneypotAction == ActionSoftban && s.HoneypotDeleteSpan == 0:
		errs = append(errs, core.ErrAboveZeroWhen(keyHoneypotDeleteMessages, keyHoneypotAction, string(ActionSoftban)))
	}
	if s.DupTimeout < time.Second || s.DupTimeout > duration.MaxTimeout {
		errs = append(errs, core.ErrBetween(keyDuplicateTimeout, time.Second, duration.MaxTimeout))
	}
	if s.Dup.Channels < 2 {
		errs = append(errs, core.ErrAtLeast(keyDuplicateChannels, 2))
	}
	if s.Dup.Window <= 0 {
		errs = append(errs, core.ErrAboveZero(keyDuplicateWindow))
	}
	if s.DupMinTextLen < 1 {
		errs = append(errs, core.ErrAtLeast(keyDuplicateMinTextLength, 1))
	}
	return errors.Join(errs...)
}

// DefaultSettings are anti-spam's defaults: no honeypot channel, so the honeypot is off until
// one is set; the notice on, so a honeypot channel says what it is once set. Whether anti-spam acts is its module mode (ADR 0020).
func DefaultSettings() Settings {
	return Settings{
		HoneypotAction:     ActionBan,
		HoneypotDeleteSpan: time.Hour,
		HoneypotNotice:     true,
		Dup:                DupConfig{Channels: 3, Window: 30 * time.Second},
		DupMinTextLen:      10,
		DupTimeout:         time.Hour,
	}
}

// SettingsSpec describes anti-spam's settings group; its text is locales/en/antispam.json's.
// antispam.exempt shows as a line of its own, last (ADR 0018 §8).
func SettingsSpec() settings.Spec[Settings] {
	const honeypot, dup, alerts, exemptions = "honeypot", "duplicates", "alerts", "exemptions"
	return settings.Spec[Settings]{
		Name:    "antispam",
		Module:  "antispam",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Channel("honeypot_channel", func(s *Settings) *snowflake.ID { return &s.HoneypotChannel }, settings.Opts{
				Section:      honeypot,
				ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildForum},
			}),
			settings.Enum(keyHoneypotAction, func(s *Settings) *Action { return &s.HoneypotAction },
				[]settings.Choice{{Value: string(ActionBan)}, {Value: string(ActionSoftban)}}, settings.Opts{Section: honeypot}),
			settings.Duration(keyHoneypotDeleteMessages, func(s *Settings) *time.Duration { return &s.HoneypotDeleteSpan }, settings.Opts{Section: honeypot}),
			settings.Bool(keyHoneypotNotice, func(s *Settings) *bool { return &s.HoneypotNotice }, settings.Opts{Section: honeypot}),
			settings.String(keyHoneypotNoticeText, func(s *Settings) *string { return &s.HoneypotNoticeText }, settings.Opts{
				Section: honeypot, Optional: true, MaxLen: noticeMaxLen, Multiline: true, Placeholder: true,
			}),
			settings.Int(keyDuplicateChannels, func(s *Settings) *int { return &s.Dup.Channels }, settings.Opts{Section: dup}),
			settings.Duration(keyDuplicateWindow, func(s *Settings) *time.Duration { return &s.Dup.Window }, settings.Opts{Section: dup}),
			settings.Int(keyDuplicateMinTextLength, func(s *Settings) *int { return &s.DupMinTextLen }, settings.Opts{Section: dup}),
			settings.Duration(keyDuplicateTimeout, func(s *Settings) *time.Duration { return &s.DupTimeout }, settings.Opts{Section: dup}),
			settings.Role("alert_role", func(s *Settings) *snowflake.ID { return &s.AlertRoleID }, settings.Opts{Section: alerts}),
		},
		Scopes: []settings.ScopeRef{{Scope: ScopeExempt, Section: exemptions}},
	}
}
