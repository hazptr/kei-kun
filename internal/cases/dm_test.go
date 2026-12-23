package cases_test

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

func TestDMEmbed(t *testing.T) {
	t.Parallel()
	inline := true
	e := cases.DMEmbed(cases.DMContent{Action: "warn", Server: "A *bold* server", Body: "spam \\`x\\`", Case: 42})
	if e.Title != `Warning · A \*bold\* server` || e.Description != "spam \\`x\\`" || e.Footer == nil ||
		e.Footer.Text != "Case 42" || len(e.Fields) != 0 || e.Color != 0xF1C40F {
		t.Errorf("DM = %+v", e)
	}
	e = cases.DMEmbed(cases.DMContent{
		Action: "timeout", Server: "S", Body: "b", Case: 7, Footer: "Strike window: 1d",
		Fields: []discord.EmbedField{{Name: "Action", Value: "Timeout 10m", Inline: &inline}, {Name: "Strike", Value: "2 of 3"}},
	})
	if e.Title != "Timeout · S" || e.Color != 0xE67E22 || e.Footer.Text != "Case 7 · Strike window: 1d" || len(e.Fields) != 2 ||
		e.Fields[0].Name != "Action" || e.Fields[0].Inline == nil || !*e.Fields[0].Inline || e.Fields[1].Value != "2 of 3" {
		t.Errorf("with fields and footer: %+v", e)
	}
	// Before the case exists (a kick or ban's DM) the footer is the caller's alone, or none.
	if e := cases.DMEmbed(cases.DMContent{Action: "ban", Server: "S", Footer: "f"}); e.Title != "Ban · S" || e.Footer.Text != "f" {
		t.Errorf("no case: %+v", e)
	}
	if e := cases.DMEmbed(cases.DMContent{Action: "kick", Server: "S"}); e.Title != "Kick · S" || e.Footer != nil {
		t.Errorf("no footer: %+v", e)
	}
	long := cases.DMEmbed(cases.DMContent{
		Action: "warn", Server: strings.Repeat("s", 400), Body: strings.Repeat("r", 5000), Case: 1, Footer: strings.Repeat("f", 3000),
	})
	if utf8.RuneCountInString(long.Title) != 256 || utf8.RuneCountInString(long.Description) != 4096 ||
		utf8.RuneCountInString(long.Footer.Text) != 2048 {
		t.Errorf("long DM: title %d, description %d, footer %d runes", utf8.RuneCountInString(long.Title),
			utf8.RuneCountInString(long.Description), utf8.RuneCountInString(long.Footer.Text))
	}
}

// logRecorder is a slog.Handler keeping the level of each record by message.
type logRecorder struct {
	mu     *sync.Mutex
	levels map[string][]slog.Level
}

func (l logRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (l logRecorder) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.levels[r.Message] = append(l.levels[r.Message], r.Level)
	return nil
}

func (l logRecorder) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l logRecorder) WithGroup(string) slog.Handler      { return l }

// TestSendDM: a DM goes to the user's DM channel mentioning nobody and is DMSent; any failure is
// DMFailed, refused and logged at info when the member takes no DMs, at warn otherwise.
func TestSendDM(t *testing.T) {
	t.Parallel()
	embed := discord.Embed{Title: "Warning · S"}
	for _, tt := range []struct {
		name    string
		method  string
		err     error
		want    cases.DM
		levels  []slog.Level
		refused bool
	}{
		{name: "sent", want: cases.DMSent},
		{
			"closed DMs", discordtest.MethodCreateMessage, &rest.Error{Code: rest.JSONErrorCodeCannotSendMessagesToThisUser},
			cases.DMFailed,
			[]slog.Level{slog.LevelInfo},
			true,
		},
		{
			"no shared server", discordtest.MethodCreateMessage,
			&rest.Error{Code: rest.JSONErrorCodeCannotSendMessagesToThisUserDueToHavingNoMutualGuilds},
			cases.DMFailed,
			[]slog.Level{slog.LevelInfo},
			true,
		},
		{
			"no DM channel", discordtest.MethodCreateDMChannel, errors.New("500 Internal Server Error"),
			cases.DMFailed,
			[]slog.Level{slog.LevelWarn},
			false,
		},
		{
			"too fast", discordtest.MethodCreateDMChannel, &rest.Error{Code: rest.JSONErrorCodeOpeningDirectMessagesTooFast},
			cases.DMFailed,
			[]slog.Level{slog.LevelWarn},
			false,
		},
		{
			"other", discordtest.MethodCreateMessage, errors.New("500 Internal Server Error"),
			cases.DMFailed,
			[]slog.Level{slog.LevelWarn},
			false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := &discordtest.Rest{}
			if tt.err != nil {
				r.Fail(tt.method, tt.err)
			}
			logs := logRecorder{mu: &sync.Mutex{}, levels: map[string][]slog.Level{}}
			svc := cases.NewService(nil, core.Fixed(core.Shared{}), nil, r, time.Now, slog.New(logs))
			if got, refused := svc.TryDM(t.Context(), 5, cases.DMAutomatic, embed, "n"); got != tt.want || refused != tt.refused {
				t.Errorf("TryDM = %q, %v, want %q, %v", got, refused, tt.want, tt.refused)
			}
			if got := logs.levels["DM failed"]; !reflect.DeepEqual(got, tt.levels) {
				t.Errorf("log levels = %v, want %v", got, tt.levels)
			}
			if tt.err != nil {
				return
			}
			created := r.Created()
			if len(created) != 1 || created[0].ChannelID != 5 || created[0].Message.Nonce != "n" || !created[0].Message.EnforceNonce || !reflect.DeepEqual(created[0].Message.Embeds, []discord.Embed{embed}) ||
				!reflect.DeepEqual(created[0].Message.AllowedMentions, &discord.AllowedMentions{}) {
				t.Errorf("sent = %+v, want the embed in user 5's DMs, mentioning nobody", created)
			}
		})
	}
}
