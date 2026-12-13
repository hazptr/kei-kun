package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"go/token"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/msgfmt"
)

// namespace is one English catalog file, locales/en/<name>.json.
type namespace struct {
	name     string
	owner    string // "@@x-owner": the owner package's directory, slash-separated, from the root
	exported bool   // the shared namespaces core, common and webapi have exported accessors
	messages []message
}

// message is one message that gets an accessor.
type message struct {
	key     string
	pattern string
	params  []param // in the order the pattern first uses them
}

// param is one placeholder of a message, as an accessor parameter.
type param struct {
	name   string // the placeholder's name
	goName string // the parameter's name
	goType string // its type, core types qualified with "core."
}

// readCatalog reads every locales/en/*.json under root, in file name order. web-* namespaces
// belong to the dashboard and are skipped; so are settings messages (a key whose first part is
// "settings"), whose IDs the settings DSL derives. Every problem found is reported, joined.
func readCatalog(fsys fs.FS) ([]namespace, error) {
	files, err := fs.Glob(fsys, "locales/en/*.json")
	if err != nil {
		return nil, fmt.Errorf("list catalogs: %w", err)
	}
	if len(files) == 0 {
		return nil, errors.New("no catalogs in locales/en")
	}
	var nss []namespace
	var errs []error
	for _, file := range files {
		name := strings.TrimSuffix(path.Base(file), ".json")
		if strings.HasPrefix(name, "web-") {
			continue
		}
		ns, err := readNamespace(fsys, file, name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		nss = append(nss, ns)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return nss, nil
}

// metadata is the part of a message's "@key" object the generator reads.
type metadata struct {
	Placeholders map[string]struct {
		Type   string  `json:"type"`
		Format *string `json:"format"`
	} `json:"placeholders"`
}

// durationFormats names the formats a Duration placeholder takes (ADR 0007 §7): value syntax
// (1d12h) for a duration the reader types back, narrow (1 h 30 min) for fields and health
// values, long (1 hour 30 minutes) for sentences.
func durationFormats() string {
	names := make([]string, 0, 3)
	for _, f := range i18n.DurationFormats() {
		names = append(names, string(f))
	}
	return strings.Join(names, ", ")
}

func readNamespace(fsys fs.FS, rel, name string) (namespace, error) {
	data, err := fs.ReadFile(fsys, rel)
	if err != nil {
		return namespace{}, fmt.Errorf("read %s: %w", rel, err)
	}
	var members map[string]jsontext.Value
	if err := json.Unmarshal(data, &members); err != nil {
		return namespace{}, fmt.Errorf("%s: %w", rel, err)
	}
	ns := namespace{name: name, exported: name == "core" || name == "common" || name == "webapi"}
	if raw, ok := members["@@x-owner"]; !ok || json.Unmarshal(raw, &ns.owner) != nil || !validOwner(ns.owner) {
		return namespace{}, fmt.Errorf("%s: @@x-owner must name the owner package's directory (internal/<pkg>)", rel)
	}
	var errs []error
	for _, key := range slices.Sorted(maps.Keys(members)) {
		if strings.HasPrefix(key, "@") {
			continue
		}
		if !validKey(key) {
			errs = append(errs, fmt.Errorf("%s: %q: key is not [a-z][a-z0-9_]* parts joined by dots", rel, key))
			continue
		}
		if strings.HasPrefix(key, "settings.") || key == "settings" {
			continue
		}
		msg, err := readMessage(key, members, ns.owner, false)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %s: %w", rel, key, err))
			continue
		}
		ns.messages = append(ns.messages, msg)
	}
	return ns, errors.Join(errs...)
}

// validKey reports whether s is a message key (ADR 0007 §5): [a-z][a-z0-9_]* parts joined by
// dots.
func validKey(s string) bool {
	for part := range strings.SplitSeq(s, ".") {
		if !validName(part) {
			return false
		}
	}
	return true
}

// validName reports whether s is [a-z][a-z0-9_]*: a key part, or a placeholder name (as
// core's argument names).
func validName(s string) bool {
	return s != "" && s[0] >= 'a' && s[0] <= 'z' && strings.IndexFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_'
	}) < 0
}

// validOwner reports whether owner is a clean relative directory inside the module.
func validOwner(owner string) bool {
	return owner != "" && path.Clean(owner) == owner && !path.IsAbs(owner) &&
		owner != "." && owner != ".." && !strings.HasPrefix(owner, "../")
}

// readMessage reads the message key of the owner package (web: a web-* namespace's): its pattern
// and, from "@key", its placeholders' types and a Duration's format.
func readMessage(key string, members map[string]jsontext.Value, owner string, web bool) (message, error) {
	msg := message{key: key}
	if err := json.Unmarshal(members[key], &msg.pattern); err != nil {
		return message{}, fmt.Errorf("not a string: %w", err)
	}
	parsed, err := msgfmt.Parse(msg.pattern)
	if err != nil {
		return message{}, fmt.Errorf("parse: %w", err)
	}
	var meta metadata
	if raw, ok := members["@"+key]; ok {
		if err := json.Unmarshal(raw, &meta); err != nil {
			return message{}, fmt.Errorf("metadata: %w", err)
		}
	}
	var errs []error
	used := map[string]bool{}
	goNames := map[string]string{}
	for _, ph := range parsed.Placeholders() {
		decl, ok := meta.Placeholders[ph.Name]
		switch {
		case !validName(ph.Name):
			errs = append(errs, fmt.Errorf("placeholder %s: name is not [a-z][a-z0-9_]*", ph.Name))
			continue
		case !ok:
			errs = append(errs, fmt.Errorf("placeholder %s has no type in @%s", ph.Name, key))
			continue
		case !kindAccepts(ph.Kind, decl.Type):
			errs = append(errs, fmt.Errorf("placeholder %s: a %s can't take type %q", ph.Name, kindName(ph.Kind), decl.Type))
		}
		if used[ph.Name] {
			continue
		}
		used[ph.Name] = true
		if err := formatProblem(ph.Name, decl.Type, decl.Format); err != nil {
			errs = append(errs, err)
		}
		p, err := newParam(ph.Name, decl.Type, owner, web)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if prev, dup := goNames[p.goName]; dup {
			errs = append(errs, fmt.Errorf("placeholders %s and %s both give parameter %s", prev, ph.Name, p.goName))
			continue
		}
		goNames[p.goName] = ph.Name
		msg.params = append(msg.params, p)
	}
	for _, name := range slices.Sorted(maps.Keys(meta.Placeholders)) {
		if !used[name] {
			errs = append(errs, fmt.Errorf("placeholder %s is declared but not used", name))
		}
	}
	return msg, errors.Join(errs...)
}

// formatProblem is the finding on a placeholder's "format": a Duration needs one of
// durationFormats, and no other type takes one.
func formatProblem(name, typ string, format *string) error {
	switch {
	case typ == "Duration" && format == nil:
		return fmt.Errorf("placeholder %s: a Duration needs a format (%s)", name, durationFormats())
	case typ == "Duration" && !slices.Contains(i18n.DurationFormats(), i18n.DurationFormat(*format)):
		return fmt.Errorf("placeholder %s: unknown format %q (%s)", name, *format, durationFormats())
	case typ != "Duration" && format != nil:
		return fmt.Errorf("placeholder %s: format is only for a Duration", name)
	}
	return nil
}

// newParam is the parameter of the placeholder name of type typ in the owner package. Ref and
// ID arguments only core's messages take: a Ref names a setting the editor names, an ID a
// setting's role or channel, which the dashboard names (ADR 0007, amendments). A web-* message
// (web) takes no Duration, Size or Msg either: the dashboard formats its own with Intl.
func newParam(name, typ, owner string, web bool) (param, error) {
	goTyp, known := goType(typ)
	switch {
	case !known:
		return param{}, fmt.Errorf("placeholder %s: unknown type %q", name, typ)
	case owner != corePkg && (typ == "Ref" || typ == "ID"):
		return param{}, fmt.Errorf("placeholder %s: type %s is only for %s's messages", name, typ, corePkg)
	case web && (typ == "Duration" || typ == "Size" || typ == "Msg"):
		return param{}, fmt.Errorf("placeholder %s: type %s is only for the bot's messages, not the dashboard's", name, typ)
	}
	p := param{name: name, goName: goParam(name), goType: goTyp}
	if p.goName == "_" || p.goName == "" {
		return param{}, fmt.Errorf("placeholder %s gives no parameter name", name)
	}
	return p, nil
}

// goType is the Go type of a placeholder type (ADR 0007 §3): core's types qualified.
func goType(t string) (string, bool) {
	switch t {
	case "String":
		return "string", true
	case "int":
		return "int", true
	case "num":
		return "float64", true
	case "Duration":
		return "time.Duration", true
	case "Size":
		return "core.Size", true
	case "Ref":
		return "core.Ref", true
	case "Quoted":
		return "core.Quoted", true
	case "Msg":
		return "core.Msg", true
	case "ID":
		return "snowflake.ID", true
	}
	return "", false
}

// kindAccepts reports whether a placeholder of kind k can take an argument of type t: a plural
// and a number need a number, a select a string to match its cases; a plain placeholder takes
// any type. An unknown type is reported on its own.
func kindAccepts(k msgfmt.Kind, t string) bool {
	if _, known := goType(t); !known {
		return true
	}
	switch k {
	case msgfmt.Plural, msgfmt.Number:
		return t == "int" || t == "num"
	case msgfmt.Select:
		return t == "String"
	default:
		return true
	}
}

func kindName(k msgfmt.Kind) string {
	switch k {
	case msgfmt.Plural:
		return "plural"
	case msgfmt.Number:
		return "number"
	case msgfmt.Select:
		return "select"
	default:
		return "placeholder"
	}
}

// goParam is the parameter for a placeholder: camelCase, with "_" appended to a Go keyword and
// to the names of the packages a generated file imports (core, time, snowflake).
func goParam(name string) string {
	s := camel(name, false)
	if token.IsKeyword(s) || s == "core" || s == "time" || s == "snowflake" {
		s += "_"
	}
	return s
}

// accessorName is the accessor of a message key: "msg" (or "Msg" when exported) and the key's
// dot- and underscore-separated parts in CamelCase ("dup_title" → msgDupTitle, "not_id" →
// MsgNotID).
func accessorName(key string, exported bool) string {
	prefix := "msg"
	if exported {
		prefix = "Msg"
	}
	return prefix + camel(strings.ReplaceAll(key, ".", "_"), true)
}

// camel joins s's underscore-separated parts in camelCase, or CamelCase when upper; a part
// after the first, or any when upper, that is an initialism is written as Go names write it
// ("user_id" → userID, "role_ids" → roleIDs).
func camel(s string, upper bool) string {
	var b strings.Builder
	for i, part := range strings.Split(s, "_") {
		if part == "" {
			continue
		}
		if i > 0 || upper {
			if word, ok := initialism(part); ok {
				part = word
			} else {
				part = strings.ToUpper(part[:1]) + part[1:]
			}
		}
		b.WriteString(part)
	}
	if b.Len() == 0 {
		return s
	}
	return b.String()
}

// initialism is word as Go names write it when it is one of revive's common initialisms
// (var-naming, revive v1.17.1's commonInitialisms), in capitals ("ids" as "IDs"), and false
// otherwise.
func initialism(word string) (string, bool) {
	switch word {
	case "acl", "api", "ascii", "cpu", "css", "dns", "eof", "guid", "html", "http", "https", "id",
		"ip", "json", "lhs", "qps", "ram", "rhs", "rpc", "sla", "smtp", "sql", "ssh", "tcp", "tls",
		"ttl", "udp", "ui", "uid", "uuid", "uri", "url", "utf8", "vm", "xml", "xmpp", "xsrf", "xss":
		return strings.ToUpper(word), true
	case "ids":
		return "IDs", true
	}
	return "", false
}
