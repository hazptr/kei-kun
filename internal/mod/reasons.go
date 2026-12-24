package mod

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/reply"
)

// The saved reasons (ADR 0035 §6): suggested at a command's reason and listed for the dashboard's
// dialogs, all from the settings in memory.

const (
	// savedMark begins the value a picked saved reason sends, its name behind it.
	savedMark = "saved:"
	// maxChoiceName is how long a suggestion's name may be, in UTF-16 units: Discord refuses them all for
	// a longer one.
	maxChoiceName = 100
)

// reasonCommand is command for one that suggests the saved reasons at its option reason.
func (m *Module) reasonCommand(name string, desc core.Msg, c core.CapID, h handler.SlashCommandHandler,
	opts ...discord.ApplicationCommandOption,
) core.Command {
	cmd := m.command(name, desc, c, h, opts...)
	mount := cmd.Mount
	cmd.Mount = func(r handler.Router) {
		mount(r)
		r.Autocomplete("/"+name, m.suggestReasons)
	}
	return cmd
}

// suggested is o with suggestions.
func suggested(o discord.ApplicationCommandOptionString) discord.ApplicationCommandOptionString {
	o.Autocomplete = true
	return o
}

// suggestReasons answers what is typed at a reason with the saved ones that fit.
func (m *Module) suggestReasons(e *handler.AutocompleteEvent) error {
	choices := []discord.AutocompleteChoice{}
	if rm := e.Member(); rm != nil && e.Data.Focused().Name == optReason {
		mem, err := core.MemberFromCache(m.caches, m.guild, rm.User.ID, &rm.Member)
		if err != nil {
			return fmt.Errorf("suggest reasons: %w", err)
		}
		choices = m.reasonChoices(mem, e.Data.String(optReason))
	}
	if err := e.AutocompleteResult(choices); err != nil {
		return fmt.Errorf("suggest reasons: %w", err)
	}
	return nil
}

// reasonChoices are the saved reasons whose name or text holds typed, those whose name starts with it
// first, else in the list's order; their channels named as far as mem sees them.
func (m *Module) reasonChoices(mem core.Member, typed string) []discord.AutocompleteChoice {
	typed = reply.FoldName(strings.TrimSpace(typed))
	sees := sync.OnceValue(func() visibility { return m.visibilityOf(mem) })
	first, rest := []discord.AutocompleteChoice{}, []discord.AutocompleteChoice{}
	for _, r := range m.settings.Current().SavedReasons {
		name, text := reply.FoldName(r.Name), m.nameChannels(r.Reason, sees)
		choice := discord.AutocompleteChoiceString{
			Name: choiceName(r.Name + ": " + text), Value: savedMark + r.Name,
		}
		switch {
		case strings.HasPrefix(name, typed):
			first = append(first, choice)
		case strings.Contains(name, typed) || strings.Contains(reply.FoldName(text), typed):
			rest = append(rest, choice)
		}
	}
	return append(first, rest...)
}

// choiceName is s as a suggestion's name, a mention or emoji at the cut left out whole.
func choiceName(s string) string {
	out := discordfmt.Truncate(s, maxChoiceName)
	for n := maxChoiceName - 1; discordfmt.Units(out) > maxChoiceName; n-- { // Truncate counts characters
		out = discordfmt.Truncate(s, n)
	}
	return out
}

var channelMention = regexp.MustCompile(`<#(\d{1,20})>`)

// nameChannels is text with its channel mentions as #name; one sees doesn't show stays as written.
func (m *Module) nameChannels(text string, sees func() visibility) string {
	return channelMention.ReplaceAllStringFunc(text, func(written string) string {
		id, err := snowflake.Parse(written[len("<#") : len(written)-len(">")])
		if err != nil {
			return written
		}
		ch, ok := m.channel(id)
		if !ok {
			return written
		}
		if p, err := m.placeOf(ch, false); err != nil || !sees().showsPlace(p) {
			return written
		}
		return "#" + ch.Name()
	})
}

// commandReason is the reason a slash command was given: the saved one if typed is a picked
// suggestion's value, else typed itself. Only the commands read that value: "saved:x" from anywhere
// else is a reason like any other.
func (m *Module) commandReason(typed string) (string, core.Msg) {
	name, ok := strings.CutPrefix(typed, savedMark)
	if !ok || !savedReasonName(name) {
		return typed, core.Msg{}
	}
	saved := m.settings.Current().SavedReasons
	i := slices.IndexFunc(saved, func(r SavedReason) bool { return reply.FoldName(r.Name) == reply.FoldName(name) })
	if i < 0 {
		return "", msgSavedReasonNotFound()
	}
	return saved[i].Reason, core.Msg{}
}

// savedReasonName reports whether s could be the name of a saved reason, there or gone.
func savedReasonName(s string) bool {
	first, _ := utf8.DecodeRuneInString(s)
	return s != "" && !unicode.IsSpace(first) && utf8.RuneCountInString(s) <= maxReasonName
}

// listReasons answers GET /reasons.
func (m *Module) listReasons(*http.Request) (SavedReasons, error) {
	return SavedReasons{Items: append([]SavedReason{}, m.settings.Current().SavedReasons...)}, nil
}
