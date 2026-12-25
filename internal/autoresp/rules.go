package autoresp

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
)

// Changes to rules: the checks of a rule's fields, and each change in one write (Module.write).

// maxCooldown is the longest cooldown.
const maxCooldown = 24 * time.Hour

// defaultCooldown is a new rule's cooldown, as the table's default and the dashboard's form have it.
const defaultCooldown = "10s"

// The fields a refusal names, as RuleInput and Test have them on the wire.
const (
	fieldName      = "name"
	fieldNotFor    = "notForRoles"
	fieldMatchType = "matchType"
	fieldPattern   = "pattern"
	fieldResponse  = "response"
	fieldTag       = "tagId"
	fieldOnlyIn    = "onlyIn"
	fieldNotIn     = "notIn"
	fieldImagesIn  = "imagesIn"
	fieldCooldown  = "cooldown"
	fieldDelete    = "deleteMessage"
	fieldMessage   = "message"
)

// refusal is why a rule can't be saved: the field ("" for the whole) and the reason.
type refusal struct {
	field string
	msg   core.Msg
}

// refusals is the error of a change with at least one refusal.
type refusals []refusal

func (r refusals) Error() string { return "auto response refused: " + r[0].msg.English() }

// add appends msg for field, if it is one.
func (r *refusals) add(field string, msg core.Msg) {
	if refused(msg) {
		*r = append(*r, refusal{field: field, msg: msg})
	}
}

// The other refusals of a change.
var (
	errGone  = errors.New("auto response gone")
	errStale = errors.New("auto response changed since the editor opened")
)

// clean is in as saved on the server guild, with every refusal of its fields.
func clean(in *RuleInput, guild snowflake.ID) (fields, refusals) {
	f := fields{
		Name: norm.NFC.String(strings.TrimSpace(plain(in.Name))), MatchType: in.MatchType, Pattern: plain(in.Pattern),
		IgnoreCase: in.IgnoreCase, Reply: in.Reply, DeleteMessage: in.DeleteMessage,
		Enabled: in.Enabled, ShowExtension: in.ShowExtension,
	}
	_, bad := cleanPattern(f.MatchType, f.Pattern, f.IgnoreCase)
	if len(in.ImagesIn) > 0 && len(bad) == 0 {
		_, bad = cleanImagePattern(f.MatchType, f.Pattern)
	}
	switch {
	case f.Name == "":
		bad.add(fieldName, msgNameEmpty())
	case utf8.RuneCountInString(f.Name) > MaxName:
		bad.add(fieldName, msgNameLong(MaxName))
	case strings.ContainsFunc(f.Name, unicode.IsControl):
		bad.add(fieldName, msgNameChars())
	}
	a, answerBad := cleanAnswer(in.Response, in.TagID)
	f.Response, f.TagID = a.text, a.tag
	bad = append(bad, answerBad...)
	var msg core.Msg
	f.OnlyIn, msg = cleanChannels(in.OnlyIn)
	bad.add(fieldOnlyIn, msg)
	f.NotIn, msg = cleanChannels(in.NotIn)
	bad.add(fieldNotIn, msg)
	f.ImagesIn, msg = cleanChannels(in.ImagesIn)
	bad.add(fieldImagesIn, msg)
	f.NotForRoles, msg = cleanRoles(in.NotForRoles, guild)
	bad.add(fieldNotFor, msg)
	d, err := duration.Parse(strings.TrimSpace(in.Cooldown))
	if err != nil || d < 0 || d > maxCooldown || d%time.Second != 0 {
		bad.add(fieldCooldown, msgCooldownInvalid(maxCooldown))
	}
	f.Cooldown = d
	return f, bad
}

// cleanPattern compiles pattern (plain) once its length passes; the refusal names the match type
// or the pattern.
func cleanPattern(kind Match, pattern string, ignoreCase bool) (matcher, refusals) {
	var bad refusals
	if utf8.RuneCountInString(pattern) > MaxPattern {
		bad.add(fieldPattern, msgPatternLong(MaxPattern))
		return matcher{}, bad
	}
	m, msg := compile(kind, pattern, ignoreCase)
	field := fieldPattern
	if !slices.Contains(matchOrder(), kind) {
		field = fieldMatchType
	}
	bad.add(field, msg)
	return m, bad
}

// cleanImagePattern is the image matcher of a pattern that passed cleanPattern; the refusal names the
// match type or the pattern, never the channels: those can't be added to while the reader is off.
func cleanImagePattern(kind Match, pattern string) (imageMatcher, refusals) {
	var bad refusals
	m, msg := compileImage(kind, pattern)
	field := fieldPattern
	if kind == MatchExact || kind == MatchStartsWith {
		field = fieldMatchType
	}
	bad.add(field, msg)
	return m, bad
}

// plain is s as Postgres takes it: invalid UTF-8 replaced, NUL removed.
func plain(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "")
}

// cleanResponse is a response as saved: plain, trailing white space trimmed.
func cleanResponse(s string) string { return strings.TrimRightFunc(plain(s), unicode.IsSpace) }

// responseLong refuses a response over MaxResponse.
func responseLong(s string) core.Msg {
	if discordfmt.Units(s) > MaxResponse {
		return msgResponseLong(MaxResponse)
	}
	return core.Msg{}
}

// cleanChannels is ids sorted, each once; or the refusal: an ID that is no channel (0), or more
// than MaxChannels.
func cleanChannels(ids []snowflake.ID) ([]snowflake.ID, core.Msg) {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	switch {
	case len(ids) > MaxChannels:
		return nil, msgChannelsFull(MaxChannels)
	case slices.Contains(ids, 0):
		return nil, msgChannelsInvalid()
	}
	return ids, core.Msg{}
}

// cleanRoles is ids sorted, each once; or the refusal: an ID that is no role (0), the server's
// @everyone (a rule for nobody is one switched off), or more than MaxRoles.
func cleanRoles(ids []snowflake.ID, guild snowflake.ID) ([]snowflake.ID, core.Msg) {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	switch {
	case len(ids) > MaxRoles:
		return nil, msgRolesFull(MaxRoles)
	case slices.Contains(ids, 0):
		return nil, msgRolesInvalid()
	case slices.Contains(ids, guild):
		return nil, msgRolesEveryone()
	}
	return ids, core.Msg{}
}

// create saves a new rule made by by and returns its ID; refusals when its fields or a cap refuse
// it.
func (m *Module) create(ctx context.Context, by snowflake.ID, in *RuleInput) (int64, error) {
	f, bad := clean(in, m.guild)
	if len(bad) > 0 {
		return 0, bad
	}
	var id int64
	err := m.write(ctx, func(q db.DBTX) error {
		rows, err := allRules(ctx, q, m.guild)
		if err != nil {
			return err
		}
		if len(rows) >= MaxRules {
			return refusals{{msg: msgRulesFull(MaxRules)}}
		}
		if refusal := checkTotal(rows, 0, &f); refusal != nil {
			return refusal
		}
		id, err = insertRule(ctx, q, m.guild, &f, by)
		return taken(err, f.Name)
	})
	if err != nil {
		return 0, err
	}
	m.logChange(ctx, "create", id, f.Name, by)
	return id, nil
}

// edit replaces rule id's fields with in's, changed by by, if the rule is still as of base.
func (m *Module) edit(ctx context.Context, by snowflake.ID, id int64, in *RuleInput, base time.Time) error {
	f, bad := clean(in, m.guild)
	if len(bad) > 0 {
		return bad
	}
	return m.change(ctx, "edit", by, id, base, func(cur *fields) { *cur = f })
}

// setEnabled switches rule id on or off, changed by by, if the rule is still as of base.
func (m *Module) setEnabled(ctx context.Context, by snowflake.ID, id int64, on bool, base time.Time) error {
	what := "disable"
	if on {
		what = "enable"
	}
	return m.change(ctx, what, by, id, base, func(cur *fields) { cur.Enabled = on })
}

// change applies fn to rule id's fields and saves them: errGone without the rule, errStale when it
// changed since base, refusals when the enabled rules would be too complex together, the pattern
// of a rule being enabled no longer compiles or the name is taken.
func (m *Module) change(ctx context.Context, what string, by snowflake.ID, id int64, base time.Time, fn func(cur *fields)) error {
	var name string
	err := m.write(ctx, func(q db.DBTX) error {
		rows, err := allRules(ctx, q, m.guild)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(rows, func(r stored) bool { return r.ID == id })
		if i < 0 {
			return errGone
		}
		// Postgres keeps microseconds.
		if rows[i].UpdatedAt.UnixMicro() != base.UnixMicro() {
			return errStale
		}
		f := rows[i].fields
		fn(&f)
		name = f.Name
		if refusal := checkTotal(rows, id, &f); refusal != nil {
			return refusal
		}
		ok, err := updateRule(ctx, q, m.guild, id, &f, by)
		if err == nil && !ok {
			return errGone
		}
		return taken(err, f.Name)
	})
	if err != nil {
		return err
	}
	m.logChange(ctx, what, id, name, by)
	return nil
}

// remove deletes rule id and returns its name; errGone without the rule.
func (m *Module) remove(ctx context.Context, by snowflake.ID, id int64) (string, error) {
	var name string
	err := m.write(ctx, func(q db.DBTX) error {
		r, ok, err := getRule(ctx, q, m.guild, id)
		if err != nil {
			return err
		}
		if !ok {
			return errGone
		}
		name = r.Name
		if ok, err = deleteRule(ctx, q, m.guild, id); err == nil && !ok {
			return errGone
		}
		return err
	})
	if err != nil {
		return "", err
	}
	m.logChange(ctx, "delete", id, name, by)
	return name, nil
}

// taken is err, or the refusal of name when err says another rule has it.
func taken(err error, name string) error {
	if errors.Is(err, errNameTaken) {
		return refusals{{field: fieldName, msg: msgNameTaken(core.Quoted(name))}}
	}
	return err
}

// checkTotal refuses f, saved as rule id among rows (0: a new one), when it is enabled and the
// enabled rules' regexes would be over maxTotalInsts together, or it doesn't compile. One that
// adds no instructions is never refused for the others'.
func checkTotal(rows []stored, id int64, f *fields) error {
	if !f.Enabled {
		return nil
	}
	m, bad := cleanPattern(f.MatchType, f.Pattern, f.IgnoreCase)
	if len(bad) > 0 {
		return bad
	}
	total := m.insts
	for i := range rows {
		r := &rows[i]
		if r.ID == id || !r.Enabled || r.MatchType != MatchRegex {
			continue
		}
		other, _ := compile(r.MatchType, r.Pattern, r.IgnoreCase) // one that doesn't compile doesn't run
		total += other.insts
	}
	return tooComplex(m.insts, total)
}

// tooComplex refuses an enabled rule of insts instructions that takes the enabled rules to total,
// over maxTotalInsts.
func tooComplex(insts, total int) error {
	if insts > 0 && total > maxTotalInsts {
		return refusals{{field: fieldPattern, msg: msgRulesComplex(total, maxTotalInsts)}}
	}
	return nil
}

func (m *Module) logChange(ctx context.Context, what string, id int64, name string, by snowflake.ID) {
	m.log.InfoContext(ctx, "auto response changed", slog.String("change", what), slog.Int64("rule", id),
		slog.String("name", name), slog.Uint64("by", uint64(by)))
}
