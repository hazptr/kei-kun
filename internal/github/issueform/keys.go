package issueform

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
)

// Kept is an answer by names that outlive a change of the form: Picked are option keys.
type Kept struct {
	Text   string   `json:"text,omitempty"`
	Picked []string `json:"picked,omitempty"`
}

// Keys names f's elements, in order, each differently: by its id, else its label. A form that was
// changed gives the elements it kept the same names.
func (f *Form) Keys() []string {
	names := make([]string, len(f.Elements))
	for i := range f.Elements {
		names[i] = "label\x00" + f.Elements[i].Label
		if id := f.Elements[i].ID; id != "" {
			names[i] = "id\x00" + id
		}
	}
	return keys(names)
}

// OptionKeys names e's options, in order, each differently.
func (e *Element) OptionKeys() []string {
	names := make([]string, len(e.Options))
	for i := range e.Options {
		names[i] = e.Options[i].Label
	}
	return keys(names)
}

// keys shortens names; one that comes again gets a number.
func keys(names []string) []string {
	out := make([]string, len(names))
	seen := make(map[string]int, len(names))
	for i, n := range names {
		h := sha256.Sum256([]byte(n))
		k := hex.EncodeToString(h[:8])
		seen[k]++
		if seen[k] > 1 {
			k += "." + strconv.Itoa(seen[k])
		}
		out[i] = k
	}
	return out
}

// Answers are the answers kept has for f, by element; what f no longer has is left out.
func (f *Form) Answers(kept map[string]Kept) []Answer {
	out := make([]Answer, len(f.Elements))
	for i, key := range f.Keys() {
		k := kept[key]
		out[i].Text = k.Text
		for n, o := range f.Elements[i].OptionKeys() {
			if slices.Contains(k.Picked, o) {
				out[i].Picked = append(out[i].Picked, n)
			}
		}
	}
	return out
}
