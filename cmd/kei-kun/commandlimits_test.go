package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/disgoorg/disgo/discord"
)

// limited is what Discord limits of a command, an option or a choice: every type sends it under the same keys.
type limited struct {
	Type                     int               `json:"type"`
	Name                     string            `json:"name"`
	NameLocalizations        map[string]string `json:"name_localizations"`
	Description              string            `json:"description"`
	DescriptionLocalizations map[string]string `json:"description_localizations"`
	Options                  []limited         `json:"options"`
	Choices                  []limited         `json:"choices"`
	Value                    any               `json:"value"`
	Autocomplete             bool              `json:"autocomplete"`
	MinLength                *int              `json:"min_length"`
	MaxLength                *int              `json:"max_length"`
}

// commandName is what Discord allows as the name of a slash command and an option.
var commandName = regexp.MustCompile(`^[-_\x{02BC}\p{L}\p{N}\p{Devanagari}\p{Thai}]{1,32}$`)

func size(s string) int { return len(utf16.Encode([]rune(s))) }

// longest is the size of s or its longest localization, which is what counts.
func longest(s string, localized map[string]string) int {
	n := size(s)
	for _, l := range localized {
		n = max(n, size(l))
	}
	return n
}

// overLimits are the documented limits cmds break, for all of which Discord refuses the whole list.
// See https://docs.discord.com/developers/interactions/application-commands.
func overLimits(cmds []discord.ApplicationCommandCreate) ([]string, error) {
	var out []string
	count := map[discord.ApplicationCommandType]int{}
	for _, c := range cmds {
		b, err := json.Marshal(c)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.CommandName(), err)
		}
		var l limited
		if err := json.Unmarshal(b, &l); err != nil {
			return nil, fmt.Errorf("%s: %w", c.CommandName(), err)
		}
		count[c.Type()]++
		if c.Type() != discord.ApplicationCommandTypeSlash {
			if n := longest(l.Name, l.NameLocalizations); l.Name == "" || n > 32 || l.Description != "" {
				out = append(out, l.Name+": name or description")
			}
			continue
		}
		broken, total := l.check("/" + l.Name)
		if total > 8000 {
			broken = append(broken, fmt.Sprintf("/%s: %d characters in all", l.Name, total))
		}
		out = append(out, broken...)
	}
	if count[discord.ApplicationCommandTypeSlash] > 100 || count[discord.ApplicationCommandTypeMessage] > 15 {
		out = append(out, fmt.Sprintf("commands: %v", count))
	}
	return out, nil
}

// check are the limits a slash command or an option at path breaks, and its characters with what is in it.
func (l *limited) check(path string) (broken []string, total int) {
	bad := func(ok bool, what string) {
		if !ok {
			broken = append(broken, path+": "+what)
		}
	}
	names := append(make([]string, 0, 1+len(l.NameLocalizations)), l.Name)
	for _, n := range l.NameLocalizations {
		names = append(names, n)
	}
	for _, n := range names {
		bad(commandName.MatchString(n) && n == strings.ToLower(n), "name")
	}
	texts := append(make([]string, 0, 1+len(l.DescriptionLocalizations)), l.Description)
	for _, d := range l.DescriptionLocalizations {
		texts = append(texts, d)
	}
	for _, d := range texts {
		bad(size(d) >= 1 && size(d) <= 100, fmt.Sprintf("description of %d characters", size(d)))
	}
	total = longest(l.Name, l.NameLocalizations) + longest(l.Description, l.DescriptionLocalizations)
	bad(len(l.Options) <= 25, "options")
	bad(len(l.Choices) <= 25, "choices")
	bad(!l.Autocomplete || len(l.Choices) == 0, "autocomplete with choices")
	bad(l.MinLength == nil || *l.MinLength >= 0 && *l.MinLength <= 6000, "min_length")
	bad(l.MaxLength == nil || *l.MaxLength >= 1 && *l.MaxLength <= 6000, "max_length")
	bad(l.MinLength == nil || l.MaxLength == nil || *l.MinLength <= *l.MaxLength, "min_length over max_length")
	for i := range l.Choices {
		c := &l.Choices[i]
		n := longest(c.Name, c.NameLocalizations)
		value := fmt.Sprint(c.Value)
		bad(c.Name != "" && n <= 100 && size(value) <= 100, "choice "+c.Name)
		total += n + size(value)
	}
	seen := map[string]bool{}
	for i := range l.Options {
		o := &l.Options[i]
		bad(!seen[o.Name], "option "+o.Name+" twice")
		seen[o.Name] = true
		b, n := o.check(path + " " + o.Name)
		broken, total = append(broken, b...), total+n
	}
	return broken, total
}

// TestCommandLimits: the whole list, with every feature on, keeps Discord's documented limits. One command
// over them makes Discord refuse them all (cmdsync Down), which else shows only once it runs.
func TestCommandLimits(t *testing.T) {
	t.Parallel()
	built, _, _ := listHost(t)
	all, sent := built.host.Commands(), built.sync.Commands()
	if a, b := commandPathsOf(all), commandPathsOf(sent); len(a) == 0 || len(a) != len(b) {
		t.Fatalf("%d of %d paths offered, want all", len(b), len(a))
	}
	broken, err := overLimits(sent)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range broken {
		t.Error(b)
	}
}

// TestOverLimits: the check itself finds each limit broken.
func TestOverLimits(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 101)
	str := func(o discord.ApplicationCommandOptionString) discord.SlashCommandCreate {
		if o.Name == "" {
			o.Name = "o"
		}
		if o.Description == "" {
			o.Description = "d"
		}
		return discord.SlashCommandCreate{Name: "c", Description: "d", Options: []discord.ApplicationCommandOption{o}}
	}
	many := func(n int, text string) (out []discord.ApplicationCommandOption) {
		for i := range n {
			out = append(out, discord.ApplicationCommandOptionBool{Name: fmt.Sprintf("o%d", i), Description: text})
		}
		return out
	}
	groups := make([]discord.ApplicationCommandOption, 0, 4)
	for i := range 4 {
		groups = append(groups, discord.ApplicationCommandOptionSubCommand{Name: fmt.Sprintf("s%d", i), Description: "d", Options: many(25, long[:100])})
	}
	zero, seven := 0, 6001
	tests := map[string]discord.ApplicationCommandCreate{
		"/C: name":                            discord.SlashCommandCreate{Name: "C", Description: "d"},
		"/c: description of 0 characters":     discord.SlashCommandCreate{Name: "c"},
		"/c: options":                         discord.SlashCommandCreate{Name: "c", Description: "d", Options: many(26, "d")},
		"/c: 10274 characters in all":         discord.SlashCommandCreate{Name: "c", Description: "d", Options: groups},
		"/c o: description of 101 characters": str(discord.ApplicationCommandOptionString{DescriptionLocalizations: map[discord.Locale]string{discord.LocaleGerman: long}}),
		"/c o o: name":                        str(discord.ApplicationCommandOptionString{Name: "o o"}),
		"/c o: choices":                       str(discord.ApplicationCommandOptionString{Choices: make26()}),
		"/c o: choice n":                      str(discord.ApplicationCommandOptionString{Choices: []discord.ApplicationCommandOptionChoiceString{{Name: "n", Value: long}}}),
		"/c o: autocomplete with choices":     str(discord.ApplicationCommandOptionString{Autocomplete: true, Choices: make26()[:1]}),
		"/c o: max_length":                    str(discord.ApplicationCommandOptionString{MaxLength: &zero}),
		"/c o: min_length":                    str(discord.ApplicationCommandOptionString{MinLength: &seven}),
		"/c: option o0 twice":                 discord.SlashCommandCreate{Name: "c", Description: "d", Options: append(many(1, "d"), many(1, "d")...)},
		long + ": name or description":        discord.MessageCommandCreate{Name: long},
	}
	for want, c := range tests {
		if got, err := overLimits([]discord.ApplicationCommandCreate{c}); err != nil || len(got) != 1 || got[0] != want {
			t.Errorf("got %q (%v), want %q", got, err, want)
		}
	}
}

func make26() (out []discord.ApplicationCommandOptionChoiceString) {
	for i := range 26 {
		out = append(out, discord.ApplicationCommandOptionChoiceString{Name: fmt.Sprint(i), Value: "v"})
	}
	return out
}
