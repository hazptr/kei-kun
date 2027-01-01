package filing

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// The members, with accounts from 2024.
const (
	alice snowflake.ID = 1215000000000000010
	bob   snowflake.ID = 1215000000000000011
)

// shown is what an interaction was answered with.
type shown struct {
	kind    discord.InteractionResponseType
	text    string // content, embed title, description and fields
	buttons map[string]string
	styles  map[string]discord.ButtonStyle
	rows    []string // the buttons and the select's placeholder of each row
	picks   []string // the select's values
	modal   *discord.ModalCreate
	files   int
}

// router is the module's Discord surface as the host mounts it.
func (e *env) router() *handler.Mux {
	r := handler.New()
	r.Error(func(_ *handler.InteractionEvent, err error) { e.t.Errorf("interaction: %v", err) })
	r.NotFound(func(ev *handler.InteractionEvent) error {
		e.t.Errorf("no handler for %+v", ev.Interaction)
		return nil
	})
	e.s.Mount(r, "issue")
	r.Route("/github", e.s.Components)
	return r
}

// interact sends an interaction by user and returns the answer; onCard: from a message of the bot's.
func (e *env) interact(typ int, user snowflake.ID, data string, onCard bool) shown {
	e.t.Helper()
	msg := ""
	if onCard && e.public {
		msg = `"message":{"id":"77","channel_id":"5","flags":0,"author":{"id":"2","username":"bot"},"components":[]},`
	} else if onCard {
		msg = `"message":{"id":"77","channel_id":"5","flags":64,"author":{"id":"2","username":"bot"},"components":[]},`
	}
	nick := "null"
	if e.nick != "" {
		nick = strconv.Quote(e.nick)
	}
	payload := fmt.Sprintf(`{"type":%d,"id":"1","application_id":"2","token":"token-%d","guild_id":"%d","channel_id":"5",%s
		"channel":{"id":"5","type":0,"guild_id":"%d","name":"general"},
		"member":{"user":{"id":"%d","username":"user%d"},"nick":%s,"roles":[],"permissions":"0","joined_at":"2025-01-01T00:00:00Z"},
		"locale":"en-US","data":%s}`, typ, user, testGuild, msg, testGuild, user, user%100, nick, data)
	ev, got := discordtest.Interaction(e.disc, payload)
	e.router().OnEvent(ev)
	all := got.All()
	if len(all) != 1 {
		e.t.Fatalf("%s: %d answers, want one", data, len(all))
	}
	return look(e.t, all[0])
}

// look reads an answer, checked against Discord's limits.
func look(tb testing.TB, r discordtest.Response) shown {
	tb.Helper()
	out := shown{kind: r.Type, buttons: map[string]string{}, styles: map[string]discord.ButtonStyle{}}
	var rows []discord.LayoutComponent
	var embeds []discord.Embed
	switch d := r.Data.(type) {
	case discord.MessageCreate:
		if !d.Flags.Has(discord.MessageFlagEphemeral) {
			tb.Error("a public answer")
		}
		out.text, rows, embeds, out.files = d.Content, d.Components, d.Embeds, len(d.Files)
	case discord.MessageUpdate:
		out.text, rows, embeds, out.files = *d.Content, *d.Components, *d.Embeds, len(d.Files)
	case discord.ModalCreate:
		out.modal = &d
		checkModal(tb, &d)
	case discord.AutocompleteResult:
		for _, c := range d.Choices {
			if s, ok := c.(discord.AutocompleteChoiceString); ok {
				out.buttons[s.Name] = s.Value
			}
		}
	}
	if len(rows) > 5 {
		tb.Errorf("%d rows", len(rows))
	}
	for _, row := range rows {
		ar, ok := row.(discord.ActionRowComponent)
		if !ok || len(ar.Components) == 0 || len(ar.Components) > 5 {
			tb.Fatalf("row %+v", row)
		}
		var labels []string
		for _, c := range ar.Components {
			if in, ok := c.(discord.InteractiveComponent); !ok || len(in.GetCustomID()) > 100 {
				tb.Errorf("component %+v", c)
			}
			switch c := c.(type) {
			case discord.ButtonComponent:
				if n := discordfmt.Units(c.Label); n == 0 || n > 80 {
					tb.Errorf("a button of %d", n)
				}
				out.buttons[c.Label], out.styles[c.Label] = c.CustomID, c.Style
				labels = append(labels, c.Label)
			case discord.StringSelectMenuComponent:
				out.buttons["select"] = c.CustomID
				labels = append(labels, c.Placeholder)
				for _, o := range c.Options {
					out.picks = append(out.picks, o.Value)
				}
			}
		}
		out.rows = append(out.rows, strings.Join(labels, " | "))
	}
	if n := discordfmt.Units(out.text); n > 2000 {
		tb.Errorf("content of %d", n)
	}
	total := 0
	for i := range embeds {
		em := &embeds[i]
		if n := discordfmt.Units(em.Description); n > 4096 {
			tb.Errorf("a description of %d", n)
		}
		out.text += "\n" + em.Title + "\n" + em.Description
		for _, f := range em.Fields {
			out.text += "\n" + f.Name + ": " + f.Value
		}
		if total += discordfmt.Units(em.Title) + discordfmt.Units(em.Description); total > 6000 {
			tb.Errorf("embeds of %d", total)
		}
	}
	out.text = strings.TrimSpace(out.text)
	return out
}

func (e *env) command(user snowflake.ID, sub, form string) shown {
	e.t.Helper()
	return e.commandWith(user, sub, map[string]string{"form": form})
}

// commandWith sends /issue sub with its options, those of "" left out.
func (e *env) commandWith(user snowflake.ID, sub string, options map[string]string) shown {
	e.t.Helper()
	var opts []string
	for name, v := range options {
		if v != "" {
			opts = append(opts, fmt.Sprintf(`{"type":3,"name":%q,"value":%q}`, name, v))
		}
	}
	return e.interact(2, user, fmt.Sprintf(`{"type":1,"id":"4","name":"issue","options":[{"type":1,"name":%q,"options":[%s]}]}`, sub, strings.Join(opts, ",")), false)
}

func (e *env) press(user snowflake.ID, id string) shown {
	e.t.Helper()
	if id == "" {
		e.t.Fatal("no such button")
	}
	return e.interact(3, user, fmt.Sprintf(`{"custom_id":%q,"component_type":2}`, id), true)
}

func (e *env) pick(user snowflake.ID, id, value string) shown {
	e.t.Helper()
	return e.interact(3, user, fmt.Sprintf(`{"custom_id":%q,"component_type":3,"values":[%q]}`, id, value), true)
}

// inputs are the custom IDs of a modal's inputs, in order.
func inputs(m *discord.ModalCreate) []discord.InteractiveComponent {
	var out []discord.InteractiveComponent
	for _, c := range m.Components {
		if l, ok := c.(discord.LabelComponent); ok {
			if in, ok := l.Component.(discord.InteractiveComponent); ok {
				out = append(out, in)
			}
		}
	}
	return out
}

// fill submits a modal; values are its inputs' in order: a text, or the values chosen.
func (e *env) fill(user snowflake.ID, m *discord.ModalCreate, onCard bool, values ...any) shown {
	e.t.Helper()
	if m == nil {
		e.t.Fatal("no modal")
	}
	in := inputs(m)
	if len(in) != len(values) {
		e.t.Fatalf("%d values for %d inputs", len(values), len(in))
	}
	parts := make([]string, len(in))
	for i, c := range in {
		field, typ := "value", 4
		if _, ok := values[i].([]string); ok {
			field, typ = "values", int(c.Type())
		}
		v, err := json.Marshal(values[i])
		if err != nil {
			e.t.Fatal(err)
		}
		parts[i] = fmt.Sprintf(`{"type":18,"id":%d,"component":{"type":%d,"id":%d,"custom_id":%q,%q:%s}}`, 2*i+1, typ, 2*i+2, c.GetCustomID(), field, v)
	}
	return e.interact(5, user, fmt.Sprintf(`{"custom_id":%q,"components":[%s]}`, m.CustomID, strings.Join(parts, ",")), onCard)
}

// ready connects the account to Example/App, reads its forms and switches filing on with them.
func (e *env) ready(files ...string) {
	e.t.Helper()
	e.connect(tokenA, "example/app")
	e.step()
	e.set = DefaultSettings()
	e.set.Mode = ModeOn
	if len(files) == 0 {
		files = []string{"bug.yml"}
	}
	for _, f := range files {
		e.set.Forms = append(e.set.Forms, FormRef{Form: "example/app/" + f})
	}
}

// The texts after Send.
const (
	textSending = "Sending your report. This takes a few seconds."
	textSaved   = "**Your report is saved and will be sent by itself.** You don't have to do anything. You'll get a message when it is sent."
	textSent    = "**Sent. Thank you!** Here is your report: "
	textUnsent  = "**Almost done. Your report is NOT sent yet.**"
	textGone    = "This report isn't here any more. Please start again."
	textChanged = "**Your report was NOT sent, because something in it changed. Check it again, then press Send.**"
	textLeft    = "**You still have a report that is NOT sent.** Send it, or start a new one."

	mineWaiting = "Waiting. It will be sent by itself."
	textWaits   = "This was already reported and will be sent soon. You don't have to do anything."
)

// write fills in the simple form and returns the message before sending.
func (e *env) write(user snowflake.ID, title, what string) shown {
	e.t.Helper()
	return e.fill(user, e.start(user), false, title, what)
}

// start is a new issue's window, in place of the draft there is.
func (e *env) start(user snowflake.ID) *discord.ModalCreate {
	e.t.Helper()
	got := e.command(user, "new", "")
	if got.modal == nil {
		got = e.press(user, got.buttons["Delete it and start a new one"])
	}
	return got.modal
}

// file submits an issue.
func (e *env) file(user snowflake.ID, title string) {
	e.t.Helper()
	got := e.press(user, e.write(user, title, "It broke "+title).buttons["Send"])
	if got.text != textSending {
		e.t.Fatalf("submit %s: %q", title, got.text)
	}
}

// ready2 is ready with a second repository, whose form is Docs.
func (e *env) ready2() {
	e.t.Helper()
	e.gh.edit(func() {
		e.gh.repos[1].files = map[string]string{"docs.yml": strings.Replace(simpleForm, "Bug", "Docs", 1)}
	})
	e.connect(tokenA, "example/app", "example/docs")
	e.step()
	e.set = DefaultSettings()
	e.set.Mode, e.set.Forms = ModeOn, []FormRef{{Form: "example/app/bug.yml"}, {Form: "example/docs/docs.yml"}}
}

// submit writes an issue with form and submits it.
func (e *env) submit(user snowflake.ID, form, title string) shown {
	e.t.Helper()
	m := e.command(user, "new", form)
	return e.press(user, e.fill(user, m.modal, false, title, "It broke "+title).buttons["Send"])
}

// TestHandlerBound: the service made for the bot gives a handler's statements db.HandlerTimeout, which
// newEnv lifts.
func TestHandlerBound(t *testing.T) {
	t.Parallel()
	before := time.Now()
	ctx, cancel := New(Deps{}).bound(t.Context())
	defer cancel()
	at, ok := ctx.Deadline()
	if lasts := at.Sub(before); !ok || lasts < db.HandlerTimeout || at.After(time.Now().Add(db.HandlerTimeout)) {
		t.Errorf("ends after %v, %t", lasts, ok)
	}
}

// work runs the send job once.
func (e *env) work() time.Time {
	e.t.Helper()
	next, err := e.s.sendStep(e.t.Context(), &e.send)
	if err != nil {
		e.t.Fatal(err)
	}
	return next
}

// workFor runs the send job as it would for d, up to what is due.
func (e *env) workFor(d time.Duration) {
	e.t.Helper()
	end := e.clk.Now().Add(d)
	for range 5000 {
		next := e.work()
		if next.After(end) {
			e.clk.Advance(end.Sub(e.clk.Now()))
			return
		}
		e.clk.Advance(max(next.Sub(e.clk.Now()), time.Millisecond))
	}
	e.t.Fatal("the job doesn't rest")
}

// restart is a new process over the same database.
func (e *env) restart() {
	e.t.Helper()
	e.s = e.service("discord secret")
	e.send = sender{posted: map[time.Duration]time.Time{}}
	if err := e.s.parseForms(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
}

// states are the filings' states by title: "status reason".
func (e *env) states() map[string]string {
	e.t.Helper()
	out := map[string]string{}
	for _, u := range []snowflake.ID{alice, bob} {
		fs, err := memberFilings(e.t.Context(), e.pool, testGuild, u, 100)
		if err != nil {
			e.t.Fatal(err)
		}
		for i := range fs {
			out[fs[i].title] = strings.TrimSpace(string(fs[i].status) + " " + string(fs[i].reason))
		}
	}
	return out
}

func (e *env) wantState(title, want string) {
	e.t.Helper()
	if got := e.states()[title]; got != want {
		e.t.Errorf("%s is %q, want %q", title, got, want)
	}
}

func (e *env) wantMade(titles ...string) {
	e.t.Helper()
	if got := e.gh.titles(); !slices.Equal(got, titles) {
		e.t.Errorf("issues %q, want %q", got, titles)
	}
}

func (e *env) sql(query string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.t.Context(), query, args...); err != nil {
		e.t.Fatal(err)
	}
}

// checkModal checks a modal against Discord's limits.
func checkModal(tb testing.TB, m *discord.ModalCreate) {
	tb.Helper()
	units := func(s string) int { return len([]rune(s)) }
	if units(m.Title) > 45 || m.Title == "" || len(m.CustomID) > 100 || len(m.Components) == 0 || len(m.Components) > 5 {
		tb.Errorf("modal %q %q with %d parts", m.Title, m.CustomID, len(m.Components))
	}
	ids := map[string]bool{}
	for _, c := range m.Components {
		l, ok := c.(discord.LabelComponent)
		if !ok {
			if t, isText := c.(discord.TextDisplayComponent); !isText || t.Content == "" {
				tb.Errorf("part %+v", c)
			}
			continue
		}
		if l.Label == "" || units(l.Label) > 45 || units(l.Description) > 100 {
			tb.Errorf("label %q %q", l.Label, l.Description)
		}
		in, ok := l.Component.(discord.InteractiveComponent)
		if !ok || in.GetCustomID() == "" || len(in.GetCustomID()) > 100 || ids[in.GetCustomID()] {
			tb.Fatalf("input %+v", l.Component)
		}
		ids[in.GetCustomID()] = true
		checkInput(tb, in)
	}
}

func checkInput(tb testing.TB, in discord.InteractiveComponent) {
	tb.Helper()
	least, most, count, defaults, required := 0, 0, 0, 0, false
	values := map[string]bool{}
	option := func(label, value string, on bool) {
		if label == "" || len([]rune(label)) > 100 || value == "" || len(value) > 100 || values[value] {
			tb.Errorf("option %q %q", label, value)
		}
		values[value] = true
		if on {
			defaults++
		}
	}
	limit := 25
	switch c := in.(type) {
	case discord.TextInputComponent:
		if len([]rune(c.Value)) > c.MaxLength || c.MaxLength > 4000 || len([]rune(c.Placeholder)) > 100 {
			tb.Errorf("text input %+v", c)
		}
		return
	case discord.StringSelectMenuComponent:
		least, most, count, required = *c.MinValues, c.MaxValues, len(c.Options), c.Required
		for _, o := range c.Options {
			option(o.Label, o.Value, o.Default)
		}
	case discord.CheckboxGroupComponent:
		limit = 10
		least, most, count, required = *c.MinValues, c.MaxValues, len(c.Options), c.Required
		for _, o := range c.Options {
			option(o.Label, o.Value, o.Default)
		}
	default:
		tb.Fatalf("input %T", in)
	}
	if count == 0 || count > limit || most < 1 || most > count || least > most || defaults > most || required != (least > 0) {
		tb.Errorf("%s: %d to %d of %d, %d chosen, required %v", in.GetCustomID(), least, most, count, defaults, required)
	}
}

func member(id snowflake.ID) discord.Member {
	return discord.Member{GuildID: testGuild, User: discord.User{ID: id, Username: "user"}}
}
