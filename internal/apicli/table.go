package apicli

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// NewTable builds the commands of secs, the mounted sections: none for those of Open and the routes of
// Skipped. dangerous reports whether a capability is one. It fails for a route it can't make a command of:
// two of one name, a type it doesn't know, a field of an edit with nothing to fill it from.
func NewTable(secs []*webapi.Section, dangerous func(core.CapID) bool) (Table, error) {
	d, err := readDocs(internal.APIFiles)
	if err != nil {
		return Table{}, err
	}
	t := Table{Open: Open()}
	var errs []error
	names := map[string]bool{}
	for _, s := range secs {
		b := builder{s: s, docs: d, dangerous: dangerous}
		for i := range s.Endpoints {
			e := &s.Endpoints[i]
			route := e.Method + " " + b.full(e.Path)
			if Skipped()[route] != "" || isOpen(s.Name, e.Path) {
				continue
			}
			c, err := b.command(e)
			name := strings.Join(c.Words, " ")
			if err == nil && names[name] {
				err = fmt.Errorf("a second command %q", name)
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", route, err))
			}
			names[name] = true
			c.Channels = listOf(s, secs, "/channels", reflect.TypeFor[pickers.Channels]())
			c.Roles = listOf(s, secs, "/roles", reflect.TypeFor[pickers.Roles]())
			t.Commands = append(t.Commands, *c)
		}
	}
	return t, errors.Join(errs...)
}

// listOf is the path of the picker p that answers t: the section's own, which its viewers may read, else
// the first section's; "" for none.
func listOf(own *webapi.Section, secs []*webapi.Section, p string, t reflect.Type) string {
	for _, s := range slices.Insert(slices.Clone(secs), 0, own) {
		if slices.ContainsFunc(s.Endpoints, func(e webapi.Endpoint) bool { return e.Path == p && e.Resp == t }) {
			return webapi.SectionPrefix + s.Name + p
		}
	}
	return ""
}

// builder makes the commands of one section.
type builder struct {
	s         *webapi.Section
	docs      *docs
	dangerous func(core.CapID) bool
}

func (b *builder) command(e *webapi.Endpoint) (*Command, error) {
	c := &Command{
		Method: e.Method, Path: b.full(e.Path), Help: b.help(e.Path),
		Confirm: e.Method == http.MethodDelete || e.Kind == webapi.KindChange && b.dangerous(e.Cap),
	}
	c.Words, c.Args = b.name(e)
	c.Download = e.Resp == nil && e.Kind == webapi.KindRead
	if e.Resp == nil && !c.Download {
		return c, errors.New("a raw route without a type")
	}
	if c.Upload = e.BodyLimit; !e.Multipart {
		c.Upload = 0
	} else if c.Upload == 0 {
		return c, errors.New("an upload without a limit")
	}
	if e.Req == nil {
		return c, nil
	}
	fields, err := b.fields(e.Req)
	if err != nil {
		return c, err
	}
	c.Fields = fields
	if e.Method != http.MethodPatch && !slices.ContainsFunc(fields, func(f Field) bool { return f.Base && !f.Optional }) {
		if e.Kind == webapi.KindChange {
			_ = fill(c.Fields, e.Req, e.Resp, false) // a field the answer hasn't goes unchecked
			c.Undone, c.Says = undoneOf(e.Resp)
		}
		return c, nil
	}
	return c, b.edit(c, e)
}

// undoneOf are the fields of the answer t that say what a change didn't do, and their tag's words.
func undoneOf(t reflect.Type) (fields []string, says string) {
	for f := range t.Fields() {
		if words := f.Tag.Get("cli"); words != "" {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			fields, says = append(fields, name), words
		}
	}
	return fields, says
}

// edit makes c one that reads first, and fills its fields from that.
func (b *builder) edit(c *Command, e *webapi.Endpoint) error {
	read := b.readOf(e.Path)
	if read == nil {
		return errors.New("an edit without a read")
	}
	if read.Resp != e.Resp {
		return errors.New("an edit answered with something else than its read")
	}
	c.Read = b.full(read.Path)
	for i := range c.Fields {
		f := &c.Fields[i]
		if have, ok := jsonFields(read.Resp)[baseOf(f.Name)]; ok && have.Type == jsonFields(e.Req)[f.Name].Type {
			f.From = baseOf(f.Name)
		} else if f.Base && !f.Optional {
			return fmt.Errorf("%s: no version in the answer", f.Name)
		}
	}
	if err := fill(c.Fields, e.Req, read.Resp, true); loneField(flagsOf(c.Fields)) == nil {
		return err
	}
	return nil // a lone field is always given, so there is nothing to fill in
}

func (b *builder) full(p string) string { return webapi.SectionPrefix + b.s.Name + p }

// route is the section's endpoint of method and path; nil for none.
func (b *builder) route(method, p string) *webapi.Endpoint {
	i := slices.IndexFunc(b.s.Endpoints, func(e webapi.Endpoint) bool { return e.Path == p && e.Method == method })
	if i < 0 {
		return nil
	}
	return &b.s.Endpoints[i]
}

// readOf is the read an edit at p starts from: p's own, or that of the item p is under.
func (b *builder) readOf(p string) *webapi.Endpoint {
	if e := b.route(http.MethodGet, p); e != nil {
		return e
	}
	for p = path.Dir(p); p != "/"; p = path.Dir(p) {
		if e := b.route(http.MethodGet, p); e != nil && isParam(path.Base(p)) {
			return e
		}
	}
	return nil
}

func isParam(segment string) bool { return strings.HasPrefix(segment, "{") }

// name is e's command: the section, the path's fixed words without Home's, and a verb where the path has
// more than one method or an item path beside it. Its parameters are the arguments.
func (b *builder) name(e *webapi.Endpoint) ([]string, []Arg) {
	words, args := []string{b.s.Name}, []Arg{}
	rest := e.Path
	if after, ok := strings.CutPrefix(rest, b.s.Home); ok && (after == "" || after[0] == '/') {
		rest = after
	}
	for seg := range strings.SplitSeq(e.Path[len(e.Path)-len(rest):], "/") {
		if seg != "" && !isParam(seg) {
			words = append(words, seg)
		}
	}
	for p := e.Path; p != "/"; p = path.Dir(p) {
		if isParam(path.Base(p)) {
			args = append(args, Arg{Name: strings.Trim(path.Base(p), "{}"), List: b.namedList(path.Dir(p))})
		}
	}
	slices.Reverse(args)
	if verb := b.verb(e); verb != "" {
		words = append(words, verb)
	}
	return words, args
}

func (b *builder) verb(e *webapi.Endpoint) string {
	methods, collection, item := 0, false, false
	for i := range b.s.Endpoints {
		switch o := &b.s.Endpoints[i]; {
		case o.Path == e.Path:
			methods++
		case path.Dir(o.Path) == e.Path && isParam(path.Base(o.Path)):
			collection = true
		case path.Dir(e.Path) == o.Path && isParam(path.Base(e.Path)):
			item = true
		}
	}
	if methods == 1 && !collection && !item {
		return ""
	}
	switch {
	case e.Method == http.MethodGet && collection:
		return "list"
	case e.Method == http.MethodPost && collection:
		return "add"
	}
	return map[string]string{
		http.MethodGet: "show", http.MethodPost: "set", http.MethodPut: "set", http.MethodPatch: "edit", http.MethodDelete: "delete",
	}[e.Method]
}

// namedList is the full path of the list at p if its rows have an ID and a name; "" otherwise.
func (b *builder) namedList(p string) string {
	e := b.route(http.MethodGet, p)
	if e == nil || strings.Contains(p, "{") || e.Resp == nil || e.Resp.Kind() != reflect.Struct {
		return ""
	}
	items, ok := jsonFields(e.Resp)["items"]
	if !ok || items.Type.Kind() != reflect.Slice || items.Type.Elem().Kind() != reflect.Struct {
		return ""
	}
	row := jsonFields(items.Type.Elem())
	if row["id"].Type == nil || row["name"].Type == nil {
		return ""
	}
	return b.full(p)
}

// help is the comment of the constant that is the path p, in the package of one of the section's types.
func (b *builder) help(p string) string {
	for i := range b.s.Endpoints {
		if t := b.s.Endpoints[i].Resp; t != nil {
			if text := b.docs.paths[pkgOf(t)+" "+p]; text != "" {
				return text
			}
		}
	}
	return ""
}

// jsonFields are the fields of the struct t by their JSON names.
func jsonFields(t reflect.Type) map[string]reflect.StructField {
	out := map[string]reflect.StructField{}
	for f := range t.Fields() {
		if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); f.IsExported() && name != "" && name != "-" {
			out[name] = f
		}
	}
	return out
}

// fields describes the struct t, in its order.
func (b *builder) fields(t reflect.Type) ([]Field, error) {
	out := []Field{} // a request of no fields has a body too
	for sf := range t.Fields() {
		name, opts, _ := strings.Cut(sf.Tag.Get("json"), ",")
		if !sf.IsExported() || name == "" || name == "-" {
			return nil, fmt.Errorf("%s.%s: no JSON name", t, sf.Name)
		}
		f := Field{
			Name: name, Default: sf.Tag.Get("default"), Help: b.docs.fields[typeName(t)+"."+sf.Name],
			Optional: strings.Contains(opts, "omitempty") || strings.Contains(opts, "omitzero"),
			Null:     sf.Type.Kind() == reflect.Pointer, Base: baseOf(name) != "",
		}
		if err := b.describe(&f, deref(sf.Type)); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// describe sets f's kind, and the fields of a struct, from its type t.
func (b *builder) describe(f *Field, t reflect.Type) error {
	if t.Kind() == reflect.Slice {
		f.List = true
		t = t.Elem()
	}
	switch {
	case t == reflect.TypeFor[snowflake.ID]():
		f.Kind = KindID
	case t == reflect.TypeFor[time.Time]():
		f.Kind = KindTime
	case t.Kind() == reflect.String:
		f.Kind, f.Values = KindText, b.docs.values[typeName(t)]
	case t.Kind() == reflect.Bool:
		f.Kind = KindSwitch
	case t.Kind() == reflect.Int || t.Kind() == reflect.Int64:
		f.Kind = KindNumber
	case t.Kind() == reflect.Struct && f.List:
		f.Kind, f.List = KindJSON, false
	case t.Kind() == reflect.Struct:
		f.Kind = KindGroup
		if f.Null {
			f.Kind = KindJSON
		}
		fields, err := b.fields(t)
		f.Fields = fields
		return err
	default:
		return fmt.Errorf("%s: no command line form for %s", f.Name, t)
	}
	return nil
}

func deref(t reflect.Type) reflect.Type {
	if t.Kind() == reflect.Pointer {
		return t.Elem()
	}
	return t
}

// baseOf is the answer's field a base field is filled from, "updatedAt" for "baseUpdatedAt"; "" for a field
// that is no base.
func baseOf(name string) string {
	rest, ok := strings.CutPrefix(name, "base")
	if !ok || rest == "" || strings.ToLower(rest[:1]) == rest[:1] {
		return ""
	}
	return strings.ToLower(rest[:1]) + rest[1:]
}

// fill says for each of fields, those of the request type req, which field of the answer an edit fills it
// from: the one of the same name and type, for a struct else the only one of its type, else its own
// fields one by one. At the top a version is filled already, and a field that may be left out is: that has a meaning.
func fill(fields []Field, req, answer reflect.Type, top bool) error {
	have, want := jsonFields(answer), jsonFields(req)
	var errs []error
	for i := range fields {
		f := &fields[i]
		if top && (f.Optional || f.Base) {
			continue
		}
		t := deref(want[f.Name].Type)
		f.From = sourceOf(f.Name, t, have)
		switch {
		case f.From != "":
		case f.Kind == KindGroup:
			if err := fill(f.Fields, t, answer, false); err != nil {
				errs = append(errs, fmt.Errorf("%s.%w", f.Name, err))
			}
		default:
			errs = append(errs, fmt.Errorf("%s: nothing in the answer to fill it from (%s)", f.Name, slices.Sorted(maps.Keys(have))))
		}
	}
	return errors.Join(errs...)
}

// sourceOf is the field of have that holds name's value of type t; "" for none.
func sourceOf(name string, t reflect.Type, have map[string]reflect.StructField) string {
	if h, ok := have[name]; ok && deref(h.Type) == t {
		return name
	}
	var from []string
	for n, h := range have {
		if t.Kind() == reflect.Struct && deref(h.Type) == t {
			from = append(from, n)
		}
	}
	if len(from) != 1 {
		return ""
	}
	return from[0]
}
