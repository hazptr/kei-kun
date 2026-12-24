package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/antispam"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/emoji"
	"github.com/hazptr/kei-kun/internal/extannounce"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extlookup"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/levels"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/modlog"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/tags"
)

// botSettings are the settings groups as the modules take them.
type botSettings struct {
	shared      group[core.Shared]
	access      group[access.Settings]
	modules     group[settings.Modules]
	antispam    group[antispam.Settings]
	modlog      group[modlog.Settings]
	extensions  group[extindex.Settings]
	extannounce group[extannounce.Settings]
	extlookup   group[extlookup.Settings]
	github      group[github.Settings]
	filing      group[filing.Settings]
	tags        group[tags.Settings]
	levels      group[levels.Settings]
	mod         group[mod.Settings]
	emoji       group[emoji.Settings]
	// groups are the registered groups, in order, for the dashboard's settings section.
	groups []*settings.Group
	// registry holds them, for the settings history.
	registry *settings.Registry
	// modes are the feature modules' modes, the modules group read key by key at start
	// (settings.ModesOf: a value that doesn't read is Off), modeProblems what didn't read, and
	// modulesGroup the group, which the Features page and the start's post read (nil in tests that
	// build settings by hand).
	modes        map[string]core.Mode
	modeProblems []core.FieldError
	modulesGroup *settings.Group
}

// mode is name's mode: Off for a module the modules group doesn't list.
func (s botSettings) mode(name string) core.Mode {
	if m, ok := s.modes[name]; ok {
		return m
	}
	return core.ModeOff
}

// group is one settings group: its live value, or the problems of its stored document that
// keep the modules using it down until it is fixed and the bot restarted.
type group[T core.Settings] struct {
	src core.Source[T] // nil when the stored document is invalid
	// problems name their fields group.key ("shared.staff_roles"), or the group alone for a
	// problem with the whole group: keys repeat across groups, and a module may use two.
	problems []core.FieldError
}

// settingsGroup is one entry of the settings list, its type erased.
type settingsGroup interface {
	name() string
	// checkSeed runs the group's seed on get's variables without storing anything.
	checkSeed(get func(string) string) error
	// register registers the group, seeded from get's variables, into its botSettings field.
	register(ctx context.Context, reg *settings.Registry, get func(string) string, log *slog.Logger) error
	// describe adds the group to reg without touching the database: the CLI's way in.
	describe(reg *settings.Registry) error
	// messageIDs are the IDs of the group's text (settings.MessageIDs).
	messageIDs() []core.MsgID
}

// settingsList is every settings group the bot has, in registration order, with its seed (nil
// for a group added after ADR 0004: the defaults) and the field of s it fills. A new module's
// group is one line here and a field in botSettings; the CLI (settingscli.go) describes the same
// list, so it needs nothing more. locales are the shipped locales, shared.locale's choices
// (localeChoices); guild is the bound server (the access group's @everyone).
func settingsList(s *botSettings, locales []settings.LiteralChoice, guild snowflake.ID) []settingsGroup {
	return []settingsGroup{
		&entry[core.Shared]{spec: settings.SharedSpec(locales), seed: seedShared, dst: &s.shared},
		&entry[access.Settings]{spec: access.SettingsSpec(guild), seed: seedAccess(guild), dst: &s.access},
		&entry[settings.Modules]{spec: settings.ModulesSpec(features()), dst: &s.modules},
		&entry[antispam.Settings]{spec: antispam.SettingsSpec(), seed: seedAntispam, dst: &s.antispam},
		&entry[modlog.Settings]{spec: modlog.SettingsSpec(), seed: seedModlog, dst: &s.modlog},
		&entry[extindex.Settings]{spec: extindex.SettingsSpec(), dst: &s.extensions},
		&entry[extannounce.Settings]{spec: extannounce.SettingsSpec(), dst: &s.extannounce},
		&entry[extlookup.Settings]{spec: extlookup.SettingsSpec(), dst: &s.extlookup},
		&entry[github.Settings]{spec: github.SettingsSpec(), dst: &s.github},
		&entry[filing.Settings]{spec: filing.SettingsSpec(), dst: &s.filing},
		&entry[tags.Settings]{spec: tags.SettingsSpec(), dst: &s.tags},
		&entry[levels.Settings]{spec: levels.SettingsSpec(), dst: &s.levels},
		&entry[mod.Settings]{spec: mod.SettingsSpec(), dst: &s.mod},
		&entry[emoji.Settings]{spec: emoji.SettingsSpec(), dst: &s.emoji},
	}
}

// localeChoices are c's shipped locales as shared.locale's choices: each tag with the
// language's own name (ADR 0007 §2).
func localeChoices(c *i18n.Catalog) []settings.LiteralChoice {
	ls := c.Locales()
	out := make([]settings.LiteralChoice, len(ls))
	for i, l := range ls {
		out[i] = settings.LiteralChoice{Value: l.Tag.String(), Label: l.Name}
	}
	return out
}

// entry is a settingsGroup of type T.
type entry[T core.Settings] struct {
	spec settings.Spec[T]
	seed func(get func(string) string) (T, error) // nil: the defaults
	dst  *group[T]
}

func (e *entry[T]) name() string { return e.spec.Name }

func (e *entry[T]) messageIDs() []core.MsgID { return settings.MessageIDs(e.spec) }

func (e *entry[T]) describe(reg *settings.Registry) error {
	if _, err := settings.Describe(reg, e.spec); err != nil {
		return fmt.Errorf("describe settings group %s: %w", e.spec.Name, err)
	}
	return nil
}

func (e *entry[T]) checkSeed(get func(string) string) error {
	if e.seed == nil {
		return nil
	}
	_, err := e.seed(get)
	return err
}

// loadSettings registers every settings group of settingsList, seeding a group that has no row
// yet from its variables (seed.go). Seeds are checked first: if one fails for a group with no
// row, every such failure is returned and nothing is stored. (Register checks a seed against
// the decoder too, which refuses nothing the seeds can produce: they bound IDs, set no free
// text, and seed shared.locale as English, which is always shipped.) Other errors are the
// database's. A stored group that is invalid is no error; its group carries the problems
// instead. A stored shared.locale no longer shipped isn't a problem: it reads as English.
func loadSettings(ctx context.Context, reg *settings.Registry, locales []settings.LiteralChoice,
	get func(string) string, log *slog.Logger,
) (botSettings, error) {
	var s botSettings
	list := settingsList(&s, locales, reg.Guild())
	var errs []error
	for _, g := range list {
		seedErr := g.checkSeed(get)
		if seedErr == nil {
			continue
		}
		stored, err := reg.Stored(ctx, g.name())
		if err != nil {
			return botSettings{}, fmt.Errorf("settings group %s: %w", g.name(), err)
		}
		if !stored {
			errs = append(errs, fmt.Errorf("seed settings group %s: %w", g.name(), seedErr))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return botSettings{}, err
	}
	for _, g := range list {
		if err := g.register(ctx, reg, get, log); err != nil {
			return botSettings{}, err
		}
	}
	s.groups, s.registry = reg.Groups(), reg
	g, ok := reg.Group(settings.ModulesGroup)
	if !ok {
		return botSettings{}, errors.New("settings group modules: not found after Register")
	}
	s.modulesGroup = g
	s.modes, s.modeProblems = settings.ModesOf(g.Fields(), g.Snapshot().Values)
	for _, p := range s.modeProblems {
		log.WarnContext(ctx, "settings: module mode not read, module off", slog.String("problem", p.Error()),
			slog.String("fix", "kei-kun settings set modules <module> off|on"))
	}
	return s, nil
}

// register registers the group and logs what the environment can no longer change: a variable
// set to something other than the stored value, or invalid variables of a group stored
// already. Both are ignored, not fatal. Then one record says what was loaded.
func (e *entry[T]) register(ctx context.Context, reg *settings.Registry, get func(string) string, log *slog.Logger,
) error {
	var fromEnv func() (T, error)
	if e.seed != nil {
		fromEnv = func() (T, error) { return e.seed(get) }
	}
	spec := e.spec
	live, rep, err := settings.Register(ctx, reg, spec, fromEnv)
	if err != nil {
		return fmt.Errorf("register settings: %w", err)
	}
	if rep.SeedErr != nil {
		log.WarnContext(ctx, "settings: invalid env ignored, group already stored",
			slog.String("group", spec.Name), slog.Any("err", rep.SeedErr), slog.String("fix", fix(spec, "<key>")))
	}
	for _, key := range rep.Differs {
		v := envVariable(get, spec.Name, key)
		if v == "" {
			continue // the seed's value was the default, not the environment's
		}
		log.WarnContext(ctx, "settings: env differs from stored value, ignored",
			slog.String("variable", v), slog.String("group", spec.Name), slog.String("key", key),
			slog.String("fix", fix(spec, key)))
	}
	g, ok := reg.Group(spec.Name)
	if !ok {
		return fmt.Errorf("settings group %s: not found after Register", spec.Name)
	}
	snap := g.Snapshot()
	attrs := []slog.Attr{
		slog.String("group", spec.Name), slog.Int64("version", snap.Version), slog.Bool("seeded", rep.Seeded),
	}
	if live == nil {
		if len(rep.Problems) == 0 {
			return fmt.Errorf("settings group %s: registered without a value or problems", spec.Name)
		}
		problems := qualify(spec.Name, rep.Problems)
		log.ErrorContext(ctx, "settings: stored group invalid, modules down",
			slog.String("group", spec.Name), slog.String("problems", joinProblems(problems)),
			slog.String("fix", fix(spec, "<key>")))
		*e.dst = group[T]{problems: problems}
		log.LogAttrs(ctx, slog.LevelInfo, "settings loaded", append(attrs, slog.Bool("valid", false))...)
		return nil
	}
	*e.dst = group[T]{src: live}
	log.LogAttrs(ctx, slog.LevelInfo, "settings loaded", append(attrs, slog.Bool("valid", true))...)
	return nil
}

// logChannels gives the channels the bot logs to, as set now: the mod log's and Logging's own,
// whatever Logging's mode. No feature may purge one or post a notice in it. Logging's are read key
// by key, so another setting that doesn't read leaves them known.
func (s botSettings) logChannels() func() []snowflake.ID {
	shared := orEmpty(s.shared.src)
	i := slices.IndexFunc(s.groups, func(g *settings.Group) bool { return g.Name() == modlog.Name })
	return func() []snowflake.ID {
		var out []snowflake.ID
		if id := shared.Current().Logs.Mod; id != 0 {
			out = append(out, id)
		}
		if i < 0 { // tests that build settings by hand
			return out
		}
		values := s.groups[i].Snapshot().Values
		for _, key := range []string{modlog.KeyLogMessages, modlog.KeyLogMembers, modlog.KeyLogMemberUpdates} {
			var id snowflake.ID
			if err := json.Unmarshal(values[key], &id); err == nil && id != 0 {
				out = append(out, id)
			}
		}
		return out
	}
}

// tagPrefix gives the prefixes that start a call in a message, as set now, read by itself: whatever Tags'
// mode, and also while another of its settings is invalid. Never saved, it is the default; false when
// the stored value doesn't read.
func (s botSettings) tagPrefix() func() (string, bool) {
	stored := s.storedValue("tags", tags.KeyPrefix)
	return func() (string, bool) {
		raw, ok := stored()
		if !ok {
			return tags.DefaultSettings().Prefix, true
		}
		var p *string
		if err := json.Unmarshal(raw, &p); err != nil || p == nil {
			return "", false
		}
		return *p, true
	}
}

// savedTimeoutNames gives the names of the saved timeouts, as set now, which no tag answers to
// (ADR 0034 §6): read item by item from the stored list, whatever Moderation's mode, so an invalid item
// or another invalid setting frees no name. None when the value is no list.
func (s botSettings) savedTimeoutNames() func() []string {
	stored := s.storedValue("mod", mod.KeySavedTimeouts)
	return func() []string {
		raw, _ := stored()
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil
		}
		names := make([]string, 0, len(items))
		for _, item := range items {
			var (
				fields map[string]json.RawMessage
				name   string
			)
			if json.Unmarshal(item, &fields) == nil && json.Unmarshal(fields[mod.FieldName], &name) == nil && name != "" {
				names = append(names, name)
			}
		}
		return names
	}
}

// storedValue reads one key of a group's stored value as it is now, valid or not; false when it was
// never saved, or without the group (tests that build settings by hand).
func (s botSettings) storedValue(group, key string) func() (json.RawMessage, bool) {
	i := slices.IndexFunc(s.groups, func(g *settings.Group) bool { return g.Name() == group })
	return func() (json.RawMessage, bool) {
		if i < 0 {
			return nil, false
		}
		raw, ok := s.groups[i].Snapshot().Values[key]
		return raw, ok
	}
}

// fix is the command that changes one of spec's settings now that the database holds them.
func fix[T core.Settings](spec settings.Spec[T], key string) string {
	return fmt.Sprintf("kei-kun settings set %s %s <value>", spec.Name, key)
}

// qualify names each problem's field by group and key, a group-level one by the group;
// references in the message stay keys of the group. The CLI and the logs show the problems as they
// are; health takes the group and the key apart again, to render the setting's label and link it
// (settings.HealthProblems).
func qualify(group string, problems []core.FieldError) []core.FieldError {
	out := make([]core.FieldError, len(problems))
	for i, p := range problems {
		key := group + "." + p.Field()
		if p.Field() == "" {
			key = group
		}
		out[i] = p.WithField(key)
	}
	return out
}

func joinProblems(problems []core.FieldError) string {
	msgs := make([]string, len(problems))
	for i, p := range problems {
		msgs[i] = p.Error()
	}
	return strings.Join(msgs, "; ")
}
