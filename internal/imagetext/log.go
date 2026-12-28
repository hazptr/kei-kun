package imagetext

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// What is read of a text file: an app's crash log starts with a few lines about the app and the error with
// its stack. The device's log after it holds errors that have nothing to do with the crash.
const (
	maxLogBytes = 16 << 10
	maxLogChars = 4000 // a message's length: what a rule reads of any text
	// logMarker starts the line the device's log begins with (Android's logcat).
	logMarker = "--------- beginning of"
)

// ParseLog is the text at the start of file, a text file or its first maxLogBytes: the lines before the
// device's log, their first 4,000 characters, none when the file starts with that log. False for a file
// whose bytes before it aren't UTF-8 text.
func ParseLog(file []byte) (Text, bool) {
	isCut := len(file) >= maxLogBytes
	file = bytes.TrimPrefix(file[:min(len(file), maxLogBytes)], []byte("\ufeff"))
	if at := markerAt(file); at >= 0 {
		file = file[:at] // what follows may hold any bytes
	} else if isCut {
		file = wholeChars(file)
	}
	if !utf8.Valid(file) || bytes.IndexByte(file, 0) >= 0 {
		return Text{}, false
	}
	chars := []rune(string(file))
	var lines []Line
	for l := range strings.SplitSeq(string(chars[:min(len(chars), maxLogChars)]), "\n") {
		lines = append(lines, Line{Text: l, Confidence: 1})
	}
	return Text{Lines: cleaned(lines)}, true
}

// markerAt is where the first line starting with logMarker starts, -1 for none.
func markerAt(file []byte) int {
	if bytes.HasPrefix(file, []byte(logMarker)) {
		return 0
	}
	at := bytes.Index(file, []byte("\n"+logMarker))
	if at < 0 {
		return -1
	}
	return at + 1
}

// wholeChars is b without a last character that was cut.
func wholeChars(b []byte) []byte {
	for i := len(b) - 1; i >= max(0, len(b)-utf8.UTFMax); i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return b[:i]
			}
			break
		}
	}
	return b
}
