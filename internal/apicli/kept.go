package apicli

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// notKept are the flags of what the request body sent and the answer, the thing as saved, hasn't: the API
// drops parts that show nothing without another, such as a footer's icon without its text.
func notKept(fields []Field, body any, answer []byte) []string {
	data, err := json.Marshal(body)
	var sent, saved map[string]any
	if err != nil || json.Unmarshal(data, &sent) != nil || json.Unmarshal(answer, &saved) != nil {
		return nil // no body; the answer was read before
	}
	return lostOf(fields, sent, saved)
}

func lostOf(fields []Field, sent, saved map[string]any) []string {
	var out []string
	for i := range fields {
		f := &fields[i]
		v, ok := sent[f.Name]
		sub, _ := v.(map[string]any)
		switch {
		case !ok || f.Base:
		case f.From != "" && f.List && f.Kind != KindText && fewer(v, saved[f.From]):
			out = append(out, kebab(f.Name))
		case f.From != "" && f.Kind == KindGroup:
			out = append(out, lost("", v, saved[f.From])...)
		case f.From != "":
			out = append(out, lost(kebab(f.Name), v, saved[f.From])...)
		default:
			out = append(out, lostOf(f.Fields, sub, saved)...)
		}
	}
	return out
}

// fewer reports whether an ID or number of the list sent isn't in got.
func fewer(sent, got any) bool {
	want, _ := sent.([]any)
	have, _ := got.([]any)
	return slices.ContainsFunc(want, func(v any) bool { return !slices.Contains(have, v) })
}

// lost is at for each value in sent that isn't empty and is empty in got. The API may tidy a value (white space,
// "60m" as "1h") but alters none, so only what is gone counts.
func lost(at string, sent, got any) []string {
	if v, ok := sent.(map[string]any); ok {
		out := make([]string, 0, len(v))
		g, _ := got.(map[string]any)
		for _, k := range slices.Sorted(maps.Keys(v)) {
			out = append(out, lost(strings.TrimPrefix(at+"-"+kebab(k), "-"), v[k], g[k])...)
		}
		return out
	}
	if empty(sent) || !empty(got) {
		return nil
	}
	return []string{at}
}

// whole is the error of a change that isn't done as it was given, though the bot took it.
func whole(cmd *Command, l *line, body any, answer []byte) error {
	if lost := notKept(cmd.Fields, body, answer); len(lost) > 0 {
		return fmt.Errorf("not kept: --%s (the rest is saved)", strings.Join(lost, ", --"))
	}
	if slices.ContainsFunc(l.set, given.dryRun) {
		return nil
	}
	return undone(cmd, answer)
}

// undone is the error of what the answer says a change didn't do, "left out: conflicts: 2".
func undone(cmd *Command, answer []byte) error {
	var got map[string]jsontext.Value
	if len(cmd.Undone) == 0 {
		return nil
	}
	if err := json.Unmarshal(answer, &got); err != nil {
		return fmt.Errorf("read the answer: %w", err)
	}
	var texts []string
	last := ""
	for _, u := range cmd.Undone {
		for _, v := range u.in(got) {
			text := textOf(v)
			if text == "0" || text == "-" || text == "" || len(u.Only) > 0 && !slices.Contains(u.Only, text) { // a count or a list
				continue
			}
			text = u.Path[len(u.Path)-1] + ": " + oneLine(text)
			if u.Says != last {
				text, last = u.Says+": "+text, u.Says
			}
			if !slices.Contains(texts, text) {
				texts = append(texts, text)
			}
		}
	}
	switch {
	case texts == nil:
		return nil
	case last == "left out":
		texts[len(texts)-1] += " (the rest is done)"
	}
	return errors.New(strings.Join(texts, "; "))
}

// in are u's values in the answer got: one, or one for each row of its list.
func (u *Undone) in(got map[string]jsontext.Value) []jsontext.Value {
	if len(u.Path) == 1 {
		return []jsontext.Value{got[u.Path[0]]}
	}
	var rows []map[string]jsontext.Value
	_ = json.Unmarshal(got[u.Path[0]], &rows) // the type's own rows
	out := make([]jsontext.Value, len(rows))
	for i := range rows {
		out[i] = rows[i][u.Path[1]]
	}
	return out
}

func empty(v any) bool {
	list, isList := v.([]any)
	return v == nil || v == "" || v == false || v == 0.0 || isList && len(list) == 0
}
