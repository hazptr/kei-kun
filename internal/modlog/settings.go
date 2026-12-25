package modlog

import (
	"errors"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Name is the module's name and settings group.
const Name = "modlog"

// The keys of the log channels, which main reads for the channels no feature may purge.
const (
	KeyLogMessages      = "log_messages"
	KeyLogMembers       = "log_members"
	KeyLogMemberUpdates = "log_member_updates"
)

// The setting keys Validate names.
const (
	keyMessageCacheTTL = "message_cache_ttl"
	keyMessageLogTTL   = "message_log_ttl"
	keyMemberEventsTTL = "member_events_ttl"
	keyAttachUploads   = "attachment_uploads"
	keyAttachMaxSize   = "attachment_max_size"
	keyAttachBudget    = "attachment_budget"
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

// KeyAttachmentCopies is the switch of the attachment copies; main asks the settings since when it is on.
const KeyAttachmentCopies = "attachment_copies"

// The bounds of attachment_max_size, in MB (ADR 0013 §16): Discord's free upload limit is 10 MB,
// larger files come with boosts and Nitro.
const (
	minAttachMaxSize = 1
	maxAttachMaxSize = 25
)

// The bounds of attachment_budget, in GB (ADR 0013 §16).
const (
	minAttachBudget = 1
	maxAttachBudget = 500
)

// Settings are modlog's settings. The mod log's channel is shared (core.Shared.Logs).
type Settings struct {
	// The channel each log posts to; 0 turns the log off.
	LogMessages      snowflake.ID // edits, deletes, bulk deletes
	LogMembers       snowflake.ID // joins, leaves
	LogMemberUpdates snowflake.ID // nickname, role, server avatar changes

	IgnoredChannels []snowflake.ID // no message logging (log channels are always ignored)
	CacheTTL        time.Duration
	LogTTL          time.Duration // how long recorded edits and deletes are kept (message_log)
	MemberEventsTTL time.Duration // how long member_events rows are kept
	// AttachmentCopies copies the attachments of logged messages.
	AttachmentCopies bool
	// AttachmentUploads adds a deleted message's copies to its post in the log channel, where nothing removes them.
	AttachmentUploads bool
	AttachmentMaxSize int // MB: a larger file is recorded too_large without a download
	AttachmentBudget  int // GB the copies may use, counted by distinct file
}

// AttachmentMaxBytes is AttachmentMaxSize in bytes.
func (s Settings) AttachmentMaxBytes() int64 { return int64(s.AttachmentMaxSize) << 20 }

// AttachmentBudgetBytes is AttachmentBudget in bytes.
func (s Settings) AttachmentBudgetBytes() int64 { return int64(s.AttachmentBudget) << 30 }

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
	if s.AttachmentMaxSize < minAttachMaxSize || s.AttachmentMaxSize > maxAttachMaxSize {
		errs = append(errs, core.ErrBetween(keyAttachMaxSize, minAttachMaxSize, maxAttachMaxSize))
	}
	if s.AttachmentBudget < minAttachBudget || s.AttachmentBudget > maxAttachBudget {
		errs = append(errs, core.ErrBetween(keyAttachBudget, minAttachBudget, maxAttachBudget))
	}
	return errors.Join(errs...)
}

// DefaultSettings are modlog's defaults: a week of cached messages, 30 days of recorded edits and
// deletes, three years of member history, no log channel, none ignored; attachment copies off (members'
// files are kept, or put in the log channel, only once an admin says so), up to 8 MB a file and 20 GB in all once on.
func DefaultSettings() Settings {
	return Settings{
		CacheTTL: 7 * 24 * time.Hour, LogTTL: 30 * 24 * time.Hour, MemberEventsTTL: 3 * 365 * duration.Day,
		AttachmentMaxSize: 8, AttachmentBudget: 20,
	}
}

// SettingsSpec describes modlog's settings group. It only observes, so it has no shadow mode.
func SettingsSpec() settings.Spec[Settings] {
	const (
		section     = "message_logging"
		attachments = "attachment_copies"
	)
	logChannel := func(key string, f func(*Settings) *snowflake.ID) settings.Field[Settings] {
		// Admin-only: staff could otherwise send logged message content elsewhere.
		return settings.Channel(key, f, settings.Opts{
			Section: "log_channels", Search: true, ChannelTypes: settings.LogChannelTypes(), Protected: true, UnsetOff: true,
		})
	}
	return settings.Spec[Settings]{
		Name:    Name,
		Module:  Name,
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			logChannel(KeyLogMessages, func(s *Settings) *snowflake.ID { return &s.LogMessages }),
			logChannel(KeyLogMembers, func(s *Settings) *snowflake.ID { return &s.LogMembers }),
			logChannel(KeyLogMemberUpdates, func(s *Settings) *snowflake.ID { return &s.LogMemberUpdates }),
			// Admin-only, like the log channels: staff could otherwise turn logging off for a channel.
			settings.Channels("ignored_channels", func(s *Settings) *[]snowflake.ID { return &s.IgnoredChannels }, settings.Opts{
				Section: section, Search: true, Protected: true,
			}),
			settings.Duration(keyMessageCacheTTL, func(s *Settings) *time.Duration { return &s.CacheTTL }, settings.Opts{Section: section, Search: true}),
			// Admin-only, like ignored_channels: it decides how long deleted content stays readable.
			settings.Duration(keyMessageLogTTL, func(s *Settings) *time.Duration { return &s.LogTTL }, settings.Opts{
				Section: section, Search: true, Protected: true,
			}),
			// Admin-only: it decides how long a person's history is kept.
			settings.Duration(keyMemberEventsTTL, func(s *Settings) *time.Duration { return &s.MemberEventsTTL }, settings.Opts{
				Section: "member_history", Search: true, Protected: true,
			}),
			// Admin-only, like the log: they decide what deleted content stays viewable, and the disk.
			settings.Bool(KeyAttachmentCopies, func(s *Settings) *bool { return &s.AttachmentCopies }, settings.Opts{
				Section: attachments, Search: true, Protected: true,
			}),
			settings.Bool(keyAttachUploads, func(s *Settings) *bool { return &s.AttachmentUploads }, settings.Opts{
				Section: attachments, Protected: true, When: settings.When{Key: KeyAttachmentCopies},
			}),
			settings.Int(keyAttachMaxSize, func(s *Settings) *int { return &s.AttachmentMaxSize }, settings.Opts{
				Section: attachments, Protected: true, When: settings.When{Key: KeyAttachmentCopies},
			}),
			// Without When: it limits the copies already kept too.
			settings.Int(keyAttachBudget, func(s *Settings) *int { return &s.AttachmentBudget }, settings.Opts{
				Section: attachments, Protected: true,
			}),
		},
	}
}
