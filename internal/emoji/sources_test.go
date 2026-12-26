package emoji

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

// catFile is a file of the recorded "Cat" on 7TV's CDN.
func catFile(name string) string { return "https://cdn.7tv.app/emote/" + catID + "/" + name }

// bttvFileURL is a file of the BTTV emote bttvA.
func bttvFileURL(name string) string { return "https://cdn.betterttv.net/emote/" + bttvA + "/" + name }

// sevenTVInput is a 7TV emote's input, as a client would send it.
func sevenTVInput(id string) Input { return Input{Candidate: Candidate{Kind: Kind7TV, Ref: id}} }

// TestAdd7TV: a 7TV add reads the emote, downloads its largest file that fits by the listed
// sizes (3x AVIF: the 4x files and 3x WebP are listed over 256 KiB, never downloaded), names
// it by defaultName, takes the slot from the bytes, and logs the source and ID in the reason.
func TestAdd7TV(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := e.with7TV()
	e.http.serve(catFile("3x.avif"), served{body: avifImage("avis", "avif", "msf1")})
	// The client says static; the read and the bytes say animated.
	p, refusal, err := e.m.Prepare(t.Context(), actor(), sevenTVInput(catID), "")
	if err != nil || refusal.Kind != 0 || p.name != "Cat" || !p.sniff.Animated || p.sniff.Format != FormatAVIF || !p.in.Animated {
		t.Fatalf("prepare %+v %+v %v", p, refusal, err)
	}
	res, refusal, err := p.Run(t.Context())
	if err != nil || refusal.Kind != 0 || res.Emoji.Name != "Cat" {
		t.Fatalf("add %+v %+v %v", res, refusal, err)
	}
	if img := e.rest.EmojiCreates()[0].Image.String(); !strings.HasPrefix(img, "data:image/avif;base64,") {
		t.Errorf("image %.40s", img)
	}
	if got := e.http.urls(); !slices.Equal(got, []string{catFile("3x.avif")}) {
		t.Errorf("downloads %v", got)
	}
	if f.count("Emote") != 1 {
		t.Errorf("%d reads", f.count("Emote"))
	}
	if c := e.rest.Calls()[1]; c.Reason != fmt.Sprintf("someone (%d) via command: 7TV %s", actorID, catID) {
		t.Errorf("reason %q", c.Reason)
	}
	if line := e.posts.all()[0].post.Content; !strings.Contains(line, "· 7TV ·") {
		t.Errorf("log line %q", line)
	}
}

// TestAdd7TVStepsDown: a file larger than listed steps to the next; one 7TV lacks too.
func TestAdd7TVStepsDown(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.with7TV()
	e.http.serve(catFile("3x.avif"), served{body: pad(avifImage("avis", "avif"), maxImage+1)})
	e.http.serve(catFile("2x.webp"), served{status: http.StatusNotFound})
	e.http.serve(catFile("2x.avif"), served{body: webpImage(true, 900)})
	if _, refusal := e.add(t.Context(), sevenTVInput(catID), "cat2"); refusal.Kind != 0 {
		t.Fatalf("refused %+v", refusal)
	}
	if got := e.http.urls(); !slices.Equal(got, []string{catFile("3x.avif"), catFile("2x.webp"), catFile("2x.avif")}) {
		t.Errorf("downloads %v", got)
	}
}

// TestForged7TV: every surface naming an NSFW, a private, a deleted or an unknown 7TV emote is
// refused Not available. by Prepare's read, with nothing downloaded and nothing created: a
// forged Add button, a forged autocomplete value, the dashboard's ref and a link.
func TestForged7TV(t *testing.T) {
	t.Parallel()
	for _, id := range []string{nsfwID, privateID, deletedID, missingID} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			e := newCmdEnv(t)
			f := e.with7TV()
			// The Add button, its custom ID forged.
			e.button(addButtonID(id, "forged"), permsAdd)
			if got := e.lastEdit(); got != "Not available." {
				t.Errorf("button: %q", got)
			}
			// /emoji 7tv with a forged choice value.
			if got := e.deferred(e.slash(sub7TV, permsAdd, opt(optEmote, SevenTVValue(id)))); got != "Not available." {
				t.Errorf("autocomplete value: %q", got)
			}
			// /emoji add with its link.
			if got := e.deferred(e.slash(subAdd, permsAdd, opt(optEmoji, "https://7tv.app/emotes/"+id))); got != "Not available." {
				t.Errorf("link: %q", got)
			}
			// The dashboard's ref.
			body := errorOf(t, e.serve(http.MethodPost, PathEmoji, AddEmoji{Source: Source7TV, Ref: id, Name: "forged"}, "application/json", CapAdd),
				http.StatusConflict, CodeRefused)
			if body.Message != "Not available." {
				t.Errorf("dashboard: %q", body.Message)
			}
			if len(e.http.urls()) != 0 || slices.Contains(e.methods(), discordtest.MethodCreateEmoji) || f.count("Emote") != 4 {
				t.Errorf("downloads %v, calls %v, %d reads", e.http.urls(), e.methods(), f.count("Emote"))
			}
		})
	}
}

// TestSlash7TV: a choice's value previews the emote (its 3x AVIF, size and slot) with the Add
// button; Add defers an update first, adds and edits the message to the result, the button
// gone. Typed text is searched and its first result taken.
func TestSlash7TV(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	f := e.with7TV()
	e.http.serve(catFile("3x.avif"), served{body: avifImage("avis", "avif")})
	e.deferred(e.slash(sub7TV, permsAdd, opt(optEmote, SevenTVValue(catID))))
	mu := e.rest.Edits()[len(e.rest.Edits())-1]
	if mu.Embeds == nil || len(*mu.Embeds) != 1 || mu.Components == nil {
		t.Fatalf("preview %+v", mu)
	}
	em := (*mu.Embeds)[0]
	if em.Title != "Cat" || em.Image == nil || em.Image.URL != catFile("3x.avif") || len(em.Fields) != 2 ||
		em.Fields[0].Value != "96 px · 191 KiB" || em.Fields[1].Value != "Animated" {
		t.Errorf("embed %+v", em)
	}
	var ids []string
	for _, row := range *mu.Components {
		if r, ok := row.(discord.ActionRowComponent); ok {
			for _, c := range r.Components {
				if b, ok := c.(discord.ButtonComponent); ok {
					ids = append(ids, b.CustomID)
				}
			}
		}
	}
	if !slices.Equal(ids, []string{"/emoji/add/7tv/" + catID + "/Cat"}) {
		t.Errorf("buttons %v", ids)
	}
	if len(e.http.urls()) != 0 {
		t.Errorf("preview downloaded %v", e.http.urls())
	}
	got := e.button(ids[0], permsAdd)
	if len(got) != 1 || got[0].Type != discord.InteractionResponseTypeDeferredUpdateMessage {
		t.Fatalf("responses %+v, want a deferred update", got)
	}
	last := e.rest.Edits()[len(e.rest.Edits())-1]
	if *last.Content != "Added: "+e.created("Cat")+"." || last.Components == nil || len(*last.Components) != 0 || len(*last.Embeds) != 0 {
		t.Errorf("result %+v", last)
	}
	// Typed text: searched, the first result taken; a name given.
	e.deferred(e.slash(sub7TV, permsAdd, opt(optEmote, "cat"), opt(optName, "kitty")))
	if f.count("Search") != 1 {
		t.Errorf("%d searches", f.count("Search"))
	}
	if mu := e.rest.Edits()[len(e.rest.Edits())-1]; (*mu.Embeds)[0].Title != "kitty" {
		t.Errorf("typed: %+v", mu)
	}
	// A bad name is refused before the defer.
	if got := private(t, e.slash(sub7TV, permsAdd, opt(optEmote, "cat"), opt(optName, "a"))); got != msgNameInvalid().English() {
		t.Errorf("bad name: %q", got)
	}
}

// TestAutocomplete7TV: choices from the search, "name · animated" valued 7tv:<id>; Off.
// while 7TV is off; none while the budget's pause holds, without a request. The Off. choice
// submitted later isn't searched.
func TestAutocomplete7TV(t *testing.T) {
	t.Parallel()
	c := newClock()
	e := newCmdEnv(t, envOpts{now: c.Now})
	f := e.with7TV()
	got := e.autocomplete("ca", permsAdd)
	want := []discord.AutocompleteChoice{
		discord.AutocompleteChoiceString{Name: "Cat · animated", Value: "7tv:" + catID},
		discord.AutocompleteChoiceString{Name: "Cat · animated", Value: "7tv:01FYAADND000097X2PH7FSEZWJ"},
		discord.AutocompleteChoiceString{Name: "Cat", Value: "7tv:01GZE915N00003Y4J4V5GZZ3SG"},
	}
	if !slices.EqualFunc(got, want, func(a, b discord.AutocompleteChoice) bool {
		return a.ChoiceName() == b.ChoiceName() && fmt.Sprint(a) == fmt.Sprint(b)
	}) {
		t.Errorf("choices %+v", got)
	}
	low := recordedSearch(t)
	low.header = low.header.Clone()
	low.header.Set("X-Ratelimit-Search-Remaining", "3")
	f.set(func(f *fake7TV) { f.search = func(map[string]any) served { return low } })
	e.autocomplete("pepe", permsAdd)
	if got := e.autocomplete("pepe2", permsAdd); len(got) != 0 || f.count("Search") != 2 {
		t.Errorf("paused: %+v, %d searches", got, f.count("Search"))
	}
	e.set.Change(func(s *Settings) { s.SevenTV = false })
	if got := e.autocomplete("ca", permsAdd); len(got) != 1 || got[0].ChoiceName() != "Off." {
		t.Errorf("off: %+v", got)
	}
	if got := private(t, e.slash(sub7TV, permsAdd, opt(optEmote, "ca"))); got != "Off." {
		t.Errorf("/emoji 7tv off: %q", got)
	}
	if got := e.autocomplete("ca", permsPlain); len(got) != 0 {
		t.Errorf("without the permission: %+v", got)
	}
	// The Off. choice picked, 7TV back on: answered Off., never searched as text.
	e.set.Change(func(s *Settings) { s.SevenTV = true })
	searches := f.count("Search")
	e.deferred(e.slash(sub7TV, permsAdd, opt(optEmote, offChoice)))
	if mu := e.rest.Edits()[len(e.rest.Edits())-1]; *mu.Content != "Off." || f.count("Search") != searches {
		t.Errorf("stale Off. choice: %q, %d searches", *mu.Content, f.count("Search")-searches)
	}
}

// TestBTTVLinks: a BTTV link adds under the name given, its 3x WebP first; without a name it is
// refused before any download; a missing WebP steps on; the CDN failing answers BTTV
// unavailable. with no backoff; BTTV switched off refuses its links.
func TestBTTVLinks(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	link := "https://cdn.betterttv.net/emote/" + bttvA + "/3x.webp"
	if got := e.deferred(e.slash(subAdd, permsAdd, opt(optEmoji, link))); got != msgNameInvalid().English() {
		t.Errorf("no name: %q", got)
	}
	if len(e.http.urls()) != 0 {
		t.Fatalf("downloaded %v", e.http.urls())
	}
	e.http.serve(bttvFileURL("3x.webp"), served{status: http.StatusNotFound})
	e.http.serve(bttvFileURL("2x.webp"), served{body: webpImage(false, 900)})
	if got := e.deferred(e.slash(subAdd, permsAdd, opt(optEmoji, "https://betterttv.com/emotes/"+bttvA), opt(optName, "feels"))); got != "Added: "+e.created("feels")+"." {
		t.Errorf("page link: %q", got)
	}
	if got := e.http.urls(); !slices.Equal(got, []string{bttvFileURL("3x.webp"), bttvFileURL("2x.webp")}) {
		t.Errorf("downloads %v", got)
	}
	e.http.serve(bttvFileURL("3x.webp"), served{status: http.StatusBadGateway})
	for range 2 {
		if got := e.deferred(e.slash(subAdd, permsAdd, opt(optEmoji, link), opt(optName, "again"))); got != "BTTV unavailable." {
			t.Errorf("CDN down: %q", got)
		}
	}
	e.set.Change(func(s *Settings) { s.BTTV = false })
	if got := e.deferred(e.slash(subAdd, permsAdd, opt(optEmoji, link), opt(optName, "again"))); got != "Off." {
		t.Errorf("off: %q", got)
	}
}

// TestAdd7TVOutage: while 7TV backs off a 7TV add is refused 7TV unavailable. without a request;
// Discord emoji still add.
func TestAdd7TVOutage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := e.with7TV()
	f.set(func(f *fake7TV) { f.emotes[catID] = served{status: http.StatusBadGateway} })
	_, refusal := e.add(t.Context(), sevenTVInput(catID), "")
	if refusal.Kind != SourceUnavailable || refusal.Msg.English() != "7TV unavailable." {
		t.Fatalf("refusal %+v", refusal)
	}
	before := e.http.apiPosts()
	if _, refusal = e.add(t.Context(), sevenTVInput(catID), ""); refusal.Kind != SourceUnavailable || e.http.apiPosts() != before {
		t.Errorf("during the backoff %+v, %d requests", refusal, e.http.apiPosts()-before)
	}
	e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(100)})
	if _, refusal = e.add(t.Context(), discordInput(emojiA, false, "still"), ""); refusal.Kind != 0 {
		t.Errorf("discord add %+v", refusal)
	}
}

// TestHealth: Degraded with the next try while 7TV's backoff runs; the search
// pause only after a minute.
func TestHealth(t *testing.T) {
	t.Parallel()
	c := newClock()
	e := newEnv(t, envOpts{now: c.Now})
	f := e.with7TV()
	fresh := e.m.Health(t.Context())
	if h := fresh; len(h.Problems) != 0 || len(h.Groups) != 0 {
		t.Errorf("fresh %+v", h)
	}
	f.set(func(f *fake7TV) { f.emotes[catID] = served{status: http.StatusServiceUnavailable} })
	_, _ = e.m.seven.emote(t.Context(), catID)
	down := e.m.Health(t.Context())
	if h := down; h.Worst() != core.StateDegraded || healthtest.Problem(&h.Problems[0]) != "! degraded 7TV can't be reached, retry 2026-12-21T12:00:30Z" {
		t.Errorf("down %+v", h)
	}
	c.Advance(30 * time.Second)
	low := recordedSearch(t)
	low.header = low.header.Clone()
	low.header.Set("X-Ratelimit-Search-Remaining", "0")
	low.header.Set("X-Ratelimit-Search-Reset", "600")
	f.set(func(f *fake7TV) { f.search = func(map[string]any) served { return low } })
	if _, err := e.m.seven.search(t.Context(), "cat", sortTopAllTime, 1, 3); err != nil {
		t.Fatal(err)
	}
	if h := e.m.Health(t.Context()); len(h.Problems) != 0 {
		t.Errorf("paused under a minute %+v", h)
	}
	c.Advance(time.Minute + time.Second)
	paused := e.m.Health(t.Context())
	if h := paused; healthtest.Problems(&h) != "7TV search paused: too many requests" {
		t.Errorf("paused %+v", h)
	}
	e.m.mu.Lock()
	e.m.slots.list, e.m.slots.at = []discord.Emoji{{Name: "a"}, {Name: "b", Animated: true}}, c.Now()
	e.m.paused = c.Now().Add(time.Hour)
	e.m.mu.Unlock()
	changesPaused := e.m.Health(t.Context())
	used := newEnv(t, envOpts{now: c.Now})
	used.m.uses = newUses(c.Now, 0)
	used.m.uses.add(member(1), emojiA)
	full := used.m.Health(t.Context())
	used.store().fail(errors.New("down"))
	for range 2 {
		if err := used.m.saveUses(t.Context()); err == nil {
			t.Error("saved")
		}
		c.Advance(saveUsesEvery)
	}
	notSaved := used.m.Health(t.Context())
	healthtest.Golden(t, []healthtest.Case{
		{Name: "fresh", Health: fresh},
		{Name: "7TV down", Health: down},
		{Name: "search paused", Health: paused},
		{Name: "changes paused", Health: changesPaused},
		{Name: "too many uses", Health: full},
		{Name: "uses not saved either", Health: notSaved},
	})
}

// button presses customID on a message carrying it.
func (e *cmdEnv) button(customID string, perms discord.Permissions) []discordtest.Response {
	e.t.Helper()
	msg := fmt.Sprintf(`,"message":{"id":"901","channel_id":"%d","content":"","type":0,"timestamp":"2026-12-21T10:00:00Z",
		"author":{"id":"%d","username":"bot"},"flags":64,
		"components":[{"type":1,"components":[{"type":2,"style":1,"label":"Add","custom_id":%q}]}]}`,
		chanA, discordtest.SelfID, customID)
	return e.runWith(3, fmt.Sprintf(`{"custom_id":%q,"component_type":2}`, customID), msg, perms)
}

// autocomplete is /emoji 7tv's autocomplete for typed, its choices.
func (e *cmdEnv) autocomplete(typed string, perms discord.Permissions) []discord.AutocompleteChoice {
	e.t.Helper()
	got := e.run(4, fmt.Sprintf(`{"type":1,"id":"4","name":"emoji","options":[{"type":1,"name":%q,"options":[{"type":3,"name":%q,"value":%q,"focused":true}]}]}`,
		sub7TV, optEmote, typed), perms)
	if len(got) != 1 {
		e.t.Fatalf("responses %+v", got)
	}
	r, ok := got[0].Data.(discord.AutocompleteResult)
	if !ok {
		e.t.Fatalf("response %+v", got[0])
	}
	return r.Choices
}

// lastEdit is the last edit's content.
func (e *cmdEnv) lastEdit() string {
	e.t.Helper()
	edits := e.rest.Edits()
	if len(edits) == 0 || edits[len(edits)-1].Content == nil {
		e.t.Fatalf("edits %+v", edits)
	}
	return *edits[len(edits)-1].Content
}
