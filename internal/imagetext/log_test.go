package imagetext

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

const (
	logHead = "App version: 1.4.0 (abc1234, 17, 2026-11-02T10:00Z)\nAndroid version: 16 (SDK 36)\nDevice name: Example One\n\n"
	logErr  = "java.lang.IllegalStateException: Reader page missing\n\tat a.b.c.d(Unknown Source:12)\n\tat a.b.e.f(SourceFile:3)\n"
	logcat  = "--------- beginning of main\n11-02 10:00:01.123  1000  1000 E Example Scans: HTTP error 403\n"
)

// crashLog is a crash log as an app shares it, its device log filled up to size bytes.
func crashLog(size int) []byte {
	s := logHead + logErr + "\n"
	for len(s) < size {
		s += logcat
	}
	return []byte(s)
}

func textOf(t Text) string {
	lines := make([]string, len(t.Lines))
	for i, l := range t.Lines {
		lines[i] = l.Text
	}
	return strings.Join(lines, "\n")
}

func TestParseLog(t *testing.T) {
	t.Parallel()
	plain := strings.ReplaceAll(logHead, "\n\n", "\n") + strings.ReplaceAll(strings.TrimSpace(logErr), "\t", "")
	pad := func(n int, end string) []byte { return append(bytes.Repeat([]byte("\n"), n-len(end)), end...) }
	for _, tt := range []struct {
		name string
		file []byte
		want string
		ok   bool
	}{
		{"a crash log", crashLog(14 << 10), plain, true},
		{"over 16 KiB", crashLog(200 << 10), plain, true},
		{"CRLF", bytes.ReplaceAll(crashLog(1<<10), []byte("\n"), []byte("\r\n")), plain, true},
		{"a byte order mark", append([]byte("\ufeff"), crashLog(1<<10)...), plain, true},
		{"no marker", []byte("just\n\n a message "), "just\na message", true},
		{"the marker within a line", []byte("see " + logcat), "see " + strings.ReplaceAll(strings.TrimSpace(logcat), "\t", " "), true},
		{"starts with the marker", []byte(logcat), "", true},
		{"starts with a mark and the marker", []byte("\ufeff" + logcat), "", true},
		{"empty", nil, "", true},
		{"a tab within a line", []byte("a\tb"), "a b", true},
		{"invalid bytes after the marker", append(crashLog(1<<10), 0xff, 0, 0xfe), plain, true},
		{"invalid bytes before it", []byte("a\xff\n" + logcat), "", false},
		{"NUL before it", []byte("a\x00\n" + logcat), "", false},
		{"a PNG", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), "", false},
		{"UTF-16", []byte("\xff\xfea\x00b\x00"), "", false},
		// The last character starts within the 16 KiB and ends after it.
		{"cut character", pad(maxLogBytes+1, "é"), "", true},
		{"cut character, prefix only", pad(maxLogBytes+1, "é")[:maxLogBytes], "", true},
		{"whole last character", pad(maxLogBytes, "é"), "", true},
		{"a short file's half character", []byte("abc\xc3"), "", false},
		{"invalid at the cut", pad(maxLogBytes, "\xff"), "", false},
	} {
		text, ok := ParseLog(tt.file)
		if got := textOf(text); ok != tt.ok || got != tt.want {
			t.Errorf("%s: %q, %v; want %q, %v", tt.name, got, ok, tt.want, tt.ok)
		}
		for _, l := range text.Lines {
			if l.Confidence != 1 {
				t.Errorf("%s: %q with confidence %v", tt.name, l.Text, l.Confidence)
			}
		}
	}
}

// TestParseLogCharacters: 4,000 characters are read, however many bytes they take.
func TestParseLogCharacters(t *testing.T) {
	t.Parallel()
	for _, c := range []string{"a", "한", "😀"} {
		text, ok := ParseLog([]byte(strings.Repeat(c, 6000)))
		if n := utf8.RuneCountInString(textOf(text)); !ok || n != 4000 {
			t.Errorf("%s: %d characters, %v", c, n, ok)
		}
	}
}

func FuzzParseLog(f *testing.F) {
	f.Add(crashLog(1 << 10))
	f.Add([]byte("\ufeff\xc3"))
	f.Fuzz(func(t *testing.T, file []byte) {
		text, ok := ParseLog(file)
		got := textOf(text)
		if !ok && got != "" || !utf8.ValidString(got) || utf8.RuneCountInString(got) > maxLogChars || strings.HasPrefix(got, logMarker) && ok && markerAt(file) == 0 {
			t.Errorf("%q, %v", got, ok)
		}
	})
}
