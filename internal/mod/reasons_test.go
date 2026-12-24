package mod

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// reasonCommands are the commands that suggest the saved reasons, /reason first.
func reasonCommands() []string {
	return []string{"reason", "warn", "timeout", "untimeout", "kick", "ban", "tempban", "softban", "unban"}
}

func newReasonsEnv(t *testing.T, saved ...SavedReason) testEnv {
	t.Helper()
	return newEnvWith(t, envOpts{own: core.Fixed(Settings{SavedReasons: saved})})
}

// suggestions are the choices for typed at cmd's option, for a member with roles; empty when the bot
// answered with none.
func (e testEnv) suggestions(t *testing.T, cmd, option, typed string, roles ...snowflake.ID) []discord.AutocompleteChoiceString {
	t.Helper()
	ev, got := discordtest.Interaction(e.client, fmt.Sprintf(`{"type":4,"id":"1","application_id":"2","token":"t","guild_id":"%d","member":%s,
		"data":{"type":1,"id":"4","name":%q,"options":[{"type":3,"name":%q,"value":%s,"focused":true}]}}`,
		discordtest.GuildID, memberJSON(staffID, roles...), cmd, option, jsonString(typed)))
	e.host.OnEvent(ev)
	r, ok := one(t, got).Data.(discord.AutocompleteResult)
	if !ok {
		t.Fatalf("/%s: response %+v", cmd, one(t, got))
	}
	out := make([]discord.AutocompleteChoiceString, 0, len(r.Choices))
	for _, c := range r.Choices {
		s, ok := c.(discord.AutocompleteChoiceString)
		if !ok {
			t.Fatalf("choice %T", c)
		}
		out = append(out, s)
	}
	return out
}

// TestReasonSuggestions: what is offered for what is typed, in which order, without a call to Discord.
func TestReasonSuggestions(t *testing.T) {
	t.Parallel()
	e := newReasonsEnv(t,
		SavedReason{"Off topic", "Not here"},
		SavedReason{"Spam", "No advertising"},
		SavedReason{"Links", "No spam links"},
		SavedReason{"É clair", "x"},
		SavedReason{"Spam again", "Second time"},
	)
	for _, tt := range []struct {
		typed string
		want  []string // the names
	}{
		{"", []string{"Off topic", "Spam", "Links", "É clair", "Spam again"}},
		{"  ", []string{"Off topic", "Spam", "Links", "É clair", "Spam again"}},
		{"spam", []string{"Spam", "Spam again", "Links"}},
		{"SPAM A", []string{"Spam again"}},
		{"topic", []string{"Off topic"}},
		{"not here", []string{"Off topic"}},
		{"e\u0301", []string{"É clair"}},
		{"saved:Spam", nil},
		{"something else", nil},
	} {
		got := e.suggestions(t, "kick", "reason", tt.typed, staffRole)
		names := make([]string, 0, len(got))
		for _, c := range got {
			names = append(names, strings.TrimPrefix(c.Value, "saved:"))
		}
		if !slices.Equal(names, tt.want) && len(names)+len(tt.want) > 0 {
			t.Errorf("%q: %q, want %q", tt.typed, names, tt.want)
		}
	}
	if got := e.suggestions(t, "kick", "reason", "adver", staffRole); len(got) != 1 || got[0].Name != "Spam: No advertising" || got[0].Value != "saved:Spam" {
		t.Errorf("choice %+v", got)
	}
	if got := e.rest.Methods(); len(got) != 0 {
		t.Errorf("Discord calls %v", got)
	}
}

// TestReasonSuggestionsFor: every command with a reason suggests, to who may run it; no other option does.
func TestReasonSuggestionsFor(t *testing.T) {
	t.Parallel()
	e := newReasonsEnv(t, SavedReason{"Spam", "No advertising"})
	for _, cmd := range reasonCommands() {
		if got := e.suggestions(t, cmd, "reason", "", staffRole); len(got) != 1 {
			t.Errorf("/%s: %+v", cmd, got)
		}
		if got := e.suggestions(t, cmd, "reason", ""); len(got) != 0 {
			t.Errorf("/%s without its capability: %+v", cmd, got)
		}
	}
	if got := e.suggestions(t, "timeout", "duration", "", staffRole); len(got) != 0 {
		t.Errorf("a duration: %+v", got)
	}
	if got := newReasonsEnv(t).suggestions(t, "kick", "reason", "", staffRole); len(got) != 0 {
		t.Errorf("none saved: %+v", got)
	}
}

// TestReasonSuggestionShown: at most 100 UTF-16 units, no emoji or mention cut in two, a channel by its
// name as far as the member sees it; a value within Discord's 100 whatever the name.
func TestReasonSuggestionShown(t *testing.T) {
	t.Parallel()
	x := func(n int) string { return strings.Repeat("x", n) }
	name := strings.Repeat("😀", maxReasonName)
	many := make([]SavedReason, maxSavedReasons)
	for i := range many {
		many[i] = SavedReason{fmt.Sprintf("r%d", i), "x"}
	}
	for _, tt := range []struct {
		name  string
		saved SavedReason
		roles []snowflake.ID
		want  string
	}{
		{"fits", SavedReason{"n", x(97)}, []snowflake.ID{staffRole}, "n: " + x(97)},
		{"too long", SavedReason{"n", x(98)}, []snowflake.ID{staffRole}, "n: " + x(96) + "…"},
		{"a long name", SavedReason{name, x(maxSavedReason)}, []snowflake.ID{staffRole}, name + ": " + x(33) + "…"},
		{"units over, characters not", SavedReason{"🚫 Spam", x(92)}, []snowflake.ID{staffRole}, "🚫 Spam: " + x(90) + "…"},
		{"a mention where the units end", SavedReason{"🚫 Spam", x(80) + "<@1215000000000000077>"}, []snowflake.ID{staffRole}, "🚫 Spam: " + x(80) + "…"},
		{"an emoji at the cut", SavedReason{"n", x(90) + "<:wave:1215000000000000077>"}, []snowflake.ID{staffRole}, "n: " + x(90) + "…"},
		{"a mention at the cut", SavedReason{"n", x(90) + "<@1215000000000000077>"}, []snowflake.ID{staffRole}, "n: " + x(90) + "…"},
		{"a channel", SavedReason{"n", fmt.Sprintf("See <#%d>.", general)}, []snowflake.ID{staffRole}, "n: See #general."},
		{"a hidden channel", SavedReason{"n", fmt.Sprintf("See <#%d>.", noView)}, []snowflake.ID{staffRole}, fmt.Sprintf("n: See <#%d>.", noView)},
		{"no channel", SavedReason{"n", "See <#99999999999999999999> and <#5>."}, []snowflake.ID{staffRole}, "n: See <#99999999999999999999> and <#5>."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newReasonsEnv(t, tt.saved)
			e.client.Caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID, Permissions: discord.PermissionViewChannel})
			e.cacheChannel(channelJSON(general))
			e.cacheChannel(channelJSON(noView))
			got := e.suggestions(t, "warn", "reason", "", tt.roles...)
			if len(got) != 1 || got[0].Name != tt.want || got[0].Value != "saved:"+tt.saved.Name {
				t.Fatalf("%+v, want %q", got, tt.want)
			}
			if n := discordfmt.Units(got[0].Name); n > 100 {
				t.Errorf("%d UTF-16 units", n)
			}
		})
	}
	if got := newReasonsEnv(t, many...).suggestions(t, "warn", "reason", "", staffRole); len(got) != maxSavedReasons {
		t.Errorf("%d of %d", len(got), maxSavedReasons)
	}
}

// TestReasonPicked: each command puts in the whole saved reason, whatever the case of the name: the
// case and the DM get all of it, the audit log what fits.
func TestReasonPicked(t *testing.T) {
	t.Parallel()
	full := strings.Repeat("ab ", 170) + "z!"
	if len(full) != maxSavedReason {
		t.Fatalf("%d characters", len(full))
	}
	for _, cmd := range reasonCommands() {
		t.Run(cmd, func(t *testing.T) {
			t.Parallel()
			e := newReasonsEnv(t, SavedReason{"Other", "x"}, SavedReason{"Too loud", full})
			if cmd == "reason" {
				e.openCases(t, 1)
				ev, got := reasonCmd(e.client, 1, "saved:too LOUD", staffID, staffRole)
				e.host.OnEvent(ev)
				if msg := content(t, got); strings.Contains(msg, "not found") {
					t.Errorf("answer %q", msg)
				}
			} else {
				if cmd == "unban" {
					e.rest.SetBanned(memberID)
				}
				a := validArgs(cmd)
				a.reason = ptr("saved:too LOUD")
				ev, _ := actionCmd(e.client, a, staffID, staffRole)
				e.host.OnEvent(ev)
			}
			if c := e.getCase(t, 1); c.Reason != full {
				t.Errorf("the case has %q", c.Reason)
			}
			for _, dm := range e.dms(memberID) {
				if !strings.Contains(fmt.Sprintf("%+v", dm.Embeds), full) {
					t.Errorf("the DM has %+v", dm.Embeds)
				}
			}
			for _, c := range e.rest.Calls() {
				if c.Reason != "" && (len([]rune(c.Reason)) != maxAuditReason || !strings.Contains(c.Reason, "By someone: ab ab")) {
					t.Errorf("the audit log has %q", c.Reason)
				}
			}
		})
	}
}

// TestReasonMarker: only the exact value of a suggestion is looked up; one whose reason is gone does
// nothing, and anything else is the reason itself.
func TestReasonMarker(t *testing.T) {
	t.Parallel()
	const gone = "Saved reason not found."
	long := strings.Repeat("é", maxReasonName)
	for _, tt := range []struct {
		typed, want string // the case's reason, or the refusal
		refused     bool
	}{
		{typed: "saved:Spam", want: "No advertising"},
		{typed: "saved:" + long, want: "Long name"},
		{typed: "saved:gone", want: gone, refused: true},
		{typed: "saved:" + strings.Repeat("x", maxReasonName), want: gone, refused: true},
		{typed: "saved:" + strings.Repeat("x", maxReasonName+1), want: "saved:" + strings.Repeat("x", maxReasonName+1)},
		{typed: "saved: see the log", want: "saved: see the log"},
		{typed: "saved:", want: "saved:"},
		{typed: "Saved:Spam", want: "Saved:Spam"},
		{typed: "is saved:Spam", want: "is saved:Spam"},
		{typed: "Spam", want: "Spam"},
		{typed: "saved:Spam, and more than a name can be", want: "saved:Spam, and more than a name can be"},
	} {
		t.Run(tt.typed, func(t *testing.T) {
			t.Parallel()
			e := newReasonsEnv(t, SavedReason{"Spam", "No advertising"}, SavedReason{long, "Long name"})
			ev, got := warnCmd(e.client, warnArgs{target: target{id: memberID, member: true}, reason: tt.typed}, staffID, staffRole)
			e.host.OnEvent(ev)
			if tt.refused {
				if msg := content(t, got); msg != tt.want {
					t.Errorf("answer %q, want %q", msg, tt.want)
				}
				if e.countCases(t) != 0 || len(e.rest.Methods()) != 0 {
					t.Errorf("something was done: %v", e.rest.Methods())
				}
				return
			}
			if c := e.getCase(t, 1); c.Reason != tt.want {
				t.Errorf("reason %q, want %q", c.Reason, tt.want)
			}
		})
	}
	e := newReasonsEnv(t)
	e.openCases(t, 1)
	ev, got := reasonCmd(e.client, 1, "saved:gone", staffID, staffRole)
	e.host.OnEvent(ev)
	if msg := content(t, got); msg != gone || e.getCase(t, 1).Reason != "reason 1" {
		t.Errorf("/reason: %q", msg)
	}
}

// TestReasonMarkerElsewhere: what isn't one of those commands keeps the marker as text. (The lockdown:
// TestLockdownCommands.)
func TestReasonMarkerElsewhere(t *testing.T) {
	t.Parallel()
	const typed = "saved:Spam"
	saved := []SavedReason{{"Spam", "No advertising"}}
	for name, act := range map[string]func(t *testing.T, e testEnv){
		"dashboard": func(t *testing.T, e testEnv) {
			t.Helper()
			e.rest.SetMember(memberOf(memberID))
			if d := e.send(t, change{path: PathWarn, value: memberID.String(), body: `{"reason":"saved:Spam"}`}); d.err != nil || d.status != 200 {
				t.Fatalf("%+v", d)
			}
		},
		"note": func(t *testing.T, e testEnv) {
			t.Helper()
			ev, _ := noteCmd(e.client, memberID, typed, staffID, staffRole)
			e.host.OnEvent(ev)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newReasonsEnv(t, saved...)
			act(t, e)
			if c := e.getCase(t, 1); c.Reason != typed {
				t.Errorf("reason %q", c.Reason)
			}
		})
	}
	t.Run("saved command", func(t *testing.T) {
		t.Parallel()
		e := newSavedEnv(t, envOpts{})
		e.set.p.Store(&Settings{
			SavedReasons:  saved,
			SavedCommands: []SavedCommand{{Name: "loud", Command: ActionWarn, Reason: typed, Roles: []snowflake.ID{helperRole}}},
		})
		e.call(t, savedMsg(memberOf(helperID, helperRole), "!loud "+mention(memberID)))
		if c := e.getCase(t, 1); c.Reason != typed {
			t.Errorf("reason %q", c.Reason)
		}
	})
	t.Run("lock", func(t *testing.T) {
		t.Parallel()
		e := newLockEnv(t, true)
		ev, _ := commandIn(e.client, general, "lock", `{"type":3,"name":"reason","value":"saved:Spam"}`, testNow(), staffID, staffRole)
		e.host.OnEvent(ev)
		if r := e.lastOf(t, ActionLock); r.reason != typed {
			t.Errorf("reason %q", r.reason)
		}
	})
}

// TestSavedReasonsList: the dialogs' list, in the settings' order; an empty one is no null.
func TestSavedReasonsList(t *testing.T) {
	t.Parallel()
	e := newReasonsEnv(t, SavedReason{"b", "two"}, SavedReason{"a", "one"})
	if d := e.send(t, change{path: PathReasons}); d.body != `{"items":[{"name":"b","reason":"two"},{"name":"a","reason":"one"}]}` {
		t.Errorf("%s", d.body)
	}
	if d := newReasonsEnv(t).send(t, change{path: PathReasons}); d.body != `{"items":[]}` {
		t.Errorf("%s", d.body)
	}
}

func TestSettingsSavedReasons(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		in   []SavedReason
		want string
	}{
		{"none", nil, ""},
		{"valid", []SavedReason{{"Off topic", "x"}, {"Off-topic", "x"}}, ""},
		{"same without case", []SavedReason{{"Off topic", "x"}, {"off TOPIC", "y"}}, "saved_reasons.2.name: is the same as in item 1"},
		{"same composed", []SavedReason{{"é", "x"}, {"e\u0301", "x"}}, "saved_reasons.2.name: is the same as in item 1"},
		{"a name on two lines", []SavedReason{{"a\nb", "x"}}, `saved_reasons.1.name: must not contain "\n"`},
		{"two lines", []SavedReason{{"a", "x\ny"}}, `saved_reasons.1.reason: must not contain "\n"`},
	} {
		err := Settings{SavedReasons: tt.in}.Validate()
		if (err == nil) != (tt.want == "") || err != nil && !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", tt.name, err, tt.want)
		}
		var fe core.FieldError
		if err != nil && !errors.As(err, &fe) {
			t.Errorf("%s: %T isn't a FieldError", tt.name, err)
		}
	}
	if maxSavedReason != cases.MaxReason {
		t.Errorf("a saved reason holds %d characters, a case's %d", maxSavedReason, cases.MaxReason)
	}
}
