package apicli

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"
	"unicode/utf16"
)

// member is a value of an answer and its name, "embed.title" for one in an object.
type member struct {
	name  string
	value jsontext.Value
}

// flat are the values of the object v in its order, those of an object in it one by one. With deep also those of
// the objects in a list, after the list's names.
func flat(v jsontext.Value, prefix string, deep bool) ([]member, error) {
	d := jsontext.NewDecoder(bytes.NewReader(v))
	if _, err := d.ReadToken(); err != nil {
		return nil, fmt.Errorf("read the answer: %w", err)
	}
	var out []member
	for d.PeekKind() == '"' {
		name, err := d.ReadToken()
		if err != nil {
			return nil, fmt.Errorf("read the answer: %w", err)
		}
		key := prefix + name.String()
		value, err := d.ReadValue()
		if err != nil {
			return nil, fmt.Errorf("read the answer: %w", err)
		}
		switch {
		case key == "people" || key == "next": // --json has the names; print notes the page
		case value.Kind() == '{':
			sub, err := flat(value, key+".", deep)
			if err != nil {
				return nil, err
			}
			out = append(out, sub...)
		case deep && rows(value) != nil:
			sub, err := flatRows(value, key)
			if err != nil {
				return nil, err
			}
			out = append(out, sub...)
		default:
			out = append(out, member{key, value.Clone()})
		}
	}
	return out, nil
}

// flatRows are the values of the objects the list v at key has, each under its ID or name, else its place. The
// list itself is the names in their order.
func flatRows(v jsontext.Value, key string) ([]member, error) {
	list := rows(v)
	names := make([]string, len(list))
	for i, row := range list {
		var r struct {
			ID   jsontext.Value `json:"id"`
			Name string         `json:"name"`
		}
		_ = json.Unmarshal(row, &r) // a name of another type is none
		names[i] = cmp.Or(strings.Trim(string(r.ID), `"`), r.Name)
	}
	if slices.Contains(names, "") || len(slices.Compact(slices.Sorted(slices.Values(names)))) < len(names) {
		for i := range names {
			names[i] = strconv.Itoa(i + 1)
		}
	}
	order, err := json.Marshal(names)
	if err != nil {
		return nil, fmt.Errorf("read the answer: %w", err)
	}
	out := []member{{key, order}}
	for i, row := range list {
		sub, err := flat(row, key+"."+names[i]+".", true)
		if err != nil {
			return nil, err
		}
		out = append(out, sub...)
	}
	return out, nil
}

// rows are the objects v lists; nil for anything else.
func rows(v jsontext.Value) []jsontext.Value {
	var items []jsontext.Value
	if v.Kind() != '[' || json.Unmarshal(v, &items) != nil || len(items) == 0 || items[0].Kind() != '{' {
		return nil
	}
	return items
}

// textOf is a value in words: a list by commas, "-" for nothing.
func textOf(v jsontext.Value) string {
	var s string
	var items []jsontext.Value
	switch {
	case v.Kind() == 'n':
		return "-"
	case json.Unmarshal(v, &s) == nil:
		return cmp.Or(s, "-")
	case rows(v) == nil && json.Unmarshal(v, &items) == nil:
		texts := make([]string, len(items))
		for i, item := range items {
			texts[i] = textOf(item)
		}
		return cmp.Or(strings.Join(texts, ", "), "-")
	}
	return string(v)
}

// print writes an answer: a line for each value, a table for each list of objects. For an edit, before
// being what it read, it writes only what changed, the version aside.
func (c *client) print(cmd *Command, before, answer []byte) error {
	after, err := printed(cmd, answer)
	if err != nil {
		return err
	}
	var page struct {
		Next string `json:"next"`
	}
	if json.Unmarshal(answer, &page) == nil && page.Next != "" {
		c.note += "more: --before " + page.Next + "\n"
	}
	if before == nil {
		c.out.WriteString(strings.Join(after, ""))
		return nil
	}
	old, err := printed(cmd, before)
	if err != nil {
		return err
	}
	var changes string
	for _, text := range old {
		if !slices.Contains(after, text) {
			changes += "- " + text
		}
	}
	for _, text := range after {
		if !slices.Contains(old, text) {
			changes += "+ " + text
		}
	}
	c.out.WriteString(cmp.Or(changes, "unchanged\n"))
	return nil
}

// printed are an answer's values as print writes them, for an edit without the version.
func printed(cmd *Command, answer []byte) ([]string, error) {
	values, err := flat(answer, "", cmd.Read != "")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range values {
		field := func(f Field) bool { return !f.Base && f.Name == m.name } // its own version, as an emoji's name
		if slices.ContainsFunc(cmd.Fields, func(f Field) bool { return f.Base && f.From == m.name }) && !slices.ContainsFunc(cmd.Fields, field) {
			continue
		}
		name := strings.ReplaceAll(visible(m.name), "\n", `\n`) // a row's may be a member's text
		text := name + ": " + strings.ReplaceAll(visible(textOf(m.value)), "\n", "\n  ") + "\n"
		if list := rows(m.value); list != nil {
			table, err := tableOf(list)
			if err != nil {
				return nil, err
			}
			text = name + ":\n" + table
		}
		out = append(out, text)
	}
	return out, nil
}

// maxCell is how many characters of a value a table shows; show and --json have it whole.
const maxCell = 40

// tableOf has a line for each row; a column with nothing in it is left out.
func tableOf(list []jsontext.Value) (string, error) {
	var columns []string
	cells := make([]map[string]string, len(list))
	for i, row := range list {
		values, err := flat(row, "", false)
		if err != nil {
			return "", err
		}
		cells[i] = map[string]string{}
		for _, m := range values {
			text := oneLine(textOf(m.value))
			if cells[i][m.name] = text; text != "-" && !slices.Contains(columns, m.name) {
				columns = append(columns, m.name)
			}
		}
	}
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	writeRow(w, columns)
	for _, row := range cells {
		line := make([]string, len(columns))
		for i, name := range columns {
			line[i] = cmp.Or(row[name], "-")
		}
		writeRow(w, line)
	}
	_ = w.Flush() // a strings.Builder takes everything
	return b.String(), nil
}

func writeRow(w io.Writer, cells []string) {
	_, _ = io.WriteString(w, strings.Join(cells, "\t")+"\n") // Flush reports it
}

// visible is s with what a terminal would act on or hide written out as in JSON (\u001b), line ends aside:
// members write these texts.
func visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || unicode.IsPrint(r) {
			b.WriteRune(r)
			continue
		}
		for _, unit := range utf16.Encode([]rune{r}) {
			fmt.Fprintf(&b, `\u%04x`, unit)
		}
	}
	return b.String()
}

// oneLine is s visible, on one line of at most maxCell characters.
func oneLine(s string) string {
	rs := []rune(strings.ReplaceAll(visible(s), "\n", `\n`))
	if len(rs) > maxCell {
		return string(rs[:maxCell-1]) + "…"
	}
	return string(rs)
}

// usageOf is the command's usage in a line.
func usageOf(cmd *Command) string {
	text := strings.Join(cmd.Words, " ")
	for _, a := range cmd.Args {
		text += " <" + a.Name + ">"
	}
	flags := flagsOf(cmd.Fields)
	if lone := loneField(flags); lone != nil {
		text += " <" + lone.names()[0] + ">"
	} else if len(flags) > 0 {
		text += " [flags]"
	}
	if cmd.Confirm {
		text += " --yes"
	}
	if cmd.Upload > 0 {
		text += " < file"
	}
	return text
}

// helpOf is the command's help: its usage, the API's comment and every flag.
func helpOf(cmd *Command) string {
	var b strings.Builder
	b.WriteString("usage: " + usageOf(cmd) + "\n")
	if cmd.Help != "" {
		b.WriteString(cmd.Method + ": " + cmd.Help + "\n")
	}
	if cmd.Method == http.MethodGet {
		b.WriteString("flags: --json, --by <user ID>, and the filters above\n")
		return b.String()
	}
	b.WriteString("flags: --json, --by <user ID>\n")
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	for _, f := range flagsOf(cmd.Fields) {
		writeRow(w, []string{"  --" + f.names()[0], kindOf(f.field), describe(cmd, f.field)})
	}
	_ = w.Flush() // a strings.Builder takes everything
	return b.String()
}

func kindOf(f *Field) string {
	text := string(f.Kind)
	if f.List {
		text += ",..."
	}
	if f.Null {
		text += " or null"
	}
	return text
}

// describe is what a flag's line says of its field.
func describe(cmd *Command, f *Field) string {
	var parts []string
	if f.Kind == KindSecret {
		parts = append(parts, "Only as -, from standard input.")
	}
	if len(f.Values) > 0 {
		parts = append(parts, strings.Join(f.Values, ", ")+".")
	}
	if cmd.Read == "" && f.Default != "" {
		parts = append(parts, "Default "+f.Default+".")
	} else if cmd.Read == "" && f.needed() {
		parts = append(parts, "Needed.")
	}
	return strings.TrimSpace(strings.Join(append(parts, f.Help), " "))
}
