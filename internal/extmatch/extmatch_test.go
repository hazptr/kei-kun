package extmatch

import (
	"slices"
	"testing"
)

func TestNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		pkgName string
		sources []string
		want    []string
	}{
		{"name and sources", "Example Scans", []string{"Example Scans", "Sample Comics"}, []string{"Example Scans", "Sample Comics"}},
		{"app prefix", "Exampleapp: Example Scans", nil, []string{"Example Scans"}},
		{"app prefix, source alike", "Exampleapp: Example Scans", []string{"example scans"}, []string{"Example Scans"}},
		{"first colon only", "Exampleapp: Example: Two", nil, []string{"Example: Two"}},
		{"colon without space", "Re:Example", nil, []string{"Re:Example"}},
		{"alike after normalising", "EXAMPLE scans", []string{"example-scans", "Ｅｘａｍｐｌｅ Ｓｃａｎｓ"}, []string{"EXAMPLE scans"}},
		{"joined form is another name", "Example Scans", []string{"ExampleScans"}, []string{"Example Scans", "ExampleScans"}},
		{"no words left out", "!!!", []string{"", "Sample"}, []string{"Sample"}},
		{"empty after prefix", "Exampleapp: ", []string{"Sample"}, []string{"Sample"}},
		{"no words after prefix", "Exampleapp: !!!", nil, []string{}},
		{"no-break space after colon", "Exampleapp:\u00a0Example Scans", nil, []string{"Example Scans"}},
		{"later colon with space", "Re:Example: Scans", nil, []string{"Scans"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Names(tt.pkgName, tt.sources); !slices.Equal(got, tt.want) {
				t.Errorf("Names(%q, %q) = %q, want %q", tt.pkgName, tt.sources, got, tt.want)
			}
		})
	}
}

func TestNormalize(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, in, want string
	}{
		{"case and punctuation", "  Example-SCANS!! ", "example scans"},
		{"full width", "Ｅｘａｍｐｌｅ　Ｓｃａｎｓ１２", "example scans12"},
		{"decomposed accent", "Cafe\u0301 Noir", "cafe noir"},
		{"composed accent", "CAFÉ NOIR", "cafe noir"},
		{"no accent", "Cafe Noir", "cafe noir"},
		{"Turkish dotted capital", "İZMİR", "izmir"},
		{"Turkish lower case", "izmir", "izmir"},
		{"Greek all caps", "ΚΑΦΈΣ", "καφεσ"},
		{"Greek accented, final sigma", "καφές", "καφεσ"},
		{"Cyrillic", "Ёжик", "ежик"},
		{"fold beyond lower case", "STRAẞE Comics", "strasse comics"},
		{"other scripts keep marks", "हिन्दी कॉमिक", "हिन्दी कॉमिक"},
		{"mark doesn't start a word", "x \u0941abcd", "x abcd"},
		{"zero-width space removed", "Exam\u200bple", "example"},
		{"joiners removed", "Exam\u200dple Sam\u200cple", "example sample"},
		{"variation selectors removed", "Exam\ufe0fple\U000E0100 Sam\u034fple", "example sample"},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Normalize(tt.in); got != tt.want {
				t.Errorf("Normalize(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
