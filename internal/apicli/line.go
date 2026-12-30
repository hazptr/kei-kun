package apicli

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// line is a parsed command line.
type line struct {
	args  []string // the path's parameters
	set   []given
	query url.Values // a read's flags
	by    string     // "": not given
	yes   bool
	json  bool
	help  bool
	// unconfirmed: --yes is needed and missing.
	unconfirmed bool
}

// given is a field and what it was given.
type given struct {
	flag
	value  string
	inline bool // written --name=value
}

// dryRun reports whether g has the command change nothing.
func (g given) dryRun() bool { return g.field.Name == "dryRun" && g.value == "true" }

// flag is a field that can be given, and the way to it in the request.
type flag struct {
	field *Field
	path  []string
	// own is how many of path's names, from its end, the shortest name takes.
	own int
}

// flagsOf are the fields that can be given, those in an object too.
func flagsOf(fields []Field) []flag { return flagsIn(fields, nil, 1) }

func flagsIn(fields []Field, in []string, own int) []flag {
	var out []flag
	for i := range fields {
		f, inner := &fields[i], own
		at := append(slices.Clone(in), f.Name)
		if f.Kind != KindGroup {
			out = append(out, flag{f, at, max(own-1, 1)})
			inner++
		}
		out = append(out, flagsIn(f.Fields, at, inner)...)
	}
	return out
}

// names are what the flag may be called, the shortest first: "title", "embed-title", "sticky-embed-title".
// A field two objects down keeps the inner one's name: "footer-text" and never "text", so that a wrong
// guess doesn't find it.
func (f flag) names() []string {
	var out []string
	for i := len(f.path) - f.own; i >= 0; i-- {
		out = append(out, kebab(strings.Join(f.path[i:], "_")))
	}
	return out
}

func (f flag) same(o flag) bool { return slices.Equal(f.path, o.path) }

// findFlag is the flag called name, else the one whose own name starts with it.
func findFlag(flags []flag, name string) (flag, error) {
	called := func(ok func(flag) bool) []flag {
		return slices.DeleteFunc(slices.Clone(flags), func(f flag) bool { return !ok(f) })
	}
	hits := called(func(f flag) bool { return slices.Contains(f.names(), name) })
	if len(hits) == 0 && name != "" {
		hits = called(func(f flag) bool { return strings.HasPrefix(f.names()[0], name) })
	}
	switch len(hits) {
	case 0:
		return flag{}, usagef("unknown flag --%s; --help lists them", name)
	case 1:
		return hits[0], nil
	}
	return flag{}, ambiguous(name, hits)
}

func ambiguous(name string, hits []flag) error {
	full := make([]string, len(hits))
	for i, f := range hits {
		names := f.names()
		full[i] = "--" + names[len(names)-1]
	}
	return usagef("--%s could be %s", name, strings.Join(full, ", "))
}

func isHelp(a string) bool { return a == "--help" || a == "-h" }

// words reads the words after a command's own.
type words struct {
	cmd   *Command
	flags []flag
	rest  []string
	args  []string // the words that are no flag
	l     *line
}

// parseLine reads args, the words after cmd's own, and checks them as far as that goes without the bot.
func parseLine(cmd *Command, args []string) (*line, error) {
	p := words{cmd: cmd, flags: flagsOf(cmd.Fields), rest: args, l: &line{query: url.Values{}}}
	for len(p.rest) > 0 && !p.l.help {
		a := p.rest[0]
		p.rest = p.rest[1:]
		switch {
		case isHelp(a):
			p.l.help = true
		case a == "--":
			p.args, p.rest = append(p.args, p.rest...), nil
		case strings.HasPrefix(a, "--"):
			if err := p.flag(a[2:]); err != nil {
				return nil, err
			}
		default:
			p.args = append(p.args, a)
		}
	}
	if p.l.help {
		return p.l, nil
	}
	return p.l, p.finish()
}

// flag reads one flag, a being what follows its dashes, and its value.
func (p *words) flag(a string) error {
	name, value, inline := strings.Cut(a, "=")
	switch name {
	case "yes", "json":
		if inline {
			return usagef("--%s takes no value", name)
		}
		p.l.yes, p.l.json = p.l.yes || name == "yes", p.l.json || name == "json"
		return nil
	case "by":
		return p.by(value, inline)
	}
	if p.cmd.Method == http.MethodGet {
		return p.filter(name, value, inline)
	}
	f, err := findFlag(p.flags, name)
	if err != nil {
		return err
	}
	if f.field.Kind == KindSwitch && !f.field.List && !inline {
		if value = "true"; len(p.rest) > 0 && (p.rest[0] == "true" || p.rest[0] == "false") {
			return usagef("--%s is a switch: write --%s=%s", name, name, p.rest[0])
		}
	} else if value, err = p.value(name, value, inline); err != nil {
		return err
	}
	return p.give(given{f, value, inline})
}

// filter reads one of a read's query; an empty one never means all.
func (p *words) filter(name, value string, inline bool) error {
	v, err := p.value(name, value, inline)
	if err == nil && v == "" {
		err = usagef("--%s is empty: leave it out for all", name)
	}
	p.l.query.Add(name, v)
	return err
}

// by reads the member to act as; an empty one never means the bot.
func (p *words) by(value string, inline bool) error {
	v, err := p.value("by", value, inline)
	if err != nil {
		return err
	}
	if n, err := strconv.ParseUint(v, 10, 63); err != nil || n == 0 || p.l.by != "" {
		return usagef("--by: want one user ID")
	}
	p.l.by = v
	return nil
}

func (p *words) give(n given) error {
	if n.field.Kind == KindSecret && n.value != "-" {
		return usagef("--%s takes no value but -, for standard input: a command line is no place for a secret", n.names()[0])
	}
	if slices.ContainsFunc(p.l.set, func(g given) bool { return g.same(n.flag) }) {
		return usagef("--%s given twice", n.names()[0])
	}
	p.l.set = append(p.l.set, n)
	return nil
}

// value is a flag's value: what followed its "=", else the next word, which can't look like a flag.
func (p *words) value(name, value string, inline bool) (string, error) {
	switch {
	case inline:
		return value, nil
	case len(p.rest) == 0:
		return "", usagef("--%s: no value", name)
	case strings.HasPrefix(p.rest[0], "--"):
		return "", usagef("--%s: no value (for the text %s write --%s=%s)", name, p.rest[0], name, p.rest[0])
	}
	value, p.rest = p.rest[0], p.rest[1:]
	return value, nil
}

// finish sorts the words into the path's parameters and a lone field's value, and checks what is left out.
func (p *words) finish() error {
	n := len(p.cmd.Args)
	if lone := loneField(p.flags); lone != nil && len(p.args) == n+1 {
		if err := p.give(given{*lone, p.args[n], false}); err != nil {
			return err
		}
		p.args = p.args[:n]
	}
	switch {
	case len(p.args) < n:
		return usagef("missing %s\nusage: %s", p.cmd.Args[len(p.args)].Name, usageOf(p.cmd))
	case len(p.args) > n && slices.ContainsFunc(p.flags, func(f flag) bool { return f.field.Kind == KindSecret }):
		return usagef("too many words\nusage: %s", usageOf(p.cmd)) // one may be the secret
	case len(p.args) > n:
		return usagef("unexpected %q\nusage: %s", p.args[n], usageOf(p.cmd))
	case slices.Contains(p.args, ""):
		return usagef("empty argument\nusage: %s", usageOf(p.cmd))
	case p.cmd.Read != "" && slices.ContainsFunc(p.cmd.Fields, func(f Field) bool { return !f.Base }) &&
		!slices.ContainsFunc(p.l.set, func(g given) bool { return !g.field.Base }):
		return usagef("nothing to change; --help lists the flags")
	}
	p.l.args = p.args
	p.l.unconfirmed = p.cmd.Confirm && !p.l.yes && !slices.ContainsFunc(p.l.set, given.dryRun)
	return nil
}

// loneField is the only field flags have besides a version, if it has to be given; nil for more or none. One that
// may be left out takes its flag: without it the command means something else.
func loneField(flags []flag) *flag {
	flags = slices.DeleteFunc(slices.Clone(flags), func(f flag) bool { return f.field.Base })
	if len(flags) != 1 || flags[0].field.Optional {
		return nil
	}
	return &flags[0]
}

// split puts sep between the words of a JSON name ("matchType", "icon_url"), all in lower case.
func split(name, sep string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == '_':
			b.WriteString(sep)
		case unicode.IsUpper(r):
			b.WriteString(sep + string(unicode.ToLower(r)))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func kebab(name string) string { return split(name, "-") }
