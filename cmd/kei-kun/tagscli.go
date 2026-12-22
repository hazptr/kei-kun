package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/tags"
)

// tagsUsage is `kei-kun tags`' usage line.
const tagsUsage = "usage: kei-kun tags import [--format auto|carl|kei] [--dry-run] [--replace] [--owner USER_ID] FILE"

// tagsCommand runs `kei-kun tags import`: it imports a tags file (docs/tags.md#import) for the
// server bound in the database get's environment names, printing a line per tag and alias (with
// the Carl idioms translated and why a body needs review) and a summary to out. --format carl
// reads Carl-bot's tags (a dashboard snapshot or the tags endpoint's body), kei the documented
// shape; auto (the default) tells them apart (DetectFormat). Nothing is written with --dry-run; with --replace a stored tag whose body,
// embed or options differ gets the file's. It never migrates.
func tagsCommand(ctx context.Context, args []string, get func(string) string, out, errOut io.Writer) int {
	ia, err := parseImportArgs(args)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun tags: %v\n%s\n", err, tagsUsage) // the exit status is the result
		return exitUsage
	}
	fail := func(err error) int {
		_, _ = fmt.Fprintf(errOut, "kei-kun tags: %v\n", err) // the exit status is the result
		return exitFailed
	}
	data, err := readLimited(ia.file)
	if err != nil {
		return fail(err)
	}
	f, warnings, err := tags.ReadFile(data, ia.format)
	if err != nil {
		return fail(err)
	}
	for _, w := range warnings {
		_, _ = fmt.Fprintf(errOut, "warning: %s\n", w) // the exit status is the result
	}
	rep, err := importTags(ctx, get, &f, ia.opts)
	if err != nil {
		return fail(err)
	}
	printReport(out, &rep, ia.opts.DryRun)
	return exitOK
}

// importArgs are `kei-kun tags import`'s arguments.
type importArgs struct {
	format string
	opts   tags.ImportOptions
	file   string
}

// parseImportArgs parses the arguments after "tags"; any error is a usage error.
func parseImportArgs(args []string) (importArgs, error) {
	if len(args) == 0 {
		return importArgs{}, errors.New("want the subcommand import")
	}
	if args[0] != "import" {
		return importArgs{}, fmt.Errorf("unknown subcommand %q", args[0])
	}
	fs := flag.NewFlagSet("kei-kun tags import", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	format := fs.String("format", tags.FormatAuto, "")
	dryRun := fs.Bool("dry-run", false, "")
	replace := fs.Bool("replace", false, "")
	owner := fs.String("owner", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		return importArgs{}, err //nolint:wrapcheck // flag's message is the usage error
	}
	if fs.NArg() != 1 {
		return importArgs{}, errors.New("want one file")
	}
	ia := importArgs{format: *format, file: fs.Arg(0), opts: tags.ImportOptions{DryRun: *dryRun, Replace: *replace}}
	if *owner != "" {
		id, err := snowflake.Parse(*owner)
		if err != nil || id == 0 {
			return importArgs{}, fmt.Errorf("--owner %q is not a user ID", *owner)
		}
		ia.opts.Owner = id
	}
	return ia, nil
}

// importTags connects (one attempt), reads the bound server and imports f there.
func importTags(ctx context.Context, get func(string) string, f *tags.File, o tags.ImportOptions) (tags.Report, error) {
	cfg, err := LoadCLIConfig(get)
	if err != nil {
		return tags.Report{}, fmt.Errorf("config: %w", err)
	}
	pool, err := db.Connect(ctx, cfg.DatabaseURL, cliConnectTimeout)
	if err != nil {
		return tags.Report{}, err
	}
	defer pool.Close()
	guild, err := cliBoundServer(ctx, pool)
	if err != nil {
		return tags.Report{}, err
	}
	return tags.Import(ctx, pool, guild, f, o) //nolint:wrapcheck // Import names the step
}

// readLimited reads the file at path, refusing one over maxImportFile.
func readLimited(path string) ([]byte, error) {
	fh, err := os.Open(path) //nolint:gosec // the operator names the file to import
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	defer func() { _ = fh.Close() }() // read only: a close error changes nothing
	data, err := io.ReadAll(io.LimitReader(fh, tags.MaxImportFile+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("read %s: %w", path, err)
	case len(data) > tags.MaxImportFile:
		return nil, errors.New("file over 32 MiB")
	}
	return data, nil
}

// printReport writes a line per tag and alias, then the counts.
func printReport(out io.Writer, rep *tags.Report, dryRun bool) {
	var b strings.Builder
	for _, l := range rep.Lines {
		b.WriteString(l.Action + ": " + l.Name)
		if l.Detail != "" {
			b.WriteString(": " + strings.ToLower(strings.TrimSuffix(l.Detail, ".")))
		}
		if l.Review {
			b.WriteString(" (review: " + strings.Join(l.Notes, "; ") + ")")
		}
		b.WriteByte('\n')
		if len(l.Translated) > 0 {
			b.WriteString("  translated: " + strings.Join(l.Translated, "; ") + "\n")
		}
	}
	fmt.Fprintf(&b, "tags import: %d created, %d replaced, %d unchanged, %d conflicts, %d skipped, %d aliases added",
		rep.Count(tags.ActCreated), rep.Count(tags.ActReplaced), rep.Count(tags.ActUnchanged),
		rep.Count(tags.ActConflict), rep.Count(tags.ActSkipped), rep.Count(tags.ActAlias))
	if dryRun {
		b.WriteString("; dry run, nothing written")
	}
	b.WriteByte('\n')
	_, _ = io.WriteString(out, b.String()) // the exit status is the result
}
