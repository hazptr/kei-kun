package ghhttp

import (
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		in   string
		want time.Duration
	}{
		{"", 0},
		{"30", 30 * time.Second},
		{"99999999999999999999", MaxWait},
		{now.Add(time.Minute).Format(http.TimeFormat), time.Minute},
		{now.Add(-time.Minute).Format(http.TimeFormat), 0},
		{"soon", 0},
	}
	for _, tt := range tests {
		if got := RetryAfter(tt.in, now); got != tt.want {
			t.Errorf("RetryAfter(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestLimited(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	reset := func(d time.Duration) string { return strconv.FormatInt(now.Add(d).Unix(), 10) }
	tests := []struct {
		name                     string
		retry, remaining, resets string
		want                     time.Duration
		limited                  bool
	}{
		{name: "plain refusal", remaining: "4999", resets: reset(time.Minute)},
		{name: "retry-after", retry: "30", want: 30 * time.Second, limited: true},
		{name: "retry-after over an hour", retry: "7200", want: MaxWait, limited: true},
		{name: "none remaining", remaining: "0", resets: reset(10 * time.Minute), want: 10 * time.Minute, limited: true},
		{name: "reset already past", remaining: "0", resets: reset(-time.Minute), want: time.Minute, limited: true},
		{name: "reset far away", remaining: "0", resets: reset(5 * time.Hour), want: MaxWait, limited: true},
		{name: "no reset", remaining: "0"},
	}
	for _, tt := range tests {
		h := http.Header{}
		h.Set("Retry-After", tt.retry)
		h.Set("X-RateLimit-Remaining", tt.remaining)
		h.Set("X-RateLimit-Reset", tt.resets)
		until, ok := Limited(h, now)
		if ok != tt.limited || (ok && until.Sub(now) != tt.want) {
			t.Errorf("%s: got %v, %v; want %v, %v", tt.name, until.Sub(now), ok, tt.want, tt.limited)
		}
	}
}

func TestNamesLimit(t *testing.T) {
	t.Parallel()
	for message, want := range map[string]bool{
		"You have exceeded a secondary rate limit.": true,
		"API Rate Limit exceeded":                   true,
		"Repository access blocked":                 false,
		"":                                          false,
	} {
		if got := NamesLimit(message); got != want {
			t.Errorf("NamesLimit(%q) = %v", message, got)
		}
	}
}

func TestNextWait(t *testing.T) {
	t.Parallel()
	for last, want := range map[time.Duration]time.Duration{
		0: MinWait, time.Minute: 2 * time.Minute, 16 * time.Minute: 32 * time.Minute, 32 * time.Minute: MaxWait, MaxWait: MaxWait,
	} {
		if got := NextWait(last); got != want {
			t.Errorf("NextWait(%v) = %v, want %v", last, got, want)
		}
	}
}

// TestPages pins the links to GitHub's pages.
func TestPages(t *testing.T) {
	t.Parallel()
	for got, want := range map[string]string{
		PullURL("example-org/app", 12):         "https://github.com/example-org/app/pull/12",
		CommitURL("example-org/app", "abc"):    "https://github.com/example-org/app/commit/abc",
		CommitsURL("example-org/app", "src/x"): "https://github.com/example-org/app/commits/HEAD/src/x",
	} {
		if got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}
