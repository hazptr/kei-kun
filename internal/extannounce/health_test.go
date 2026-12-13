package extannounce

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

func healthNow() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }

// TestHealthChannels: a channel whose next post waits after a failed attempt gets a field; its
// own problem degrades at once, other failures from the third.
func TestHealthChannels(t *testing.T) {
	t.Parallel()
	ch := func(id snowflake.ID, attempts int, reason string) chanHead {
		return chanHead{channel: id, pending: 2, head: head{Attempts: attempts, LastError: reason, NextAt: healthNow().Add(2 * time.Minute)}}
	}
	cases := []struct {
		name   string
		chans  []chanHead
		state  core.State
		detail string
		fields []core.Field
	}{
		{"none waiting", []chanHead{ch(5, 0, "")}, core.StateOK, "", nil},
		{
			"own problem",
			[]chanHead{ch(5, 1, reasonMissingAccess)},
			core.StateDegraded, "1 channel waiting",
			[]core.Field{{Name: "<#5>", Value: "2 pending, missing access, next 2m"}},
		},
		{
			"transient",
			[]chanHead{ch(5, 2, "HTTP 502")},
			core.StateOK, "",
			[]core.Field{{Name: "<#5>", Value: "2 pending, HTTP 502 (2×), next 2m"}},
		},
		{
			"transient, third",
			[]chanHead{ch(5, 3, "HTTP 502")},
			core.StateDegraded, "1 channel waiting",
			[]core.Field{{Name: "<#5>", Value: "2 pending, HTTP 502 (3×), next 2m"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := health(tc.chans, nil, nil, nil, nil, healthNow())
			if got.State != tc.state || got.Detail != tc.detail || !slices.Equal(got.Fields, tc.fields) {
				t.Errorf("health = %+v", got)
			}
		})
	}
}

// TestHealthMarks: repositories without a channel, a drop within the hour, an expiry within the
// hour and unused routes, each with its field or detail; a drop or an expiry an hour old is
// forgotten.
func TestHealthMarks(t *testing.T) {
	t.Parallel()
	ago := func(d time.Duration) *time.Time { at := healthNow().Add(-d); return &at }
	noChannel := []core.Field{{Name: "Repo", Value: "no channel"}}
	unused := []core.Field{{Name: "Route not used", Value: "https://x.example/i.json"}}
	cases := []struct {
		name      string
		noChannel []core.Field
		unused    []core.Field
		dropped   *dropMark
		expired   *time.Time
		want      core.Health
	}{
		{"nothing", nil, nil, nil, nil, core.Health{}},
		{"no channel", noChannel, nil, nil, nil, core.Health{
			State: core.StateDegraded, Detail: "1 repository without a channel", Fields: noChannel,
		}},
		{"dropped within the hour", nil, nil, &dropMark{at: *ago(59 * time.Minute), posts: 2}, nil, core.Health{
			State: core.StateDegraded, Fields: []core.Field{{Name: "Outbox", Value: "2 unsent posts dropped"}},
		}},
		{"dropped an hour ago", nil, nil, &dropMark{at: *ago(time.Hour), posts: 2}, nil, core.Health{}},
		{"expired within the hour", nil, nil, nil, ago(59 * time.Minute), core.Health{
			State: core.StateDegraded, Detail: "Changes expired before they were announced",
		}},
		{"expired an hour ago", nil, nil, nil, ago(time.Hour), core.Health{}},
		{"route not used", nil, unused, nil, nil, core.Health{Fields: unused}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := health(nil, tc.noChannel, tc.unused, tc.dropped, tc.expired, healthNow())
			if got.State != tc.want.State || got.Detail != tc.want.Detail || !slices.Equal(got.Fields, tc.want.Fields) {
				t.Errorf("health =\n %+v\nwant\n %+v", got, tc.want)
			}
		})
	}
}

// TestHealthLimits: ten repositories without a channel, ten waiting channels and ten unused
// routes, with the longest names, errors and URLs, stay within Discord's field limits, and the
// row /status joins them into leaves room for the host counters, ending with "and N more"
// before the outbox field.
func TestHealthLimits(t *testing.T) {
	t.Parallel()
	const n = 10
	noChannel := make([]core.Field, 0, n)
	for range n {
		noChannel = append(noChannel, core.Field{Name: strings.Repeat(`\*`, 100), Value: "no channel"})
	}
	chans := make([]chanHead, 0, n)
	for i := range n {
		chans = append(chans, chanHead{
			channel: snowflake.ID(1<<63 - 1 - i), pending: 1 << 30,
			head: head{ID: int64(i), Attempts: 1 << 30, LastError: reasonNotText, NextAt: healthNow().Add(time.Hour)},
		})
	}
	unused := make([]core.Field, maxRoutes)
	for i := range unused {
		unused[i] = core.Field{Name: "Route not used", Value: fieldValue(strings.Repeat("u", maxURL))}
	}
	h := health(chans, noChannel, unused, &dropMark{at: healthNow(), posts: 1 << 30}, new(healthNow()), healthNow())
	if h.State != core.StateDegraded || len(h.Fields) < 3 {
		t.Fatalf("health = %+v", h)
	}
	row := "Degraded: " + h.Detail + "\n"
	for i, f := range h.Fields {
		if n := utf8.RuneCountInString(f.Value); n > 1024 {
			t.Errorf("%s: value of %d runes", f.Name, n)
		}
		if n := utf8.RuneCountInString(f.Name); n > 256 {
			t.Errorf("name of %d runes", n)
		}
		if i > 0 {
			row += " · "
		}
		row += f.Name + ": " + f.Value
	}
	if n := utf8.RuneCountInString(row); n > maxFieldValue-hostStatsRoom {
		t.Errorf("row of %d runes, over %d", n, maxFieldValue-hostStatsRoom)
	}
	shown := len(h.Fields) - 1 // Outbox follows the listed ones
	if last := h.Fields[shown-1].Value; !strings.HasSuffix(last, fmt.Sprintf(" · and %d more", 2*n+len(unused)-shown)) {
		t.Errorf("last listed field = %q", last)
	}
	if h.Fields[shown].Name != "Outbox" {
		t.Errorf("fields = %+v", h.Fields)
	}
}

// TestHealthOff: posts off is Off, with the unsent rows the next run deletes.
func TestHealthOff(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	h.queue(testURL, update("Alpha"))
	h.set.set(Settings{})
	if hl := h.m.Health(h.ctx); hl.State != core.StateOK || hl.Detail != "Off, 1 unsent post deleted at the next run" ||
		len(hl.Fields) != 0 {
		t.Errorf("health = %+v", hl)
	}
	h.poll(runEvery)
	if hl := h.m.Health(h.ctx); hl.State != core.StateOK || hl.Detail != "Off" || len(hl.Fields) != 0 {
		t.Errorf("health after the run = %+v", hl)
	}
}

// TestHealthResolved: health names a present repository whose rows have no channel and a route
// for a URL no repository has; a held (Unknown) repository's rows are not named.
func TestHealthResolved(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	h.set.set(Settings{Enabled: true, Routes: []Route{{URL: "https://gone.example.org/index.json", Channel: 9}}})
	h.queue(testURL, update("Alpha"))
	hl := h.m.Health(h.ctx)
	want := []core.Field{
		{Name: "Repo", Value: "no channel"},
		{Name: "Route not used", Value: "https://gone.example.org/index.json"},
	}
	if hl.State != core.StateDegraded || hl.Detail != "1 repository without a channel" || !reflect.DeepEqual(hl.Fields, want) {
		t.Errorf("health = %+v", hl)
	}
	// While the extensions group is invalid every repository is held: nothing to name.
	h.invalidIndex()
	if hl := h.m.Health(h.ctx); hl.State != core.StateOK || len(hl.Fields) != 0 {
		t.Errorf("health while the index is invalid = %+v", hl)
	}
}
