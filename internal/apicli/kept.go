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
	if left := undone(cmd, answer); len(left) > 0 && !slices.ContainsFunc(l.set, given.dryRun) {
		text := cmd.Says + ": " + strings.Join(left, "; ")
		if cmd.Says == "left out" {
			text += " (the rest is done)"
		}
		return errors.New(text)
	}
	return nil
}

// undone is what the answer says a change didn't do, "conflicts: 2".
func undone(cmd *Command, answer []byte) []string {
	var got map[string]jsontext.Value
	if len(cmd.Undone) == 0 || json.Unmarshal(answer, &got) != nil {
		return nil // the answer was read before
	}
	var out []string
	for _, name := range cmd.Undone {
		if text := textOf(got[name]); text != "0" && text != "-" { // a count or a list
			out = append(out, name+": "+oneLine(text))
		}
	}
	return out
}

func empty(v any) bool {
	list, isList := v.([]any)
	return v == nil || v == "" || v == false || v == 0.0 || isList && len(list) == 0
}
