package settings

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"github.com/hazptr/kei-kun/internal/core"
)

// CheckSpec checks a spec: names and keys valid and unique, the keys, section keys and choice
// values message key parts that keep the derived IDs apart (checkKeyPart; a LiteralEnum's
// values only non-blank and unique, its labels non-blank); each field's
// options fitting its kind, the field it depends on listed before it (checkWhen; a records field's MaxItems 1 to maxRecords, its record fields
// checkItems'); sections (checkSections); every leaf of T, and of a record type, reached by
// exactly one field (by reflection, here only); every message of MessageIDs in english, its pattern not empty or blank; and a default that validates and survives encoding
// and decoding unchanged (checked once the fields are sound). Describe and Register call it,
// and each group's tests, with the shipped English (i18ntest.English).
func CheckSpec[T core.Settings](s Spec[T], english English) error {
	var errs []error
	switch {
	case !validName(s.Name, '-'):
		errs = append(errs, fmt.Errorf("group name %q: want [a-z0-9-]+", s.Name))
	case s.Name == builtinNamespace:
		errs = append(errs, fmt.Errorf("group name %q: this package's namespace", s.Name))
	}
	if !validName(s.Module, '-') {
		errs = append(errs, fmt.Errorf("module %q: want [a-z0-9-]+", s.Module))
	}
	fieldErrs := append(checkFields(s.Fields), checkLeaves(s.Fields)...)
	errs = append(errs, fieldErrs...)
	infos := make([]FieldInfo, len(s.Fields))
	for i, f := range s.Fields {
		infos[i] = f.Info()
	}
	errs = append(errs, checkScopes(s.Module, s.Scopes, infos)...)
	if english == nil {
		errs = append(errs, errors.New("no English catalog"))
	} else {
		for _, id := range resolve(s, english).missing {
			if _, ok := english(id); ok {
				errs = append(errs, fmt.Errorf("message %s: empty", id))
			} else {
				errs = append(errs, fmt.Errorf("message %s: not in the English catalog", id))
			}
		}
	}
	switch {
	case s.Default == nil:
		errs = append(errs, errors.New("no default"))
	case len(fieldErrs) == 0:
		// The default is checked through the fields, so only once they are sound.
		errs = append(errs, checkDefault(s)...)
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("settings group %q: %w", s.Name, err)
	}
	return nil
}

// The words a derived message ID ends with (MessageIDs), which no item key, section key or
// choice value may be, and the one word no field key may be: <group>.settings.section.<key>.
func reservedParts() []string { return []string{"label", "help", "section"} }

// checkKeyPart checks a key, section key or choice value that a message ID is derived from:
// [a-z][a-z0-9_]* (a key part, ADR 0007 §5), and none of reserved.
func checkKeyPart(what, s string, reserved ...string) error {
	if s == "" || s[0] < 'a' || s[0] > 'z' || !validName(s, '_') {
		return fmt.Errorf("%s %q: want [a-z][a-z0-9_]*", what, s)
	}
	if slices.Contains(reserved, s) {
		return fmt.Errorf("%s %q: reserved for message IDs", what, s)
	}
	return nil
}

// validName reports whether s is non-empty and only [a-z0-9] and sep.
func validName(s string, sep rune) bool {
	return s != "" && strings.IndexFunc(s, func(c rune) bool {
		return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != sep
	}) < 0
}

func checkFields[T any](fields []Field[T]) []error {
	var errs []error
	seen := make(map[string]bool, len(fields))
	infos := make([]FieldInfo, len(fields))
	for n, f := range fields {
		i := f.Info()
		infos[n] = i
		if err := checkKeyPart("key", i.Key, "section"); err != nil {
			errs = append(errs, err)
		}
		if seen[i.Key] {
			errs = append(errs, fmt.Errorf("key %q: listed twice", i.Key))
		}
		seen[i.Key] = true
		for _, err := range checkOpts(i) {
			errs = append(errs, fmt.Errorf("key %q: %w", i.Key, err))
		}
		if r, ok := f.(interface{ checkRecord() []error }); ok {
			for _, err := range r.checkRecord() {
				errs = append(errs, fmt.Errorf("key %q: record: %w", i.Key, err))
			}
		}
	}
	errs = append(errs, checkWhen(infos)...)
	return append(errs, checkSections(infos)...)
}

// checkWhen checks what fields, a group's or a record's, depend on (Opts.When): a field listed
// before, so none depends on itself through others, with a choice that can leave this one without
// effect.
func checkWhen(fields []FieldInfo) []error {
	var errs []error
	for n := range fields {
		if err := checkOneWhen(fields[n].When, fields[:n], " before it"); err != nil {
			errs = append(errs, fmt.Errorf("key %q: Opts.When: %w", fields[n].Key, err))
		}
	}
	return errs
}

// checkOneWhen checks w against the fields it may name; where says which those are.
func checkOneWhen(w When, before []FieldInfo, where string) error {
	if w.Key == "" && len(w.Values) == 0 {
		return nil
	}
	at := slices.IndexFunc(before, func(i FieldInfo) bool { return i.Key == w.Key })
	if at < 0 {
		return fmt.Errorf("%q isn't listed%s", w.Key, where)
	}
	return checkWhenValues(&before[at], w.Values)
}

// checkWhenValues checks a When's values against the field it names.
func checkWhenValues(on *FieldInfo, values []string) error {
	switch on.Kind {
	case KindEnum:
		for i, v := range values {
			if slices.Contains(values[:i], v) || !slices.ContainsFunc(on.Choices, func(c Choice) bool { return c.Value == v }) {
				return fmt.Errorf("value %q: want choices of %q, each once", v, on.Key)
			}
		}
		if len(values) == 0 || len(values) >= len(on.Choices) {
			return fmt.Errorf("%d values: want some of the %d choices of %q", len(values), len(on.Choices), on.Key)
		}
	case KindInt, KindDuration, KindRecords:
		return fmt.Errorf("%q is %s, which is always set", on.Key, on.Kind)
	default:
		if len(values) > 0 {
			return fmt.Errorf("values are for an enum, %q is %s", on.Key, on.Kind)
		}
	}
	return nil
}

// checkScopes checks a spec's scope lists: each names one of module's scopes, once, under a
// section whose key is a key part, after a field of that section, and depends on a field as a field
// does (checkWhen).
func checkScopes(module string, refs []ScopeRef, fields []FieldInfo) []error {
	var errs []error
	seen := map[core.ScopeID]bool{}
	for _, r := range refs {
		switch {
		case !strings.HasPrefix(string(r.Scope), module+".") || len(r.Scope) == len(module)+1:
			errs = append(errs, fmt.Errorf("scope %q: want one of module %s's scopes", r.Scope, module))
		case seen[r.Scope]:
			errs = append(errs, fmt.Errorf("scope %q: listed twice", r.Scope))
		}
		seen[r.Scope] = true
		if err := checkKeyPart("section", r.Section, reservedParts()...); err != nil {
			errs = append(errs, fmt.Errorf("scope %q: %w", r.Scope, err))
		}
		if r.After != "" && !slices.ContainsFunc(fields, func(i FieldInfo) bool { return i.Key == r.After && i.section == r.Section }) {
			errs = append(errs, fmt.Errorf("scope %q: After: %q is no field of section %q", r.Scope, r.After, r.Section))
		}
		if err := checkOneWhen(r.When, fields, ""); err != nil {
			errs = append(errs, fmt.Errorf("scope %q: When: %w", r.Scope, err))
		}
	}
	return errs
}

// checkSections checks the form's headings: every field has a section (checkOpts), its key a
// key part other than label, help and section; a section's fields are listed together.
func checkSections(fields []FieldInfo) []error {
	var errs []error
	var order []string // sections in the order they start
	for n := range fields {
		i := &fields[n]
		if i.section == "" {
			continue // checkOpts reports it
		}
		if n == 0 || fields[n-1].section != i.section {
			if slices.Contains(order, i.section) {
				errs = append(errs, fmt.Errorf("key %q: section %q is split; list its fields together", i.Key, i.section))
			} else if err := checkKeyPart("section", i.section, reservedParts()...); err != nil {
				errs = append(errs, fmt.Errorf("key %q: %w", i.Key, err))
			}
			order = append(order, i.section)
		}
	}
	return errs
}

// checkOpts refuses options the field's kind has no use for, so none is set in vain.
func checkOpts(i FieldInfo) []error {
	var errs []error
	if i.section == "" {
		errs = append(errs, errors.New("no section"))
	}
	errs = append(errs, checkKindOpts(i)...)
	errs = append(errs, checkKindFit(i)...)
	if i.NaturalKey {
		errs = append(errs, errors.New("NaturalKey is for record fields"))
	}
	return errs
}

// checkKindFit refuses Optional, MaxLen, ChannelTypes and the marks (checkMarkFit) on a kind
// they don't apply to.
func checkKindFit(i FieldInfo) []error {
	var errs []error
	switch i.Kind {
	case KindBool, KindInt, KindDuration, KindEnum:
		if i.Optional {
			errs = append(errs, fmt.Errorf("%s can't be optional", i.Kind))
		}
	default:
	}
	if i.MaxLen != 0 && (i.Kind != KindString || i.MaxLen < 0) {
		errs = append(errs, errors.New("MaxLen is for strings, and not negative"))
	}
	if len(i.ChannelTypes) > 0 && i.Kind != KindChannel && i.Kind != KindChannels {
		errs = append(errs, errors.New("ChannelTypes are for channels"))
	}
	return append(errs, checkMarkFit(i)...)
}

// checkMarkFit refuses StaleAsDefault, Silent, UnsetOff, Multiline, Placeholder and Words on a field
// they don't apply to.
func checkMarkFit(i FieldInfo) []error {
	var errs []error
	if i.staleAsDefault && !i.literal {
		errs = append(errs, errors.New("StaleAsDefault is for a LiteralEnum"))
	}
	if i.silent && i.Kind != KindBool && i.Kind != KindEnum {
		errs = append(errs, errors.New("Opts.Silent is for a bool or an enum"))
	}
	if i.UnsetOff && i.Kind != KindChannel {
		errs = append(errs, errors.New("UnsetOff is for a channel"))
	}
	if i.Multiline && i.Kind != KindString {
		errs = append(errs, errors.New("Opts.Multiline is for a string"))
	}
	if i.placeholder && i.Kind != KindString {
		errs = append(errs, errors.New("Opts.Placeholder is for a string"))
	}
	if i.words && i.Kind != KindString {
		errs = append(errs, errors.New("Opts.Words is for a string"))
	}
	return errs
}

// checkKindOpts checks the options of the enum and records kinds; MaxItems is for records only.
func checkKindOpts(i FieldInfo) []error {
	switch i.Kind {
	case KindEnum:
		if i.literal {
			return checkLiteralChoices(i.Choices)
		}
		return checkChoices(i.Choices)
	case KindRecords:
		errs := checkItems(i.Items)
		if i.MaxItems < 1 || i.MaxItems > maxRecords {
			errs = append(errs, fmt.Errorf("MaxItems %d: want 1 to %d", i.MaxItems, maxRecords))
		}
		return errs
	default:
		if i.MaxItems != 0 {
			return []error{errors.New("MaxItems is for records")}
		}
		return nil
	}
}

// checkItems checks a record's fields: keys valid and unique, each as checkItem, at most one
// natural key.
func checkItems(items []FieldInfo) []error {
	if len(items) == 0 {
		return []error{errors.New("records have no fields")}
	}
	var errs []error
	seen := make(map[string]bool, len(items))
	keys := 0
	for n := range items {
		key := items[n].Key
		if seen[key] {
			errs = append(errs, fmt.Errorf("record field %q: listed twice", key))
		}
		seen[key] = true
		if items[n].NaturalKey {
			keys++
		}
		for _, err := range checkItem(&items[n]) {
			errs = append(errs, fmt.Errorf("record field %q: %w", key, err))
		}
	}
	errs = append(errs, checkWhen(items)...)
	if keys > 1 {
		errs = append(errs, fmt.Errorf("%d natural keys, want at most one", keys))
	}
	return errs
}

// checkItem checks one record field: its key a key part other than label, help and section;
// Enum, Duration, String, Channel, Bool, Roles or Names; no option but Optional, MaxLen and ChannelTypes, each on
// the kinds it fits; an enum's values without ";", "=" or whitespace; a natural key required
// (so never a Channel).
func checkItem(i *FieldInfo) []error {
	var errs []error
	if err := checkKeyPart("key", i.Key, reservedParts()...); err != nil {
		errs = append(errs, err)
	}
	switch i.Kind {
	case KindEnum, KindDuration, KindString, KindChannel, KindBool, KindRoles, KindNames:
	default:
		return append(errs, fmt.Errorf("kind %s: want enum, duration, string, channel, bool, roles or names", i.Kind))
	}
	if formOnly(i) {
		errs = append(errs, errors.New("no Section, MaxItems, Protected, Caps, Silent, UnsetOff, Multiline, Placeholder, Search or Words on a record field"))
	}
	errs = append(errs, checkKindFit(*i)...)
	if err := checkNaturalKey(i); err != nil {
		errs = append(errs, err)
	}
	if i.literal {
		errs = append(errs, errors.New("a LiteralEnum is a top-level field"))
	} else if i.Kind == KindEnum {
		errs = append(errs, checkItemChoices(i.Choices)...)
	}
	return errs
}

// formOnly reports whether i has an option only a group's own field may have.
func formOnly(i *FieldInfo) bool {
	return i.section != "" || i.MaxItems != 0 || i.Protected || len(i.Caps) != 0 || i.silent || i.UnsetOff || i.Multiline || i.placeholder || i.search || i.words
}

// checkNaturalKey checks a natural key is a required enum, duration or string.
func checkNaturalKey(i *FieldInfo) error {
	switch {
	case !i.NaturalKey:
		return nil
	case i.Kind != KindEnum && i.Kind != KindDuration && i.Kind != KindString:
		return errors.New("a natural key must be a required enum, duration or string")
	case i.Optional:
		return errors.New("a natural key must be a required field")
	}
	return nil
}

// checkItemChoices checks a record field's enum values, which the text form keeps apart by ";",
// "=" and whitespace, and which mustn't read as quoted.
func checkItemChoices(choices []Choice) []error {
	errs := checkChoices(choices)
	for _, c := range choices {
		if strings.ContainsFunc(c.Value, func(r rune) bool { return r == ';' || r == '=' || unicode.IsSpace(r) }) {
			errs = append(errs, fmt.Errorf("choice %q: no ';', '=' or whitespace in a record", c.Value))
		}
		if strings.HasPrefix(c.Value, "'") || strings.HasPrefix(c.Value, `"`) {
			errs = append(errs, fmt.Errorf("choice %q: no leading quote in a record", c.Value))
		}
	}
	return errs
}

func checkChoices(choices []Choice) []error {
	if len(choices) == 0 {
		return []error{errors.New("enum has no choices")}
	}
	var errs []error
	seen := make(map[string]bool, len(choices))
	for _, c := range choices {
		switch err := checkKeyPart("choice", c.Value, reservedParts()...); {
		case err != nil:
			errs = append(errs, err)
		case c.Label.ID != "" || c.Label.Pattern != "" || c.Label.Args != nil:
			errs = append(errs, fmt.Errorf("choice %q: its label is the catalog's, not the spec's", c.Value))
		case seen[c.Value]:
			errs = append(errs, fmt.Errorf("choice %q listed twice", c.Value))
		}
		seen[c.Value] = true
	}
	return errs
}

// checkLiteralChoices checks a LiteralEnum's choices, which are exempt from the key-part rule:
// each value non-blank and listed once, each label non-blank.
func checkLiteralChoices(choices []Choice) []error {
	if len(choices) == 0 {
		return []error{errors.New("enum has no choices")}
	}
	var errs []error
	seen := make(map[string]bool, len(choices))
	for _, c := range choices {
		switch {
		case strings.TrimSpace(c.Value) == "":
			errs = append(errs, errors.New("choice: blank value"))
		case strings.TrimSpace(c.Label.Pattern) == "":
			errs = append(errs, fmt.Errorf("choice %q: blank label", c.Value))
		case seen[c.Value]:
			errs = append(errs, fmt.Errorf("choice %q listed twice", c.Value))
		}
		seen[c.Value] = true
	}
	return errs
}

// leaf is a non-struct field of the settings type, nested structs flattened.
type leaf struct {
	path   string
	offset uintptr
	typ    reflect.Type
}

func leaves(t reflect.Type, offset uintptr, prefix string, out []leaf) []leaf {
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Tag.Get("settings") == "-" {
			continue // bootstrap configuration the spec's Default sets, never stored
		}
		if f.Type.Kind() == reflect.Struct {
			out = leaves(f.Type, offset+f.Offset, prefix+f.Name+".", out)
			continue
		}
		out = append(out, leaf{path: prefix + f.Name, offset: offset + f.Offset, typ: f.Type})
	}
	return out
}

// checkLeaves matches each field's accessor to a leaf of T by the address it returns within one
// value of T: every leaf must be reached by exactly one field.
func checkLeaves[T any](fields []Field[T]) []error {
	t := reflect.TypeFor[T]()
	if t.Kind() != reflect.Struct {
		return []error{fmt.Errorf("settings type %s: want a struct", t)}
	}
	all := leaves(t, 0, "", nil)
	by := make(map[string]string, len(all)) // leaf path -> key
	v := new(T)
	base := reflect.ValueOf(v).Pointer()
	var errs []error
	for _, f := range fields {
		key := f.Info().Key
		p := reflect.ValueOf(f.target(v))
		if p.IsNil() {
			errs = append(errs, fmt.Errorf("key %q: accessor returns nil", key))
			continue
		}
		addr := p.Pointer()
		i := slices.IndexFunc(all, func(l leaf) bool {
			return addr-base == l.offset && l.typ == p.Type().Elem() // below base wraps around
		})
		if i < 0 {
			errs = append(errs, fmt.Errorf("key %q: accessor doesn't reach a field of %s", key, t))
			continue
		}
		if other, ok := by[all[i].path]; ok {
			errs = append(errs, fmt.Errorf("keys %q and %q both set %s", other, key, all[i].path))
		}
		by[all[i].path] = key
	}
	for _, l := range all {
		if _, ok := by[l.path]; !ok {
			errs = append(errs, fmt.Errorf("%s.%s has no field", t, l.path))
		}
	}
	return errs
}

// checkDefault validates the default, round-trips it through a document and checks the shadow
// toggle starts on.
func checkDefault[T core.Settings](s Spec[T]) []error {
	def := s.Default()
	var errs []error
	if err := def.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("default doesn't validate: %w", err))
	}
	doc, err := encode(s, def)
	if err != nil {
		return append(errs, err)
	}
	got, _, _, problems := decode(s, doc)
	for _, p := range problems {
		errs = append(errs, fmt.Errorf("default doesn't decode: %w", p))
	}
	if len(problems) == 0 && !reflect.DeepEqual(got, def) {
		errs = append(errs, fmt.Errorf("default decodes as %+v, want %+v (empty lists must be nil)", got, def))
	}
	return errs
}
