package issueform

import (
	"reflect"
	"slices"
	"testing"
)

func parsed(tb testing.TB, src string) *Form {
	tb.Helper()
	f, err := Parse(src)
	if err != nil {
		tb.Fatal(err)
	}
	return f
}

// TestAnswersOutliveForm: answers follow their element through a changed form, by its id, else its
// label; one that is gone or an option that is gone is left out.
func TestAnswersOutliveForm(t *testing.T) {
	t.Parallel()
	const box = "  - type: checkboxes\n    attributes:\n      label: Checks\n      options:\n"
	was := parsed(t, form(
		"  - type: input\n    id: version\n    attributes:\n      label: Version\n"+
			element("textarea", "label: Steps")+element("textarea", "label: Gone")+
			box+"        - label: One\n        - label: Two\n"))
	kept := map[string]Kept{}
	keys := was.Keys()
	for i, text := range []string{"1.2", "press", "bye", ""} {
		kept[keys[i]] = Kept{Text: text}
	}
	options := was.Elements[3].OptionKeys()
	kept[keys[3]] = Kept{Picked: options}

	now := parsed(t, form(
		box+"        - label: Two\n        - label: Three\n"+element("input", "label: New")+element("textarea", "label: Steps")+
			"  - type: input\n    id: version\n    attributes:\n      label: App version\n"))
	want := []Answer{{Picked: []int{0}}, {}, {Text: "press"}, {Text: "1.2"}}
	if got := now.Answers(kept); !reflect.DeepEqual(got, want) {
		t.Errorf("answers %+v, want %+v", got, want)
	}
}

// TestKeysDiffer: elements and options of the same name don't share an answer.
func TestKeysDiffer(t *testing.T) {
	t.Parallel()
	got := keys([]string{"a", "b", "a", "a"})
	if len(got) != 4 || got[0] == got[1] || got[2] != got[0]+".2" || got[3] != got[0]+".3" {
		t.Errorf("keys %q", got)
	}
	// An id that reads like another element's label is another name.
	f := parsed(t, form(element("input", "label: version")+"  - type: input\n    id: version\n    attributes:\n      label: Other\n"))
	if k := f.Keys(); len(slices.Compact(k)) != 2 {
		t.Errorf("keys %q", k)
	}
}
