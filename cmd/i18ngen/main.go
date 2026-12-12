// Command i18ngen generates the typed message accessors of ADR 0007 §3 from the English
// catalogs, locales/en/*.json: one messages_gen.go in each owner package ("@@x-owner"), with a
// function per message that code calls by name. Its doc comment is the English pattern, its
// parameters the placeholders, typed by the metadata, and it returns the core.Msg. Settings
// messages (keys under "settings.") and the dashboard's web-* namespaces get none.
//
//	i18ngen [-root dir]          write the files, removing generated files no catalog produces
//	i18ngen [-root dir] -check   write nothing; fail if a generated file is stale or missing,
//	                             or an accessor is unused
//
// It refuses a catalog whose accessors wouldn't compile. Exit status: 0 done (and for -h), 1 a
// problem found (each printed on its own line), 2 a usage error. make generate and make
// generate-check run it.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("i18ngen", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("root", ".", "the module's root directory")
	check := flags.Bool("check", false, "check the generated files and the accessors' use; write nothing")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "i18ngen: unexpected argument %q\n", flags.Arg(0))
		flags.Usage()
		return 2
	}
	if err := runIn(*dir, *check); err != nil {
		_, _ = fmt.Fprintf(stderr, "i18ngen: %v\n", strings.ReplaceAll(err.Error(), "\n", "\ni18ngen: "))
		return 1
	}
	return 0
}

// runIn generates, or checks with check, in the module at dir.
func runIn(dir string, check bool) (err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open root: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	if check {
		return checkTree(root.FS())
	}
	return generate(root)
}

// generate writes every owner's messages_gen.go that differs and removes generated files no
// catalog produces any more.
func generate(root *os.Root) error {
	fsys := root.FS()
	g, err := plan(fsys)
	if err != nil {
		return err
	}
	files := g.files
	existing, err := generatedFiles(fsys)
	if err != nil {
		return err
	}
	for _, rel := range existing {
		if _, ok := files[rel]; !ok {
			if err := root.Remove(rel); err != nil {
				return fmt.Errorf("remove stale %s: %w", rel, err)
			}
		}
	}
	for _, rel := range sortedKeys(files) {
		if old, err := fs.ReadFile(fsys, rel); err == nil && bytes.Equal(old, files[rel]) {
			continue
		}
		if err := root.WriteFile(rel, files[rel], 0o644); err != nil {
			return fmt.Errorf("write %s: %w", rel, err)
		}
	}
	return nil
}

// checkTree reports, joined, every generated file that is stale, missing or no longer produced,
// then the scan's findings.
func checkTree(fsys fs.FS) error {
	g, err := plan(fsys)
	if err != nil {
		return err
	}
	files := g.files
	existing, err := generatedFiles(fsys)
	if err != nil {
		return err
	}
	var errs []error
	for _, rel := range existing {
		if _, ok := files[rel]; !ok {
			errs = append(errs, fmt.Errorf("%s: no catalog produces it; run 'make generate'", rel))
		}
	}
	for _, rel := range sortedKeys(files) {
		old, rerr := fs.ReadFile(fsys, rel)
		switch {
		case errors.Is(rerr, fs.ErrNotExist):
			errs = append(errs, fmt.Errorf("%s: missing; run 'make generate'", rel))
		case rerr != nil:
			errs = append(errs, fmt.Errorf("read %s: %w", rel, rerr))
		case !bytes.Equal(old, files[rel]):
			errs = append(errs, fmt.Errorf("%s: stale; run 'make generate'", rel))
		}
	}
	errs = append(errs, scan(fsys, g))
	return errors.Join(errs...)
}

// generatedFiles lists the messages_gen.go files i18ngen wrote, outside the directories the
// scan skips.
func generatedFiles(fsys fs.FS) ([]string, error) {
	var out []string
	err := walkModule(fsys, func(p string) error {
		if path.Base(p) != genFile {
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return fmt.Errorf("read: %w", err)
		}
		if bytes.HasPrefix(data, []byte(genHeader+"\n")) {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("find generated files: %w", err)
	}
	return out, nil
}

func sortedKeys(m map[string][]byte) []string { return slices.Sorted(maps.Keys(m)) }
