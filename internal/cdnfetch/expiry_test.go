package cdnfetch

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLinkExpiry(t *testing.T) {
	t.Parallel()
	ex := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	hex := fmt.Sprintf("%x", ex.Unix())
	tests := []struct {
		name, url string
		want      *time.Time
	}{
		{"signed", "https://cdn.discordapp.com/attachments/1/2/a.png?ex=" + hex + "&is=1&hm=ab", &ex},
		{"upper case hex", "https://cdn.discordapp.com/attachments/1/2/a.png?ex=" + strings.ToUpper(hex), &ex},
		{"unsigned", "https://cdn.discordapp.com/attachments/1/2/a.png", nil},
		{"empty ex", "https://cdn.discordapp.com/a.png?ex=", nil},
		{"not hex", "https://cdn.discordapp.com/a.png?ex=zz", nil},
		{"zero", "https://cdn.discordapp.com/a.png?ex=0", nil},
		{"a year ahead", fmt.Sprintf("https://cdn.discordapp.com/a.png?ex=%x", ex.Add(365*24*time.Hour-time.Hour).Unix()), new(ex.Add(365*24*time.Hour - time.Hour))},
		{"past a year ahead", fmt.Sprintf("https://cdn.discordapp.com/a.png?ex=%x", ex.Add(365*24*time.Hour).Unix()), nil},
		{"year 36812", "https://cdn.discordapp.com/a.png?ex=ffffffffff", nil},
		{"negative", "https://cdn.discordapp.com/a.png?ex=-1", nil},
		{"too long", "https://cdn.discordapp.com/a.png?ex=11111111111111111", nil},
		{"bad URL", "://x?ex=" + hex, nil},
		{"empty", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := LinkExpiry(tt.url, ex.Add(-time.Hour))
			if (got == nil) != (tt.want == nil) || (got != nil && !got.Equal(*tt.want)) {
				t.Errorf("LinkExpiry(%q) = %v, want %v", tt.url, got, tt.want)
			}
		})
	}
}
