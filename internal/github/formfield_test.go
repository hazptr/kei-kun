package github

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFormValue(t *testing.T) {
	t.Parallel()
	ext := []string{"Extension name"}
	tests := []struct {
		name   string
		body   string
		labels []string
		want   string
	}{
		{"no labels", "### Extension name\n\nExample Scans", nil, ""},
		{"empty body", "", ext, ""},
		{"plain", "### Extension name\n\nExample Scans\n\n### Version\n\n1.4", ext, "Example Scans"},
		{"to the end", "### Steps\n\nopen it\n\n### Extension name\n\nExample Scans\n", ext, "Example Scans"},
		{"no heading", "Example Scans is down", ext, ""},
		{"heading case folded", "### EXTENSION NAME\n\nExample Scans", ext, "Example Scans"},
		{"heading NFKC", "### Ｅｘｔｅｎｓｉｏｎ　ｎａｍｅ\n\nExample Scans", ext, "Example Scans"},
		{"label NFKC and folded", "### extension name\n\nExample Scans", []string{"ＥＸＴＥＮＳＩＯＮ NAME"}, "Example Scans"},
		{"heading trimmed", "###    Extension name   \n\nExample Scans", ext, "Example Scans"},
		{"sharp s folded", "### Straße\n\nExample", []string{"STRASSE"}, "Example"},
		{"four hashes not a heading", "#### Extension name\n\nExample Scans", ext, ""},
		{"no space not a heading", "###Extension name\n\nExample Scans", ext, ""},
		{"indented not a heading", " ### Extension name\n\nExample Scans", ext, ""},
		{"value up to the next heading", "### Extension name\n\nExample Scans\nsecond line\n### Other\n\nx", ext, "Example Scans second line"},
		{"#### inside the value", "### Extension name\n\nExample\n#### detail\n\n### Other", ext, "Example #### detail"},
		{"heading inside a fence ignored", "```\n### Extension name\n\nFake\n```\n### Extension name\n\nExample Scans", ext, "Example Scans"},
		{"tilde fence", "~~~\n### Extension name\nFake\n~~~\n### Extension name\n\nReal", ext, "Real"},
		{"other marker doesn't close", "```\n~~~\n### Extension name\nFake\n```\n### Extension name\nReal", ext, "Real"},
		{"indented fence", "   ```log\n### Extension name\nFake\n   ```\n### Extension name\nReal", ext, "Real"},
		{"### inside a fence in the value", "### Extension name\n\nExample\n```\n### Version\n```\nmore\n### Version\n1", ext, "Example ``` ### Version ``` more"},
		{"unclosed fence hides the rest", "```\n### Extension name\nExample", ext, ""},
		{"no response", "### Extension name\n\n_No response_\n\n### Version\n\n1", ext, ""},
		{"no response with more text", "### Extension name\n\n_No response_ really", ext, "_No response_ really"},
		{"empty answer", "### Extension name\n\n### Version\n1", ext, ""},
		{"CRLF", "### Extension name\r\n\r\nExample Scans\r\n\r\n### Version\r\n\r\n1", ext, "Example Scans"},
		{"lone CR", "### Extension name\r\rExample Scans\r### Version\r1", ext, "Example Scans"},
		{"first label wins", "### Source\n\nExample Source\n\n### Extension name\n\nExample Scans", []string{"Extension name", "Source"}, "Example Scans"},
		{"second label when the first is absent", "### Source\n\nExample Source", []string{"Extension name", "Source"}, "Example Source"},
		{
			"second label when the first is no response", "### Extension name\n\n_No response_\n### Source\n\nExample Source",
			[]string{"Extension name", "Source"},
			"",
		},
		{"first heading of a label", "### Extension name\n\nFirst\n### Extension name\n\nSecond", ext, "First"},
		{"control characters stripped", "### Extension name\n\nExample\x00\x07 Scans\tbeta", ext, "Example Scans beta"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := formValue(tt.body, tt.labels); got != tt.want {
				t.Errorf("formValue(%q) = %q, want %q", tt.body, got, tt.want)
			}
		})
	}
}

func TestFormValueCuts(t *testing.T) {
	t.Parallel()
	ext := []string{"Extension name"}
	t.Run("300 runes", func(t *testing.T) {
		t.Parallel()
		got := formValue("### Extension name\n\n"+strings.Repeat("é", 400), ext)
		if got != strings.Repeat("é", 300) {
			t.Errorf("value has %d runes, want 300", utf8.RuneCountInString(got))
		}
	})
	t.Run("64 KiB on a rune boundary", func(t *testing.T) {
		t.Parallel()
		// The heading's answer starts so that byte 65 536 falls inside a 3-byte rune.
		head := "### Extension name\n\n"
		pad := strings.Repeat("a", maxFormBody-len(head)-1)
		body := head + pad + "€€€"
		got := formValue(body, ext)
		if !utf8.ValidString(got) || strings.Contains(got, "€") || !strings.HasPrefix(got, "aaa") {
			t.Errorf("value not cut back to a rune boundary: %d bytes, valid %v", len(got), utf8.ValidString(got))
		}
	})
	t.Run("heading past 64 KiB not read", func(t *testing.T) {
		t.Parallel()
		body := strings.Repeat("x", maxFormBody) + "\n### Extension name\n\nExample"
		if got := formValue(body, ext); got != "" {
			t.Errorf("value = %q, want none", got)
		}
	})
}
