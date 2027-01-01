package extindex

import "testing"

func TestParseChoice(t *testing.T) {
	t.Parallel()
	for v, want := range map[string]bool{
		"id:1": true, "id:9223372036854775807": true, "id:9223372036854775808": false, "id:0": false, "id:012": false,
		"": false, "id:": false, "id:12a": false, "id:-1": false, "id:12345678901234567890": false, "1": false,
		"ID:1": false, "xid:1": false,
	} {
		if _, ok := ParseChoice(v); ok != want {
			t.Errorf("ParseChoice(%q) ok = %v, want %v", v, ok, want)
		}
	}
}
