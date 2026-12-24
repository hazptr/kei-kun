package host_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/disgoorg/disgo/events"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/host"
)

func TestHealth(t *testing.T) {
	t.Parallel()
	h, _, clk := newHost(t, host.Config{})
	ts := recordTimeouts(h, clk)
	report := core.Health{}
	report.Add(core.Problem{State: core.StateDegraded, Text: core.Literal("slow database")})
	report.Headline(core.Literal("Rows"), core.Count(12))
	mustRegister(t, h,
		&reporter{name: "rep", health: func() core.Health { return report }},
		named{"plain"},
		&reporter{name: "broken", health: func() core.Health {
			panic("no health") //nolint:forbidigo // the panic under test
		}})
	start(t, h)

	got := h.Health(t.Context())
	if len(got) != 4 {
		t.Fatalf("%d rows, want 4 (no chain row without a chain)", len(got))
	}
	if got[0].Module != "rep" || got[0].State != core.StateDegraded ||
		healthtest.Text(&got[0].Health) != "! degraded slow database\n* Rows: 12\n" {
		t.Errorf("rep = %+v, want its own report", got[0])
	}
	if got[1].Module != "plain" || got[1].State != core.StateOK || got[1].Label.English() != "plain" {
		t.Errorf("plain = %+v, want OK", got[1])
	}
	if got[2].Module != "broken" || got[2].State != core.StateDown || healthtest.Text(&got[2].Health) != "! down Status not available\n" {
		t.Errorf("broken = %+v, want Down", got[2])
	}
	if got[3].Module != "router" || healthtest.Text(&got[3].Health) != "" {
		t.Errorf("router = %+v, want nothing to say", got[3])
	}
	if fmt.Sprint(ts.list()) != fmt.Sprint([]timeout{{at: clk.Now(), d: 2 * time.Second}, {at: clk.Now(), d: 2 * time.Second}}) {
		t.Errorf("report timeouts %v, want 2 s for each Reporter", ts.list())
	}
}

func TestHealthShowsLongRunningCalls(t *testing.T) {
	t.Parallel()
	h, _, clk := newHost(t, host.Config{})
	started := make(chan struct{})
	release := make(chan struct{})
	mustRegister(t, h, onMessages("slow", func(context.Context, *events.GuildMessageCreate) error {
		close(started)
		<-release
		return nil
	}))
	start(t, h)
	h.OnEvent(msg(1, 1, 1))
	<-started

	clk.Advance(9 * time.Second)
	if row := healthOf(t, h, "slow"); healthtest.Text(&row.Health) != "" {
		t.Errorf("after 9 s: %+v, want nothing yet", row.Health)
	}
	since := clk.Now().Add(-9 * time.Second)
	clk.Advance(6 * time.Second)
	want := "[Running] ok\n  ~ GuildMessageCreate: " + since.UTC().Format(time.RFC3339) + "\n"
	if row := healthOf(t, h, "slow"); healthtest.Text(&row.Health) != want || row.State != core.StateOK {
		t.Errorf("after 15 s: %v %q, want the running call", row.State, healthtest.Text(&row.Health))
	}
	close(release)
	shutdown(t, h)
}
