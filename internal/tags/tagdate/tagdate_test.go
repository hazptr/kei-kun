package tagdate_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/tags/tagdate"
)

// The formats themselves are tested with the dashboard's, in internal/tags (TestDates).

func TestTextIsUTC(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 31, 22, 30, 0, 0, time.FixedZone("", -3*60*60))
	for _, plain := range []bool{false, true} {
		if got, ok := tagdate.Text("D/MM/YYYY HH:mm", at, plain); !ok || got != "1/01/2027 01:30" {
			t.Errorf("plain %v: %q, %v", plain, got, ok)
		}
	}
	if got, ok := tagdate.Text("full", at, true); !ok || got != "Friday, 1 January 2027 01:30 UTC" {
		t.Errorf("full: %q, %v", got, ok)
	}
}

func TestFromStrftime(t *testing.T) {
	t.Parallel()
	for from, want := range map[string]string{
		"%Y-%m-%d":                     "YYYY-MM-DD",
		"%A, %-d %B %Y":                "dddd, D MMMM YYYY",
		"%d.%m.%y %H:%M":               "DD.MM.YY HH:mm",
		"%Y%m%d":                       "YYYYMMDD",
		"%b '%y":                       "MMM 'YY",
		"100%% %Y":                     "100% YYYY",
		"":                             "",
		"2026":                         "",
		"%I:%M %p":                     "",
		"%H:%M:%S":                     "",
		"%x":                           "",
		"%-m":                          "",
		"%Y-%m-%dT%H":                  "",
		"YYYY %Y":                      "", // its own letters are no part
		"day %d":                       "",
		"%m%m":                         "", // not MMMM
		"%-d%-d":                       "",
		"%y%Y":                         "",
		"%b%m":                         "",
		"%d%A":                         "DDdddd",
		"%Y é":                         "",
		"%Y{x}":                        "",
		"%Y\n%m":                       "",
		"%Y%":                          "YYYY%",
		"%Y" + strings.Repeat("-", 37): "", // too long
	} {
		got, ok := tagdate.FromStrftime(from)
		if ok != (want != "") || ok && got != want {
			t.Errorf("%q = %q, %v; want %q", from, got, ok, want)
		}
	}
}
