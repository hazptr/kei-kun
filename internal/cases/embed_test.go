package cases_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/hazptr/kei-kun/internal/cases"
)

func TestActionLabel(t *testing.T) {
	t.Parallel()
	for action, want := range map[string]string{
		"warn": "warning", "note": "note", "timeout": "timeout", "untimeout": "timeout removed", "kick": "kick",
		"ban": "ban", "tempban": "temporary ban", "unban": "unban", "softban": "softban", "future": "future",
	} {
		if got := cases.ActionLabel(action); got != want {
			t.Errorf("ActionLabel(%q) = %q, want %q", action, got, want)
		}
	}
}

// fields is an embed's fields as name=value, in order.
func fields(c cases.Case) []string {
	e := cases.Embed(c)
	out := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		out = append(out, f.Name+"="+f.Value)
	}
	return out
}

func TestEmbed(t *testing.T) {
	t.Parallel()
	created := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	expires := created.Add(10 * time.Minute)
	edited := created.Add(time.Hour)
	tests := []struct {
		name   string
		c      cases.Case
		title  string
		color  int
		fields []string
	}{
		{
			name:  "warning from a command",
			c:     cases.Case{Number: 42, Action: "warn", TargetID: 5, ModeratorID: 6, Reason: "rude", Source: "bot", Active: true},
			title: "Case 42: warning", color: 0xF1C40F,
			fields: []string{"Member=<@5> (`5`)", "Moderator=<@6> (`6`)", "Reason=rude"},
		},
		{
			name: "anti-spam timeout, reason edited, no longer active",
			c: cases.Case{
				Number: 7, Action: "timeout", TargetID: 5, ModeratorID: 2, Reason: "spam", Source: "antispam",
				ExpiresAt: &expires, ReasonEditedBy: 8, ReasonEditedAt: &edited,
			},
			title: "Case 7: timeout", color: 0xE67E22,
			fields: []string{
				"Member=<@5> (`5`)", "Moderator=<@2> (`2`)", "Source=Anti-spam",
				fmt.Sprintf("Expires=<t:%d:f> (<t:%d:R>)", expires.Unix(), expires.Unix()), "Active=No", "Reason=spam",
				fmt.Sprintf("Reason edited=<@8> <t:%d:f>", edited.Unix()),
			},
		},
		{
			name:  "warning, DM failed",
			c:     cases.Case{Number: 9, Action: "warn", TargetID: 5, ModeratorID: 6, Reason: "rude", DM: cases.DMFailed, Active: true},
			title: "Case 9: warning", color: 0xF1C40F,
			fields: []string{"Member=<@5> (`5`)", "Moderator=<@6> (`6`)", "DM=Failed", "Reason=rude"},
		},
		{
			name: "DM sent, inactive",
			c: cases.Case{
				Number: 10, Action: "warn", TargetID: 5, ModeratorID: 6, DM: cases.DMSent, ExpiresAt: &expires,
			},
			title: "Case 10: warning", color: 0xF1C40F,
			fields: []string{
				"Member=<@5> (`5`)", "Moderator=<@6> (`6`)",
				fmt.Sprintf("Expires=<t:%d:f> (<t:%d:R>)", expires.Unix(), expires.Unix()), "Active=No", "DM=Sent", "Reason=None",
			},
		},
		{
			name:  "DM pending",
			c:     cases.Case{Number: 12, Action: "warn", TargetID: 5, ModeratorID: 6, DM: cases.DMPending, Active: true},
			title: "Case 12: warning", color: 0xF1C40F,
			fields: []string{"Member=<@5> (`5`)", "Moderator=<@6> (`6`)", "DM=Pending", "Reason=None"},
		},
		{
			name:  "DM skipped",
			c:     cases.Case{Number: 13, Action: "timeout", TargetID: 5, ModeratorID: 2, Source: "antispam", DM: cases.DMSkipped, Active: true},
			title: "Case 13: timeout", color: 0xE67E22,
			fields: []string{"Member=<@5> (`5`)", "Moderator=<@2> (`2`)", "Source=Anti-spam", "DM=Skipped", "Reason=None"},
		},
		{
			name:  "DM off",
			c:     cases.Case{Number: 11, Action: "warn", TargetID: 5, ModeratorID: 6, DM: cases.DMOff, Active: true},
			title: "Case 11: warning", color: 0xF1C40F,
			fields: []string{"Member=<@5> (`5`)", "Moderator=<@6> (`6`)", "DM=Off", "Reason=None"},
		},
		{
			name:  "from the audit log, no reason",
			c:     cases.Case{Number: 1, Action: "unban", TargetID: 5, ModeratorID: 6, Source: "audit", Active: true},
			title: "Case 1: unban", color: 0x2ECC71,
			fields: []string{"Member=<@5> (`5`)", "Moderator=<@6> (`6`)", "Source=Audit log", "Reason=None"},
		},
		{
			name:  "reason escaped",
			c:     cases.Case{Number: 3, Action: "ban", TargetID: 5, ModeratorID: 6, Reason: "**raid** `x`", Active: true},
			title: "Case 3: ban", color: 0xE74C3C,
			fields: []string{"Member=<@5> (`5`)", "Moderator=<@6> (`6`)", "Reason=\\*\\*raid\\*\\* \\`x\\`"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.c.CreatedAt = created
			e := cases.Embed(tt.c)
			if e.Title != tt.title || e.Color != tt.color || e.Timestamp == nil || !e.Timestamp.Equal(created) {
				t.Errorf("title %q colour %#x time %v, want %q %#x %v", e.Title, e.Color, e.Timestamp, tt.title, tt.color, created)
			}
			if got := fields(tt.c); strings.Join(got, "\n") != strings.Join(tt.fields, "\n") {
				t.Errorf("fields:\n got %q\nwant %q", got, tt.fields)
			}
		})
	}
}

// TestEmbedDashboard: a case staff opened on the dashboard says so in its footer alone; every other
// source has none.
func TestEmbedDashboard(t *testing.T) {
	t.Parallel()
	for _, source := range cases.Sources() {
		c := cases.Case{Number: 14, Action: "warn", TargetID: 5, ModeratorID: 6, Source: source, Active: true}
		footer := ""
		if f := cases.Embed(c).Footer; f != nil {
			footer = f.Text
		}
		want := ""
		if source == cases.SourceDashboard {
			want = "via dashboard"
			if got := strings.Join(fields(c), "\n"); strings.Contains(got, "Source=") {
				t.Errorf("fields %q", got)
			}
		}
		if footer != want {
			t.Errorf("%s: footer %q, want %q", source, footer, want)
		}
	}
}

func TestEmbedLongReason(t *testing.T) {
	t.Parallel()
	c := cases.Case{Number: 1, Action: "ban", Reason: strings.Repeat("x", 3000)}
	for _, f := range cases.Embed(c).Fields {
		if f.Name == "Reason" && utf8.RuneCountInString(f.Value) != 1024 {
			t.Errorf("reason field has %d runes, want Discord's 1024", utf8.RuneCountInString(f.Value))
		}
	}
	if got := cases.ReasonText(c, 10); got != "xxxxxxxxx…" {
		t.Errorf("ReasonText(10) = %q", got)
	}
}

// TestReasonCapFitsField: a reason of cases.MaxReason characters shows in full in the Reason
// field however much escaping it needs; one more character is ErrReasonTooLong.
func TestReasonCapFitsField(t *testing.T) {
	t.Parallel()
	for name, unit := range map[string]string{
		"markdown": "*", "backslash": `\`, "heading lines": "#\n", "list lines": "-\n", "numbered lines": "1.\n",
		"multibyte": "é", "brackets": "[",
	} {
		reason := []rune(strings.Repeat(unit, cases.MaxReason))[:cases.MaxReason]
		c := cases.Case{Number: 1, Action: "warn", Reason: string(reason)}
		got := cases.ReasonText(c, 1024)
		if strings.HasSuffix(got, "…") || utf8.RuneCountInString(got) > 1024 {
			t.Errorf("%s: shown as %d runes, cut=%v; want it whole within 1024", name, utf8.RuneCountInString(got),
				strings.HasSuffix(got, "…"))
		}
		if err := cases.CheckReason(string(reason)); err != nil {
			t.Errorf("%s: %v, want it accepted", name, err)
		}
		if err := cases.CheckReason(string(reason) + "x"); !errors.Is(err, cases.ErrReasonTooLong) {
			t.Errorf("%s + 1: %v, want ErrReasonTooLong", name, err)
		}
	}
}
