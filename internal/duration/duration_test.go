package duration_test

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/duration"
)

func TestParse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in   string
		want time.Duration
	}{
		{"0", 0},
		{"-0", 0},
		{"30s", 30 * time.Second},
		{"1h30m", 90 * time.Minute},
		{"1.5h", 90 * time.Minute},
		{".5m", 30 * time.Second},
		{"1d", duration.Day},
		{"1w", duration.Week},
		{"1w2d", 9 * duration.Day},
		{"1d12h", 36 * time.Hour},
		{"2w1h30m", 2*duration.Week + 90*time.Minute},
		{"1.5d", 36 * time.Hour},
		{"+1d", duration.Day},
		{"-1d", -duration.Day},
		{"1h1h", 2 * time.Hour},
		{"1ms500us", 1500 * time.Microsecond},
		{"1µs", time.Microsecond},
		{"15250w1d23h47m16s854ms775us807ns", math.MaxInt64},
		{"-15250w1d23h47m16s854ms775us808ns", math.MinInt64},
		{"106751d", 106751 * duration.Day},
		{"15250w", 15250 * duration.Week},
		{"0d", 0},
		{"-0w", 0},
		{"0.1d", 144 * time.Minute},
	}
	for _, tt := range tests {
		if got, err := duration.Parse(tt.in); err != nil || got != tt.want {
			t.Errorf("duration.Parse(%q) = %v, %v; want %v", tt.in, got, err, tt.want)
		}
	}
	for _, in := range []string{
		"", "-", "d", "1", "00", "1y", "1 d", "1d ", "1D", "1W", "--1d", "1d-1h", ".d", "1..5d",
		"15250w2d", "15250w1d23h47m16s854ms775us808ns", "9223372036854775808ns", "99999999999999999999w",
		"106752d", "15251w", "-+1d", "+-1d", "-1d-1d", "1d+1h", "d1", "1dw", "1hd",
	} {
		if got, err := duration.Parse(in); err == nil {
			t.Errorf("duration.Parse(%q) = %v, want an error", in, got)
		}
	}
}

// TestParseDurationGoSyntax: every duration time.ParseDuration reads, ParseDuration reads the
// same, so stored and env values written in Go's form keep their meaning.
func TestParseGoSyntax(t *testing.T) {
	t.Parallel()
	for _, in := range []string{
		"0", "0s", "1ns", "1us", "1μs", "1ms", "1.5s", "90s", "2m0s", "1h0m0s", "168h0m0s",
		"671h59m0s", "-1.5h", "1h2m3.004005006s", "2562047h47m16.854775807s",
		"-2562047h47m16.854775808s", "-9223372036854775808ns", "+5m", "-0", ".5s",
	} {
		want, err := time.ParseDuration(in)
		if err != nil {
			t.Fatalf("time.ParseDuration(%q): %v", in, err)
		}
		if got, err := duration.Parse(in); err != nil || got != want {
			t.Errorf("duration.Parse(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
}

func TestFormat(t *testing.T) {
	t.Parallel()
	tests := []struct {
		d    time.Duration
		want string
	}{
		{0, "0"},
		{30 * time.Second, "30s"},
		{90 * time.Minute, "1h30m"},
		{time.Hour, "1h"},
		{24 * time.Hour, "1d"},
		{36 * time.Hour, "1d12h"},
		{duration.Week, "1w"},
		{8 * duration.Day, "8d"},
		{2*duration.Week + time.Hour, "2w1h"},
		{28*duration.Day - time.Minute, "27d23h59m"},
		{1500 * time.Millisecond, "1s500ms"},
		{time.Nanosecond, "1ns"},
		{-90 * time.Minute, "-1h30m"},
		{math.MaxInt64, "106751d23h47m16s854ms775us807ns"},
		{math.MinInt64, "-106751d23h47m16s854ms775us808ns"},
	}
	for _, tt := range tests {
		if got := duration.Format(tt.d); got != tt.want {
			t.Errorf("duration.Format(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
}

// TestFormatDurationRoundTrip: ParseDuration reads FormatDuration's text back exactly.
func TestFormatRoundTrip(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	for range 10000 {
		d := time.Duration(r.Int64())
		if r.IntN(2) == 0 {
			d = -d
		}
		// Whole units too, where weeks and days show.
		for _, v := range []time.Duration{d, d.Truncate(time.Hour), d.Truncate(duration.Day), d % duration.Week} {
			text := duration.Format(v)
			if got, err := duration.Parse(text); err != nil || got != v {
				t.Fatalf("%v -> %q -> %v, %v", v, text, got, err)
			}
		}
	}
}

// TestParts: the two largest non-zero units, truncated, at each unit's boundary; milliseconds
// only under a second; days stay days.
func TestParts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		d    time.Duration
		want []duration.Part
	}{
		{0, nil},
		{-time.Hour, nil},
		{999 * time.Microsecond, nil},
		{time.Millisecond, []duration.Part{{duration.Milliseconds, 1}}},
		{999*time.Millisecond + 999*time.Microsecond, []duration.Part{{duration.Milliseconds, 999}}},
		{time.Second, []duration.Part{{duration.Seconds, 1}}},
		{time.Second + time.Millisecond, []duration.Part{{duration.Seconds, 1}}},
		{12*time.Second + 345*time.Millisecond, []duration.Part{{duration.Seconds, 12}}},
		{59*time.Second + 999*time.Millisecond, []duration.Part{{duration.Seconds, 59}}},
		{time.Hour + 5*time.Millisecond, []duration.Part{{duration.Hours, 1}}},
		{time.Minute, []duration.Part{{duration.Minutes, 1}}},
		{time.Hour + 30*time.Second + 5*time.Millisecond, []duration.Part{{duration.Hours, 1}, {duration.Seconds, 30}}},
		{23*time.Hour + 59*time.Minute + 59*time.Second, []duration.Part{{duration.Hours, 23}, {duration.Minutes, 59}}},
		{duration.Day, []duration.Part{{duration.Days, 1}}},
		{duration.Day + 5*time.Minute, []duration.Part{{duration.Days, 1}, {duration.Minutes, 5}}},
		{2*duration.Week + 12*time.Hour, []duration.Part{{duration.Days, 14}, {duration.Hours, 12}}},
		{duration.MaxTimeout, []duration.Part{{duration.Days, 27}, {duration.Hours, 23}}},
	}
	for _, tt := range tests {
		if got := duration.Parts(tt.d); !slices.Equal(got, tt.want) {
			t.Errorf("duration.Parts(%s) = %v, want %v", tt.d, got, tt.want)
		}
	}
}
