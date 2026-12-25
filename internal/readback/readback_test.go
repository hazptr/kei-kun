package readback_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/readback"
)

func TestLanded(t *testing.T) {
	t.Parallel()
	unread := errors.New("read failed")
	status := func(code int) error { return &rest.Error{Response: &http.Response{StatusCode: code}} }
	for name, tt := range map[string]struct {
		err     error
		found   bool
		readErr error
		reads   int
	}{
		"answered":        {},
		"refused":         {err: status(http.StatusForbidden), found: true},
		"rate limited":    {err: status(http.StatusTooManyRequests), found: true},
		"5xx, landed":     {err: status(http.StatusBadGateway), found: true, reads: 1},
		"5xx, not landed": {err: status(http.StatusBadGateway), reads: 1},
		"out of time":     {err: context.DeadlineExceeded, found: true, reads: 1},
		"not read":        {err: status(http.StatusBadGateway), readErr: unread, reads: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				start, reads := time.Now(), 0
				got, err := readback.Landed(t.Context(), readback.Wait, tt.err, func(context.Context) (bool, error) {
					reads++
					if d := time.Since(start); d != readback.Wait {
						t.Errorf("read after %v", d)
					}
					return tt.found, tt.readErr
				})
				if got != (tt.found && tt.reads > 0) || !errors.Is(err, tt.readErr) || reads != tt.reads {
					t.Errorf("landed %v, %v after %d reads", got, err, reads)
				}
			})
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := readback.Landed(ctx, time.Hour, unread, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestBan(t *testing.T) {
	t.Parallel()
	reason := func(s string) *discord.Ban { return &discord.Ban{Reason: &s} }
	failed := errors.New("boom")
	for name, tt := range map[string]struct {
		ban            *discord.Ban
		err            error
		ours, unbanned bool
		fails          bool
	}{
		"ours":                 {ban: reason("By a: x  y"), ours: true},
		"another reason":       {ban: reason("x")},
		"without a reason":     {ban: &discord.Ban{}},
		"none":                 {err: discordtest.ErrUnknownBan, unbanned: true},
		"not read, not a none": {err: failed, fails: true},
	} {
		ours, err := readback.Ban(tt.ban, tt.err, "By a: x y")
		unbanned, uerr := readback.Unbanned(tt.err)
		if ours != tt.ours || unbanned != tt.unbanned || (err != nil) != tt.fails || (uerr != nil) != tt.fails {
			t.Errorf("%s: ours %v, %v; unbanned %v, %v", name, ours, err, unbanned, uerr)
		}
	}
}

func TestTimeout(t *testing.T) {
	t.Parallel()
	until := time.Unix(1_750_000_000, 123_456_789)
	for d, want := range map[time.Duration]bool{0: true, -until.Sub(until.Truncate(time.Second)): true, time.Second: false, time.Hour: false} {
		end := until.Add(d)
		if got := readback.Timeout(&discord.Member{CommunicationDisabledUntil: &end}, until); got != want {
			t.Errorf("%v off: %v", d, got)
		}
	}
	if readback.Timeout(&discord.Member{}, until) {
		t.Error("no timeout taken for one")
	}
}
