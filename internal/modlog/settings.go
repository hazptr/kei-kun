package modlog

import (
	"errors"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/settings"
)

// The setting keys Validate names.
const (
	keyMessageCacheTTL = "message_cache_ttl"
	keyMessageLogTTL   = "message_log_ttl"
	keyMemberEventsTTL = "member_events_ttl"
)

// The bounds of message_log_ttl (ADR 0013 §6): long enough to look back on, short enough that
// deleted content isn't kept indefinitely.
const (
	minLogTTL = 24 * time.Hour
	maxLogTTL = 90 * 24 * time.Hour
)

// The bounds of member_events_ttl (ADR 0013 §7): a month at least, so a mistyped value can't
// wipe the history; ten years at most.
const (
	minMemberEventsTTL = 30 * duration.Day
	maxMemberEventsTTL = 3650 * duration.Day
)

// Settings are modlog's settings. The log channels are shared (core.Shared.Logs).
type Settings struct {
	IgnoredChannels []snowflake.ID // no message logging (log channels are always ignored)
	CacheTTL        time.Duration
	LogTTL          time.Duration // how long recorded edits and deletes are kept (message_log)
	MemberEventsTTL time.Duration // how long member_events rows are kept
}

// Validate implements core.Settings.
func (s Settings) Validate() error {
	var errs []error
	if s.CacheTTL <= 0 {
		// A purge with a TTL of 0 or less empties the cache on every run.
		errs = append(errs, core.ErrAboveZero(keyMessageCacheTTL))
	}
	if s.LogTTL < minLogTTL || s.LogTTL > maxLogTTL {
		errs = append(errs, core.ErrBetween(keyMessageLogTTL, minLogTTL, maxLogTTL))
	}
	if s.MemberEventsTTL < minMemberEventsTTL || s.MemberEventsTTL > maxMemberEventsTTL {
		errs = append(errs, core.ErrBetween(keyMemberEventsTTL, minMemberEventsTTL, maxMemberEventsTTL))
	}
	return errors.Join(errs...)
}

// DefaultSettings are modlog's defaults: a week of cached messages, 30 days of recorded edits and
// deletes, three years of member history, no channel ignored.
func DefaultSettings() Settings {
	return Settings{CacheTTL: 7 * 24 * time.Hour, LogTTL: 30 * 24 * time.Hour, MemberEventsTTL: 3 * 365 * duration.Day}
}

// SettingsSpec describes modlog's settings group. It only observes, so it has no shadow mode.
func SettingsSpec() settings.Spec[Settings] {
	const section = "Message logging"
	return settings.Spec[Settings]{
		Name:    "modlog",
		Module:  "modlog",
		Title:   "Logging",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			// Admin-only, like the log channels: staff could otherwise turn logging off for a channel.
			settings.Channels("ignored_channels", func(s *Settings) *[]snowflake.ID { return &s.IgnoredChannels }, settings.Opts{
				Label: "Ignored channels", Help: "Edits and deletes here and in their threads aren't logged or cached.", Section: section,
				AdminOnly: true,
			}),
			settings.Duration(keyMessageCacheTTL, func(s *Settings) *time.Duration { return &s.CacheTTL }, settings.Opts{
				Label: "Message cache", Help: "How long message content is kept for edit and delete logs.", Section: section,
			}),
			// Admin-only, like ignored_channels: it decides how long deleted content stays readable.
			settings.Duration(keyMessageLogTTL, func(s *Settings) *time.Duration { return &s.LogTTL }, settings.Opts{
				Label: "Message log", Help: "How long deleted and edited messages are kept.", Section: section,
				AdminOnly: true,
			}),
			// Admin-only: it decides how long a person's history is kept.
			settings.Duration(keyMemberEventsTTL, func(s *Settings) *time.Duration { return &s.MemberEventsTTL }, settings.Opts{
				Label: "Member history", Help: "How long joins, leaves, kicks, bans and name changes are kept.",
				Section: "Member history", AdminOnly: true,
			}),
		},
	}
}
