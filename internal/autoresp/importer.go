package autoresp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The import's writes (docs/autoresp.md#import): the file's rules in one write, under the checks
// and caps of a save.

// importOptions change what importRules does.
type importOptions struct {
	dryRun  bool // write nothing: the report says what would happen
	replace bool // a stored rule that differs gets the file's fields
}

// errDryRun rolls a dry run's transaction back.
var errDryRun = errors.New("dry run")

// importRules writes rules as by in one write, rolled back for a dry run, and reports each: a
// free name is created; a rule of that name (without case) is left alone when equal, else a
// conflict, or replaced with o.replace. So a second run of the same file writes nothing.
func (m *Module) importRules(ctx context.Context, by snowflake.ID, rules []imported, o importOptions) (ImportReport, error) {
	var rep ImportReport
	err := m.write(ctx, func(q db.DBTX) error {
		rows, err := allRules(ctx, q, m.guild)
		if err != nil {
			return err
		}
		im := newImporter(q, m.guild, by, o, rows)
		if err := im.all(ctx, rules); err != nil {
			return err
		}
		rep = im.rep
		if o.dryRun {
			return errDryRun
		}
		return nil
	})
	if errors.Is(err, errDryRun) {
		return rep, nil
	}
	if err != nil {
		return ImportReport{}, err
	}
	m.log.InfoContext(ctx, "auto responses imported", slog.Int("created", rep.Created), slog.Int("replaced", rep.Replaced),
		slog.Uint64("by", uint64(by)))
	return rep, nil
}

// importer is one import's state: the stored rules as they are now, and the report.
type importer struct {
	q     db.DBTX
	guild snowflake.ID
	by    snowflake.ID
	o     importOptions
	rules map[string]importRow // by nameKey
	total int                  // the enabled rules' instructions
	rep   ImportReport
}

// importRow is a stored rule and the instructions it adds to the total.
type importRow struct {
	id    int64
	f     fields
	insts int
}

func newImporter(q db.DBTX, guild, by snowflake.ID, o importOptions, rows []stored) *importer {
	im := &importer{
		q: q, guild: guild, by: by, o: o, rules: make(map[string]importRow, len(rows)),
		rep: ImportReport{DryRun: o.dryRun, Lines: []ImportLine{}, Warnings: []string{}},
	}
	for i := range rows {
		r := &rows[i]
		row := importRow{id: r.ID, f: r.fields, insts: activeInsts(&r.fields)}
		im.rules[nameKey(r.Name)] = row
		im.total += row.insts
	}
	return im
}

// activeInsts are the instructions f adds to the enabled rules' total: one that is off or doesn't
// compile doesn't run.
func activeInsts(f *fields) int {
	if !f.Enabled {
		return 0
	}
	m, _ := compile(f.MatchType, f.Pattern, f.IgnoreCase)
	return m.insts
}

// all imports rules in order until ctx ends.
func (im *importer) all(ctx context.Context, rules []imported) error {
	for i := range rules {
		if err := ctx.Err(); err != nil { // a rule left alone asks the database nothing
			return fmt.Errorf("import auto responses: %w", err)
		}
		if err := im.rule(ctx, &rules[i]); err != nil {
			return err
		}
	}
	return nil
}

// rule imports r and adds its line to the report.
func (im *importer) rule(ctx context.Context, r *imported) error {
	line := ImportLine{Name: r.rule.Name, Translated: nonNil(r.translated), Off: nonNil(r.off)}
	f, bad := clean(&r.rule, im.guild)
	switch {
	case len(r.skip) > 0:
		line.Action, line.Detail = ActionSkipped, strings.Join(r.skip, "; ")
	case len(bad) > 0:
		line.Action, line.Detail = ActionSkipped, english(bad)
	default:
		var err error
		if line.Action, line.Detail, err = im.store(ctx, &f); err != nil {
			return err
		}
	}
	im.rep.add(line)
	return nil
}

// store creates, leaves or replaces the rule named f.Name, and says which and why.
func (im *importer) store(ctx context.Context, f *fields) (Action, string, error) {
	key := nameKey(f.Name)
	action := ActionCreated
	cur, exists := im.rules[key]
	if exists {
		action = ActionReplaced
	}
	diff := differing(&cur.f, f)
	switch {
	case exists && len(diff) == 0:
		return ActionUnchanged, "", nil
	case exists && !im.o.replace:
		return ActionConflict, "differs: " + strings.Join(diff, ", "), nil
	case !exists && len(im.rules) >= MaxRules:
		return ActionSkipped, msgRulesFull(MaxRules).English(), nil
	}
	insts := activeInsts(f)
	total := im.total - cur.insts + insts
	if bad, ok := errors.AsType[webapi.Refusals](tooComplex(insts, total)); ok {
		return ActionSkipped, english(bad), nil
	}
	id, err := im.save(ctx, cur.id, f)
	if err != nil {
		return "", "", taken(err, f.Name)
	}
	im.rules[key], im.total = importRow{id: id, f: *f, insts: insts}, total
	return action, "", nil
}

// save writes f over rule id, or as a new one for id 0, and returns its ID.
func (im *importer) save(ctx context.Context, id int64, f *fields) (int64, error) {
	if id == 0 {
		return insertRule(ctx, im.q, im.guild, f, im.by)
	}
	ok, err := updateRule(ctx, im.q, im.guild, id, f, im.by)
	if err == nil && !ok {
		err = errGone
	}
	return id, err
}

// differing names the fields b changes of a, but for the name's case: the name is what they were
// matched by.
func differing(a, b *fields) []string {
	var out []string
	for _, d := range []struct {
		name string
		same bool
	}{
		{"match type", a.MatchType == b.MatchType},
		{"pattern", a.Pattern == b.Pattern},
		{"ignore case", a.IgnoreCase == b.IgnoreCase},
		{"response", a.Response == b.Response && a.TagID == b.TagID},
		{"only in", slices.Equal(a.OnlyIn, b.OnlyIn)},
		{"not in", slices.Equal(a.NotIn, b.NotIn)},
		{"not for roles", slices.Equal(a.NotForRoles, b.NotForRoles)},
		{"send as reply", a.Reply == b.Reply},
		{"delete message", a.DeleteMessage == b.DeleteMessage},
		{"cooldown", a.Cooldown == b.Cooldown},
		{"enabled", a.Enabled == b.Enabled},
		{"read images", a.ReadImages == b.ReadImages},
		{"read logs", a.ReadLogs == b.ReadLogs},
		{"show extension", a.ShowExtension == b.ShowExtension},
	} {
		if !d.same {
			out = append(out, d.name)
		}
	}
	return out
}

// add adds line to the report and its counts.
func (r *ImportReport) add(line ImportLine) {
	r.Lines = append(r.Lines, line)
	switch line.Action {
	case ActionCreated:
		r.Created++
	case ActionReplaced:
		r.Replaced++
	case ActionUnchanged:
		r.Unchanged++
	case ActionConflict:
		r.Conflicts++
	case ActionSkipped:
		r.Skipped++
	}
	if len(line.Off) > 0 && (line.Action == ActionCreated || line.Action == ActionReplaced) {
		r.Off++
	}
}

// english is every one of r in English, for a report line.
func english(r webapi.Refusals) string {
	out := make([]string, len(r))
	for i := range r {
		out[i] = r[i].Msg.English()
	}
	return strings.Join(out, " ")
}

// nonNil is s, or an empty list for nil (the wire's lists are never null).
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
