package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/antispam"
	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/modlog"
	"github.com/hazptr/kei-kun/internal/settings"
)

// The settings groups' variables are only their first start's seed (ADR 0004), and only for a
// server adopted from GUILD_ID (seedEnv): a group with no row in the database is seeded from
// them, and from then on the stored value wins. Each seed reads its group's variables through
// get, an unset one taking the group's default, and reports every bad value at once: those
// that don't parse by variable, those the group's Validate refuses by setting key.

// envSetting is a setting the environment seeds: its group and key, and the variables that set
// it, the first one set taking precedence.
type envSetting struct {
	group, key string
	vars       []string
}

// envSettings maps each seeded setting to its variables (docs/configuration.md lists the same).
func envSettings() []envSetting {
	return []envSetting{
		{"access", "staff_roles", []string{"STAFF_ROLE_IDS"}},
		{"shared", "log_mod", []string{"LOG_CHANNEL_MOD", "LOG_CHANNEL_ID"}},
		{"antispam", "honeypot_channel", []string{"HONEYPOT_CHANNEL_ID"}},
		{"antispam", "honeypot_action", []string{"HONEYPOT_ACTION"}},
		{"antispam", "honeypot_delete_messages", []string{"HONEYPOT_DELETE_MESSAGES"}},
		{"antispam", "duplicate_channels", []string{"DUPLICATE_CHANNELS"}},
		{"antispam", "duplicate_window", []string{"DUPLICATE_WINDOW"}},
		{"antispam", "duplicate_min_text_length", []string{"DUPLICATE_MIN_TEXT_LENGTH"}},
		{"antispam", "duplicate_timeout", []string{"DUPLICATE_TIMEOUT"}},
		{"antispam", "alert_role", []string{"ANTISPAM_ALERT_ROLE_ID"}},
		{modlog.Name, modlog.KeyLogMessages, []string{"LOG_CHANNEL_MESSAGES", "LOG_CHANNEL_ID"}},
		{modlog.Name, modlog.KeyLogMembers, []string{"LOG_CHANNEL_MEMBERS", "LOG_CHANNEL_ID"}},
		{modlog.Name, modlog.KeyLogMemberUpdates, []string{"LOG_CHANNEL_MEMBER_UPDATES", "LOG_CHANNEL_ID"}},
		{modlog.Name, "ignored_channels", []string{"LOG_IGNORED_CHANNEL_IDS"}},
		{modlog.Name, "message_cache_ttl", []string{"MESSAGE_CACHE_TTL"}},
	}
}

// seedVariables is every variable a seed reads, once each, in envSettings' order.
func seedVariables() []string {
	var out []string
	for _, s := range envSettings() {
		for _, v := range s.vars {
			if !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	return out
}

// seedEnv is the environment the seeds read for b (ADR 0012 §3). Only a binding adopted from
// GUILD_ID seeds from get: the variables name that server's channels and roles. A server bound
// by a join seeds from the defaults; each seed variable set gets one warning.
func seedEnv(ctx context.Context, b binding.Binding, get func(string) string, log *slog.Logger) func(string) string {
	if b.Via == binding.ViaAdopt {
		return get
	}
	for _, v := range seedVariables() {
		if strings.TrimSpace(get(v)) != "" {
			log.WarnContext(ctx, "settings: env seed ignored", slog.String("variable", v))
		}
	}
	return func(string) string { return "" }
}

// envVariable names the variable that sets group's key in get's environment: the first of its
// variables that is set (not blank, as envReader reads them; an ID of 0 is refused there, so
// a set ID variable is never one the seed passed over), or "" when none is and the seed took
// the default.
func envVariable(get func(string) string, group, key string) string {
	for _, s := range envSettings() {
		if s.group != group || s.key != key {
			continue
		}
		for _, v := range s.vars {
			if strings.TrimSpace(get(v)) != "" {
				return v
			}
		}
	}
	return ""
}

// seedAccess reads the access group for guild: Staff's roles.
func seedAccess(guild snowflake.ID) func(get func(string) string) (access.Settings, error) {
	return func(get func(string) string) (access.Settings, error) {
		r := &envReader{get: get}
		s := access.SettingsSpec(guild).Default()
		s.StaffRoles = r.ids("STAFF_ROLE_IDS")
		r.validate(s)
		return s, errors.Join(r.errs...)
	}
}

// seedShared reads the shared group: the mod log's channel.
func seedShared(get func(string) string) (core.Shared, error) {
	r := &envReader{get: get}
	s := settings.DefaultShared()
	s.Logs.Mod = r.logChannel("LOG_CHANNEL_MOD", r.id("LOG_CHANNEL_ID"))
	r.validate(s)
	return s, errors.Join(r.errs...)
}

// logChannel is the log channel variable names, or else fallback, LOG_CHANNEL_ID's.
func (r *envReader) logChannel(variable string, fallback snowflake.ID) snowflake.ID {
	if id := r.id(variable); id != 0 {
		return id
	}
	return fallback
}

// seedAntispam reads anti-spam's group. Whether anti-spam acts is its module mode, Off on a fresh
// deployment (ADR 0020), not a variable.
func seedAntispam(get func(string) string) (antispam.Settings, error) {
	r := &envReader{get: get}
	d := antispam.DefaultSettings()
	s := antispam.Settings{
		HoneypotChannel:    r.id("HONEYPOT_CHANNEL_ID"),
		HoneypotDeleteSpan: r.duration("HONEYPOT_DELETE_MESSAGES", d.HoneypotDeleteSpan),
		// The notice has no variables: it is set on the dashboard or with the CLI.
		HoneypotNotice:        d.HoneypotNotice,
		HoneypotNoticeCounter: d.HoneypotNoticeCounter,
		Dup: antispam.DupConfig{
			Channels: r.integer("DUPLICATE_CHANNELS", d.Dup.Channels),
			Window:   r.duration("DUPLICATE_WINDOW", d.Dup.Window),
		},
		DupMinTextLen: r.integer("DUPLICATE_MIN_TEXT_LENGTH", d.DupMinTextLen),
		DupTimeout:    r.duration("DUPLICATE_TIMEOUT", d.DupTimeout),
		AlertRoleID:   r.id("ANTISPAM_ALERT_ROLE_ID"),
	}
	act, err := antispam.ParseHoneypotAction(r.str("HONEYPOT_ACTION", string(d.HoneypotAction)))
	if err != nil {
		r.errs = append(r.errs, fmt.Errorf("HONEYPOT_ACTION: %w", err))
		act = d.HoneypotAction // keeps Validate from reporting it again
	}
	s.HoneypotAction = act
	r.validate(s)
	return s, errors.Join(r.errs...)
}

// seedModlog reads logging's group.
func seedModlog(get func(string) string) (modlog.Settings, error) {
	r := &envReader{get: get}
	d := modlog.DefaultSettings()
	fallback := r.id("LOG_CHANNEL_ID")
	s := modlog.Settings{
		LogMessages:      r.logChannel("LOG_CHANNEL_MESSAGES", fallback),
		LogMembers:       r.logChannel("LOG_CHANNEL_MEMBERS", fallback),
		LogMemberUpdates: r.logChannel("LOG_CHANNEL_MEMBER_UPDATES", fallback),

		IgnoredChannels: r.ids("LOG_IGNORED_CHANNEL_IDS"),
		CacheTTL:        r.duration("MESSAGE_CACHE_TTL", d.CacheTTL),
		LogTTL:          d.LogTTL,          // no variable: set on the dashboard or with the CLI
		MemberEventsTTL: d.MemberEventsTTL, // likewise

		AttachmentCopies:  d.AttachmentCopies, // likewise
		AttachmentMaxSize: d.AttachmentMaxSize,
		AttachmentBudget:  d.AttachmentBudget,
	}
	r.validate(s)
	return s, errors.Join(r.errs...)
}

// validate runs a settings group's own validation, keeping every error on its own.
func (r *envReader) validate(s core.Settings) {
	err := s.Validate()
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		r.errs = append(r.errs, joined.Unwrap()...)
	} else if err != nil {
		r.errs = append(r.errs, err)
	}
}
