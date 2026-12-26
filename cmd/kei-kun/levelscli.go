package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/levels"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/locales"
)

// levelsUsage is `kei-kun levels`' usage.
const levelsUsage = "usage: kei-kun levels resync [--member USER_ID]\n" +
	"       kei-kun levels import-amari [--dry-run] [--replace] [--allow-incomplete] [--map levels|raw] [--by USER_ID] FILE"

// levelsCommand runs `kei-kun levels resync` and `kei-kun levels import-amari` against the server
// bound in the database get's environment names. It never migrates.
func levelsCommand(ctx context.Context, args []string, get func(string) string, out, errOut io.Writer) int {
	usage := func(err error) int {
		_, _ = fmt.Fprintf(errOut, "kei-kun levels: %v\n%s\n", err, levelsUsage) // the exit status is the result
		return exitUsage
	}
	if len(args) > 0 && args[0] == "import-amari" {
		ia, err := parseImportAmariArgs(args[1:])
		if err != nil {
			return usage(err)
		}
		return importAmariCommand(ctx, ia, get, out, errOut)
	}
	member, err := parseResyncArgs(args)
	if err != nil {
		return usage(err)
	}
	n, err := resync(ctx, get, member)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun levels: %v\n", err) // the exit status is the result
		return exitFailed
	}
	_, _ = fmt.Fprintf(out, "levels resync: %d members queued\n", n) // the exit status is the result
	return exitOK
}

// parseResyncArgs parses the arguments after "levels" for resync: the member, 0 for all. Any
// error is a usage error.
func parseResyncArgs(args []string) (snowflake.ID, error) {
	if len(args) == 0 {
		return 0, errors.New("want the subcommand resync or import-amari")
	}
	if args[0] != "resync" {
		return 0, fmt.Errorf("unknown subcommand %q", args[0])
	}
	fs := flag.NewFlagSet("kei-kun levels resync", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	member := fs.String("member", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		return 0, err //nolint:wrapcheck // flag's message is the usage error
	}
	if fs.NArg() != 0 {
		return 0, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *member == "" {
		return 0, nil
	}
	return parseUserID("--member", *member)
}

// parseUserID parses a user ID given as the value of the flag name.
func parseUserID(name, v string) (snowflake.ID, error) {
	id, err := snowflake.Parse(v)
	if err != nil || id == 0 {
		return 0, fmt.Errorf("%s %q is not a user ID", name, v)
	}
	return id, nil
}

// errRewardRolesOff refuses a resync whose syncs the running bot would delete.
var errRewardRolesOff = errors.New("levels.reward_roles is off, nothing queued")

// resync connects (one attempt), reads the bound server and queues the syncs there, unless its
// stored settings would have them deleted (errRewardRolesOff).
func resync(ctx context.Context, get func(string) string, member snowflake.ID) (int64, error) {
	cfg, err := LoadCLIConfig(get)
	if err != nil {
		return 0, fmt.Errorf("config: %w", err)
	}
	pool, err := db.Connect(ctx, cfg.DatabaseURL, cliConnectTimeout)
	if err != nil {
		return 0, err
	}
	defer pool.Close()
	guild, err := cliBoundServer(ctx, pool)
	if err != nil {
		return 0, err
	}
	runs, err := syncsRun(ctx, pool, guild)
	if err != nil {
		return 0, err
	}
	if !runs {
		return 0, errRewardRolesOff
	}
	return levels.Resync(ctx, pool, guild, member) //nolint:wrapcheck // Resync names the step
}

// syncsRun reports whether guild's stored settings let role syncs run: levels.reward_roles on, or
// the module in Shadow, which logs them whatever it says. It reads what the database holds, which a
// bot running since before a CLI change doesn't use yet.
func syncsRun(ctx context.Context, pool *pgxpool.Pool, guild snowflake.ID) (bool, error) {
	catalog, err := i18n.Load(locales.FS)
	if err != nil {
		return false, fmt.Errorf("load message catalogs: %w", err)
	}
	reg := settings.NewRegistry(pool, guild, catalog.English, slog.New(slog.DiscardHandler))
	mods, err := settings.Describe(reg, settings.ModulesSpec(features()))
	if err != nil {
		return false, fmt.Errorf("describe module settings: %w", err)
	}
	doc, err := mods.Load(ctx)
	if err != nil {
		return false, fmt.Errorf("read module settings: %w", err)
	}
	if modes, _ := settings.ModesOf(mods.Fields(), doc.Values); modes["levels"] == core.ModeShadow {
		return true, nil
	}
	s, problems, err := settings.Read(ctx, reg, levels.SettingsSpec())
	if err != nil {
		return false, fmt.Errorf("read levels settings: %w", err)
	}
	if len(problems) > 0 {
		return false, fmt.Errorf("levels settings: %w", problems[0])
	}
	return s.RewardRoles, nil
}

// importAmariArgs are `kei-kun levels import-amari`'s arguments.
type importAmariArgs struct {
	opts levels.ImportOptions
	file string
}

// parseImportAmariArgs parses the arguments after "import-amari"; any error is a usage error.
func parseImportAmariArgs(args []string) (importAmariArgs, error) {
	fs := flag.NewFlagSet("kei-kun levels import-amari", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dryRun := fs.Bool("dry-run", false, "")
	replace := fs.Bool("replace", false, "")
	incomplete := fs.Bool("allow-incomplete", false, "")
	mapping := fs.String("map", levels.MapLevels, "")
	by := fs.String("by", "", "")
	if err := fs.Parse(args); err != nil {
		return importAmariArgs{}, err //nolint:wrapcheck // flag's message is the usage error
	}
	if fs.NArg() != 1 {
		return importAmariArgs{}, errors.New("want one file")
	}
	if *mapping != levels.MapLevels && *mapping != levels.MapRaw {
		return importAmariArgs{}, fmt.Errorf("--map %q is not levels or raw", *mapping)
	}
	ia := importAmariArgs{file: fs.Arg(0), opts: levels.ImportOptions{
		DryRun: *dryRun, Replace: *replace, AllowIncomplete: *incomplete, Map: *mapping,
	}}
	byGiven := false // an empty --by is refused, not ignored
	fs.Visit(func(f *flag.Flag) { byGiven = byGiven || f.Name == "by" })
	if byGiven {
		id, err := parseUserID("--by", *by)
		if err != nil {
			return importAmariArgs{}, err
		}
		ia.opts.Actor = id
	}
	return ia, nil
}

// importAmariCommand reads the export, imports it (docs/levels.md#importing-from-amari) and
// prints the report. A dry run exits 0 whatever it would refuse; a refused write exits 1.
func importAmariCommand(ctx context.Context, ia importAmariArgs, get func(string) string, out, errOut io.Writer) int {
	fail := func(err error) int {
		_, _ = fmt.Fprintf(errOut, "kei-kun levels: %v\n", err) // the exit status is the result
		return exitFailed
	}
	f, err := readAmariFile(ia.file)
	if err != nil {
		return fail(err)
	}
	rep, err := importAmari(ctx, get, &f, ia.opts)
	if err != nil {
		return fail(err)
	}
	printImportReport(out, &rep)
	if !rep.DryRun && !rep.Written {
		return exitFailed
	}
	return exitOK
}

// readAmariFile reads the export at path, refusing one over levels.MaxImportFile.
func readAmariFile(path string) (levels.AmariFile, error) {
	fh, err := os.Open(path) //nolint:gosec // the operator names the file to import
	if err != nil {
		return levels.AmariFile{}, fmt.Errorf("open: %w", err)
	}
	defer func() { _ = fh.Close() }() // read only: a close error changes nothing
	st, err := fh.Stat()
	switch {
	case err != nil:
		return levels.AmariFile{}, fmt.Errorf("stat %s: %w", path, err)
	case st.Size() > levels.MaxImportFile:
		return levels.AmariFile{}, errors.New("file over 20 MiB")
	}
	f, err := levels.ReadAmari(io.LimitReader(fh, levels.MaxImportFile))
	if err != nil {
		return levels.AmariFile{}, fmt.Errorf("read %s: %w", path, err)
	}
	return f, nil
}

// importAmari connects (one attempt), reads the bound server and imports f there.
func importAmari(ctx context.Context, get func(string) string, f *levels.AmariFile, o levels.ImportOptions) (levels.ImportReport, error) {
	cfg, err := LoadCLIConfig(get)
	if err != nil {
		return levels.ImportReport{}, fmt.Errorf("config: %w", err)
	}
	pool, err := db.Connect(ctx, cfg.DatabaseURL, cliConnectTimeout)
	if err != nil {
		return levels.ImportReport{}, err
	}
	defer pool.Close()
	guild, err := cliBoundServer(ctx, pool)
	if err != nil {
		return levels.ImportReport{}, err
	}
	return levels.ImportAmari(ctx, pool, guild, f, o) //nolint:wrapcheck // ImportAmari names the step
}

// printImportReport writes the report: the file, the checks, the counts, the levels, the top,
// the rewards, then the outcome.
func printImportReport(out io.Writer, rep *levels.ImportReport) {
	var b strings.Builder
	fl, pg := rep.File, rep.File.Pages
	fmt.Fprintf(&b, "file: server %s (%s), taken %s, %d members\n", fl.Guild, fl.Name, fl.TakenAt, rep.Rows)
	if fl.Guild != fl.Bound {
		fmt.Fprintf(&b, "server: file is %s, bound is %s\n", fl.Guild, fl.Bound)
	}
	if pg.Recorded {
		fmt.Fprintf(&b, "export: %d of %d pages read, %d failed, %d order violations, %d of %d members held\n",
			pg.Read, pg.Available, pg.Failed, pg.OrderViolations, pg.Members, pg.Total)
	} else {
		b.WriteString("export: no paging record (total_count, pages_read, pages_available)\n")
	}
	fmt.Fprintf(&b, "curve: %d mismatches\n", rep.MismatchCount)
	for _, m := range rep.Mismatches {
		fmt.Fprintf(&b, "  %s %s: level %d at %d exp, curve level %d\n", m.User, m.Name, m.Level, m.Exp, m.Curve)
	}
	if rep.MismatchCount > len(rep.Mismatches) {
		fmt.Fprintf(&b, "  …and %d more\n", rep.MismatchCount-len(rep.Mismatches))
	}
	fmt.Fprintf(&b, "earlier imports: %d changes\n", rep.Imported)
	fmt.Fprintf(&b, "map: %s\nmembers: %d to insert, %d to change, %d unchanged\n", rep.Map, rep.Insert, rep.Change, rep.Unchanged)
	b.WriteString("levels (amari / mapped / now):\n")
	for _, l := range rep.Levels {
		fmt.Fprintf(&b, "  %4d: %d / %d / %d\n", l.Level, l.Amari, l.Mapped, l.Current)
	}
	b.WriteString("top:\n")
	for i, t := range rep.Top {
		fmt.Fprintf(&b, "  %2d. %s %s: amari level %d, %d exp; xp %d -> %d, level %d\n",
			i+1, t.User, t.Name, t.AmariLevel, t.Exp, t.OldXP, t.NewXP, t.Level)
	}
	b.WriteString("rewards (amari / here, 0 none):\n")
	for _, r := range rep.Rewards {
		fmt.Fprintf(&b, "  %s %s: %d / %d\n", r.Role, r.Name, r.Amari, r.Ours)
	}
	for _, w := range rep.Warnings {
		fmt.Fprintf(&b, "warning: %s\n", w)
	}
	b.WriteString("levels import-amari: ")
	switch {
	case rep.Written:
		fmt.Fprintf(&b, "%d inserted, %d changed\n", rep.Insert, rep.Change)
	case len(rep.Refusals) > 0 && rep.DryRun:
		fmt.Fprintf(&b, "dry run, nothing written; would refuse: %s\n", problems(rep.Refusals))
	case len(rep.Refusals) > 0:
		fmt.Fprintf(&b, "refused: %s; nothing written\n", problems(rep.Refusals))
	default:
		b.WriteString("dry run, nothing written\n")
	}
	_, _ = io.WriteString(out, b.String()) // the exit status is the result
}

// problems joins ps with commas.
func problems(ps []levels.ImportProblem) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = string(p)
	}
	return strings.Join(s, ", ")
}
