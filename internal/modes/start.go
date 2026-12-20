package modes

import (
	"fmt"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// Change is a feature module whose mode differs from its last run: the mode it ran in (Off when
// it never ran), the mode it runs in now, and the saved change that set it, if the settings
// history has one.
type Change struct {
	Module   string
	From, To core.Mode
	By       snowflake.ID // who saved it; 0: nobody named (the CLI) or no change found
	At       time.Time    // when it was saved; zero: no change found
}

// maxFields is the most fields an embed takes.
const maxFields = 25

// StartEmbed is the mod log post of a start whose modes changed (ADR 0020 §4), rendered by p:
// one field per change, the module's name and its old and new mode, with who saved it and when.
// changes isn't empty; past 25 the rest are left out.
func StartEmbed(p *i18n.Printer, changes []Change) discord.Embed {
	e := discord.NewEmbed().WithTitle(p.Text(msgStartTitle())).WithColor(discordfmt.ColorBlue)
	for i, c := range changes {
		if i == maxFields {
			break
		}
		from, to := msgMode(string(c.From)), msgMode(string(c.To))
		value := msgChange(from, to)
		switch {
		case !c.At.IsZero() && c.By != 0:
			value = msgChangeBy(from, to, fmt.Sprintf("<@%d>", c.By), discordfmt.Relative(c.At))
		case !c.At.IsZero():
			value = msgChangeAt(from, to, discordfmt.Relative(c.At))
		}
		e = e.AddField(c.Module, p.Text(value), false)
	}
	return e
}
