package emoji

import (
	"fmt"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// manage is /emoji-manage <sub> with options.
func (e *cmdEnv) manage(sub string, perms discord.Permissions, opts ...string) []discordtest.Response {
	e.t.Helper()
	return e.run(2, fmt.Sprintf(`{"type":1,"id":"4","name":"emoji-manage","options":[{"type":1,"name":%q,"options":[%s]}]}`,
		sub, strings.Join(opts, ",")), perms)
}

// manageChoices is /emoji-manage <sub>'s autocomplete for typed, its choices.
func (e *cmdEnv) manageChoices(sub, typed string) []discord.AutocompleteChoice {
	e.t.Helper()
	got := e.run(4, fmt.Sprintf(`{"type":1,"id":"4","name":"emoji-manage","options":[{"type":1,"name":%q,"options":[{"type":3,"name":%q,"value":%q,"focused":true}]}]}`,
		sub, optEmoji, typed), permsManage)
	if len(got) != 1 {
		e.t.Fatalf("responses %+v", got)
	}
	r, ok := got[0].Data.(discord.AutocompleteResult)
	if !ok {
		e.t.Fatalf("response %+v", got[0])
	}
	return r.Choices
}

// lastComponents are the last edit's components.
func (e *cmdEnv) lastComponents() []discord.LayoutComponent {
	e.t.Helper()
	edits := e.rest.Edits()
	if len(edits) == 0 || edits[len(edits)-1].Components == nil {
		return nil
	}
	return *edits[len(edits)-1].Components
}

// TestSlashRename: /emoji-manage rename by a choice's ID or a typed name, any case; a name two
// emoji share in different cases is refused, as is an ID the server lacks.
func TestSlashRename(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.server()
	if got := e.deferred(e.manage(subRename, permsManage, opt(optEmoji, emojiA.String()), opt(optName, "dance"))); got != fmt.Sprintf("Renamed to <:dance:%d>.", emojiA) {
		t.Errorf("by ID %q", got)
	}
	if got := e.deferred(e.manage(subRename, permsManage, opt(optEmoji, "PARTY"), opt(optName, "party"))); got != fmt.Sprintf("Renamed to <a:party:%d>.", emojiB) {
		t.Errorf("by name %q", got)
	}
	if got := e.deferred(e.manage(subRename, permsManage, opt(optEmoji, "party"), opt(optName, "party"))); got != "Unchanged." {
		t.Errorf("unchanged %q", got)
	}
	if got := e.deferred(e.manage(subRename, permsManage, opt(optEmoji, "1215000000000000999"), opt(optName, "forged"))); got != "Emoji not found." {
		t.Errorf("forged ID %q", got)
	}
	e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{{ID: emojiA, Name: "cat"}, {ID: emojiB, Name: "Cat"}})
	e.m.slots = slotCache{}
	if got := e.deferred(e.manage(subRename, permsManage, opt(optEmoji, "CAT"), opt(optName, "dog"))); got != "Several emoji named CAT: pick one from the list." {
		t.Errorf("ambiguous %q", got)
	}
	if posts := e.posts.all(); len(posts) != 2 || !strings.HasSuffix(posts[0].post.Content, fmt.Sprintf("by <@%d>", actorID)) {
		t.Errorf("posts %+v", posts)
	}
}

// TestSlashDelete: the confirmation with its Delete button carrying the ID; the press deletes and
// edits the message to the result, its button gone; a forged ID is refused.
func TestSlashDelete(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.server()
	got := e.deferred(e.manage(subDelete, permsManage, opt(optEmoji, "blob")))
	if got != fmt.Sprintf("Delete <:blob:%d> blob? This can't be undone.", emojiA) {
		t.Errorf("confirmation %q", got)
	}
	comps := e.lastComponents()
	row, ok := comps[0].(discord.ActionRowComponent)
	if len(comps) != 1 || !ok {
		t.Fatalf("components %+v", comps)
	}
	b, ok := row.Components[0].(discord.ButtonComponent)
	if !ok || b.Style != discord.ButtonStyleDanger || b.CustomID != fmt.Sprintf("/emoji/manage/delete/%d", emojiA) || b.Label != "Delete" {
		t.Errorf("button %+v", row.Components)
	}
	if len(e.rest.Emojis(discordtest.GuildID)) != 2 {
		t.Fatal("deleted before the press")
	}
	resp := e.button(b.CustomID, permsManage)
	if len(resp) != 1 || resp[0].Type != discord.InteractionResponseTypeDeferredUpdateMessage {
		t.Fatalf("responses %+v", resp)
	}
	if got := e.lastEdit(); got != "Deleted blob." || len(e.lastComponents()) != 0 {
		t.Errorf("answer %q %+v", got, e.lastComponents())
	}
	if len(e.rest.Emojis(discordtest.GuildID)) != 1 {
		t.Error("not deleted")
	}
	e.button("/emoji/manage/delete/1215000000000000999", permsManage)
	if got := e.lastEdit(); got != "Emoji not found." {
		t.Errorf("forged press %q", got)
	}
	e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{{ID: emojiA, Name: "sub", Managed: true}})
	e.m.slots = slotCache{}
	e.button(fmt.Sprintf("/emoji/manage/delete/%d", emojiA), permsManage)
	if got := e.lastEdit(); got != "Managed by an integration." {
		t.Errorf("managed press %q", got)
	}
	if got := e.deferred(e.manage(subDelete, permsManage, opt(optEmoji, "sub"))); got != "Managed by an integration." {
		t.Errorf("managed %q", got)
	}
}

// TestManageGate: the gate refuses a member without Manage Expressions before the handler, for
// the command and the button.
func TestManageGate(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.server()
	if got := private(t, e.manage(subDelete, permsAdd, opt(optEmoji, "blob"))); strings.Contains(got, "Delete") {
		t.Errorf("command %q", got)
	}
	if got := private(t, e.button(fmt.Sprintf("/emoji/manage/delete/%d", emojiA), permsAdd)); strings.Contains(got, "Deleted") {
		t.Errorf("button %q", got)
	}
	if len(e.rest.Calls()) != 0 || len(e.rest.Emojis(discordtest.GuildID)) != 2 {
		t.Errorf("calls %v", e.rest.Calls())
	}
}

// TestManageAutocomplete: the server's non-managed emoji from the list, valued by ID.
func TestManageAutocomplete(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{
		{ID: emojiA, Name: "partyblob"}, {ID: emojiB, Name: "Party", Animated: true}, {ID: emojiB + 1, Name: "partysub", Managed: true},
	})
	got := e.manageChoices(subDelete, "par")
	want := []discord.AutocompleteChoice{
		discord.AutocompleteChoiceString{Name: "Party · animated", Value: emojiB.String()},
		discord.AutocompleteChoiceString{Name: "partyblob", Value: emojiA.String()},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("choices %v, want %v", got, want)
	}
	if n := len(e.manageChoices(subRename, "blob")); n != 1 {
		t.Errorf("rename: %d choices", n)
	}
	if lists := e.count(discordtest.MethodGetEmojis); lists != 1 {
		t.Errorf("%d lists, want one (then the cache)", lists)
	}
}

// TestManagePseudo: the manage text in en-XA comes from the catalog.
func TestManagePseudo(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t, envOpts{printer: i18ntest.Pseudo(t)})
	e.server()
	texts := make([]string, 0, 8)
	texts = append(texts,
		e.deferred(e.manage(subDelete, permsManage, opt(optEmoji, "blob"))),
		e.deferred(e.manage(subRename, permsManage, opt(optEmoji, "nothing"), opt(optName, "x2"))),
		e.deferred(e.manage(subRename, permsManage, opt(optEmoji, "blob"), opt(optName, "dance"))),
	)
	e.button(fmt.Sprintf("/emoji/manage/delete/%d", emojiB), permsManage)
	texts = append(texts, e.lastEdit())
	for _, p := range e.posts.all() {
		texts = append(texts, p.post.Content)
	}
	i18ntest.NoEnglish(t, texts...)
}
