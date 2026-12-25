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

// Setting keys that Validate, health and other settings name.
const (
	keyHoneypotChannel        = "honeypot_channel"
	keyHoneypotAction         = "honeypot_action"
	keyHoneypotDeleteMessages = "honeypot_delete_messages"
	keyHoneypotDM             = "honeypot_dm"
	keyHoneypotNotice         = "honeypot_notice"
	keyHoneypotNoticeHeading  = "honeypot_notice_heading"
	keyHoneypotNoticeText     = "honeypot_notice_text"
	keyHoneypotNoticeImage    = "honeypot_notice_image"
	keyHoneypotNoticeColor    = "honeypot_notice_color"
	keyHoneypotNoticeCounter  = "honeypot_notice_counter"
	keyHoneypotNoticeStart    = "honeypot_notice_count_start"
	keyDuplicateChannels      = "duplicate_channels"
	keyDuplicateCopies        = "duplicate_copies"
	keyDuplicateWindow        = "duplicate_window"
	keyDuplicateMinTextLength = "duplicate_min_text_length"
	keyDuplicateTimeout       = "duplicate_timeout"
)

// Settings are anti-spam's settings.
type Settings struct {
	HoneypotChannel    snowflake.ID
	HoneypotAction     Action
	HoneypotDeleteSpan time.Duration // message history deleted with the ban
	HoneypotDM         bool          // tells the member before the ban
	// HoneypotNotice posts a notice in the honeypot channel saying what it is (ADR 0021).
	HoneypotNotice bool
	// HoneypotNoticeHeading is the notice's heading; "" is the default in the server language.
	HoneypotNoticeHeading string
	// HoneypotNoticeText is the notice's text, as written; "" is the default text for the
	// action, in the server language.
	HoneypotNoticeText string
	// HoneypotNoticeImage is an https link to the notice's picture; "" is the bot's own.
	HoneypotNoticeImage string
	// HoneypotNoticeColor is the notice's accent color, "#rrggbb"; "" is none.
	HoneypotNoticeColor string
	// HoneypotNoticeCounter shows the bans on the notice: HoneypotNoticeStart plus the bot's own.
	HoneypotNoticeCounter bool
	HoneypotNoticeStart   int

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
	if s.HoneypotNoticeImage != "" && !imageURL(s.HoneypotNoticeImage) {
		errs = append(errs, core.ErrNotHTTPSURL(keyHoneypotNoticeImage))
	}
	if _, ok := parseColor(s.HoneypotNoticeColor); !ok {
		errs = append(errs, core.ErrNotColor(keyHoneypotNoticeColor))
	}
	if s.HoneypotNoticeStart < 0 || s.HoneypotNoticeStart > maxCountStart {
		errs = append(errs, core.ErrBetween(keyHoneypotNoticeStart, 0, maxCountStart))
	}
	return errors.Join(append(errs, s.validateDup()...)...)
}

// validateDup reports the duplicate rule's part of Validate.
func (s Settings) validateDup() []error {
	var errs []error
	if s.DupTimeout < time.Second || s.DupTimeout > duration.MaxTimeout {
		errs = append(errs, core.ErrBetween(keyDuplicateTimeout, time.Second, duration.MaxTimeout))
	}
	if s.Dup.Channels < 2 {
		errs = append(errs, core.ErrAtLeast(keyDuplicateChannels, 2))
	}
	if s.Dup.Copies < 3 {
		errs = append(errs, core.ErrAtLeast(keyDuplicateCopies, 3))
	}
	if s.Dup.Window <= 0 {
		errs = append(errs, core.ErrAboveZero(keyDuplicateWindow))
	}
	if s.DupMinTextLen < 1 {
		errs = append(errs, core.ErrAtLeast(keyDuplicateMinTextLength, 1))
	}
	return errs
}

// DefaultSettings are anti-spam's defaults: no honeypot channel, so the honeypot is off until
// one is set; the notice on, so a honeypot channel says what it is once set. Whether anti-spam acts is its module mode (ADR 0020).
func DefaultSettings() Settings {
	return Settings{
		HoneypotAction:     ActionBan,
		HoneypotDeleteSpan: time.Hour,
		HoneypotDM:         true,
		HoneypotNotice:     true,

		HoneypotNoticeCounter: true,

		Dup:           DupConfig{Channels: 3, Copies: 5, Window: 2 * time.Minute},
		DupMinTextLen: 20,
		DupTimeout:    time.Hour,
	}
}

// SettingsSpec describes anti-spam's settings group; its text is locales/en/antispam.json's.
// antispam.exempt shows as a line of its own, last (ADR 0018 §8). What decides who is banned or timed out,
// and what is deleted, is protected: settings.antispam is Staff's by default, who may not do so themselves.
func SettingsSpec() settings.Spec[Settings] {
	const honeypot, dup, alerts, exemptions = "honeypot", "duplicates", "alerts", "exemptions"
	trapping := settings.When{Key: keyHoneypotChannel}
	noticed := settings.When{Key: keyHoneypotNotice}
	return settings.Spec[Settings]{
		Name:    "antispam",
		Module:  "antispam",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Channel(keyHoneypotChannel, func(s *Settings) *snowflake.ID { return &s.HoneypotChannel }, settings.Opts{
				Section: honeypot, Search: true, Protected: true,
				ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildForum},
			}),
			settings.Enum(keyHoneypotAction, func(s *Settings) *Action { return &s.HoneypotAction },
				[]settings.Choice{{Value: string(ActionBan)}, {Value: string(ActionSoftban)}}, settings.Opts{Section: honeypot, Protected: true, When: trapping}),
			settings.Duration(keyHoneypotDeleteMessages, func(s *Settings) *time.Duration { return &s.HoneypotDeleteSpan }, settings.Opts{Section: honeypot, Protected: true, When: trapping}),
			settings.Bool(keyHoneypotDM, func(s *Settings) *bool { return &s.HoneypotDM }, settings.Opts{Section: honeypot, When: trapping}),
			settings.Bool(keyHoneypotNotice, func(s *Settings) *bool { return &s.HoneypotNotice }, settings.Opts{Section: honeypot, When: trapping}),
			settings.String(keyHoneypotNoticeHeading, func(s *Settings) *string { return &s.HoneypotNoticeHeading }, settings.Opts{
				Section: honeypot, When: noticed, Optional: true, MaxLen: noticeMaxHeading, Placeholder: true,
			}),
			settings.String(keyHoneypotNoticeText, func(s *Settings) *string { return &s.HoneypotNoticeText }, settings.Opts{
				Section: honeypot, When: noticed, Optional: true, MaxLen: noticeMaxLen, Multiline: true, Placeholder: true,
			}),
			settings.String(keyHoneypotNoticeImage, func(s *Settings) *string { return &s.HoneypotNoticeImage }, settings.Opts{
				Section: honeypot, When: noticed, Optional: true, MaxLen: noticeMaxURL,
			}),
			settings.String(keyHoneypotNoticeColor, func(s *Settings) *string { return &s.HoneypotNoticeColor }, settings.Opts{
				Section: honeypot, Search: true, When: noticed, Optional: true,
			}),
			settings.Bool(keyHoneypotNoticeCounter, func(s *Settings) *bool { return &s.HoneypotNoticeCounter }, settings.Opts{Section: honeypot, When: noticed}),
			settings.Int(keyHoneypotNoticeStart, func(s *Settings) *int { return &s.HoneypotNoticeStart }, settings.Opts{Section: honeypot, When: settings.When{Key: keyHoneypotNoticeCounter}}),
			settings.Int(keyDuplicateChannels, func(s *Settings) *int { return &s.Dup.Channels }, settings.Opts{Section: dup, Search: true, Protected: true}),
			settings.Int(keyDuplicateCopies, func(s *Settings) *int { return &s.Dup.Copies }, settings.Opts{Section: dup, Protected: true}),
			settings.Duration(keyDuplicateWindow, func(s *Settings) *time.Duration { return &s.Dup.Window }, settings.Opts{Section: dup, Protected: true}),
			settings.Int(keyDuplicateMinTextLength, func(s *Settings) *int { return &s.DupMinTextLen }, settings.Opts{Section: dup, Protected: true}),
			settings.Duration(keyDuplicateTimeout, func(s *Settings) *time.Duration { return &s.DupTimeout }, settings.Opts{Section: dup, Search: true, Protected: true}),
			settings.Role("alert_role", func(s *Settings) *snowflake.ID { return &s.AlertRoleID }, settings.Opts{Section: alerts, Search: true}),
		},
		Scopes: []settings.ScopeRef{{Scope: ScopeExempt, Section: exemptions}},
	}
}
