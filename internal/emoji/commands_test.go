package emoji

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

const (
	chanA     = snowflake.ID(1215000000000000050)
	adderRole = snowflake.ID(1215000000000000030) // Create Expressions
	// managerRole holds Manage Expressions.
	managerRole = snowflake.ID(1215000000000000031)
	// permsAdd is a member who may add emoji by hand: Create Expressions.
	permsAdd = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionCreateGuildExpressions
	// permsPlain is a member without it.
	permsPlain = discord.PermissionViewChannel | discord.PermissionSendMessages
	// permsManage is a member who may manage emoji by hand: Manage Expressions.
	permsManage = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionManageGuildExpressions
)

// cmdEnv is env with the module on an inline host: interactions run to completion in OnEvent.
type cmdEnv struct {
	*env
	client *bot.Client
	host   *host.Host
}

func newCmdEnv(t *testing.T, opts ...envOpts) *cmdEnv {
	t.Helper()
	e := newEnv(t, opts...)
	p := i18ntest.Catalog(t).Printer()
	if len(opts) > 0 && opts[0].printer != nil {
		p = opts[0].printer
	}
	client := discordtest.Client(e.rest)
	client.Caches = e.caches
	e.caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: otherBot}})
	e.caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID, Permissions: permsPlain})
	e.caches.AddRole(discord.Role{ID: adderRole, GuildID: discordtest.GuildID, Permissions: permsAdd, Position: 1})
	e.caches.AddRole(discord.Role{ID: managerRole, GuildID: discordtest.GuildID, Permissions: permsManage, Position: 2})
	h := host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: p}, GuildID: discordtest.GuildID,
		Intents: gateway.IntentGuilds | gateway.IntentGuildMessages | gateway.IntentGuildMessageReactions,
		Inline:  true, Access: accesstest.Live(t, accesstest.NewDoc(accesstest.Roles(nil, nil)), e.m), Members: client.Caches,
	}, slog.New(slog.NewTextHandler(t.Output(), nil)))
	if err := h.Register(e.m); err != nil {
		t.Fatal(err)
	}
	if err := h.Chain(e.m); err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	return &cmdEnv{env: e, client: client, host: h}
}

// run sends an interaction of type typ with data, by a member with perms (permsAdd: holding
// adderRole), and returns what it answered.
func (e *cmdEnv) run(typ int, data string, perms discord.Permissions) []discordtest.Response {
	e.t.Helper()
	return e.runWith(typ, data, "", perms)
}

// runWith is run with extra top-level members (`,"message":{…}` for a component).
func (e *cmdEnv) runWith(typ int, data, extra string, perms discord.Permissions) []discordtest.Response {
	e.t.Helper()
	var held []string
	if perms.Has(discord.PermissionCreateGuildExpressions) {
		held = append(held, fmt.Sprintf("%q", adderRole.String()))
	}
	if perms.Has(discord.PermissionManageGuildExpressions) {
		held = append(held, fmt.Sprintf("%q", managerRole.String()))
	}
	roles := strings.Join(held, ",")
	payload := fmt.Sprintf(`{"type":%d,"id":"1","application_id":"2","token":"t","guild_id":"%d","channel_id":"%d",
		"channel":{"id":"%d","type":0,"guild_id":"%d","name":"general"},
		"member":{"user":{"id":"%d","username":"someone"},"roles":[%s],"permissions":"%d"},"locale":"en-US","data":%s%s}`,
		typ, discordtest.GuildID, chanA, chanA, discordtest.GuildID, actorID, roles, perms, data, extra)
	var (
		ev  *events.InteractionCreate
		got *discordtest.Responses
	)
	if typ == 2 && strings.Contains(data, `"type":1,"id":"4","name":`) {
		ev, got = discordtest.Slash(e.client, payload)
	} else {
		ev, got = discordtest.Interaction(e.client, payload)
	}
	e.host.OnEvent(ev)
	return got.All()
}

// slash is /emoji <sub> with options.
func (e *cmdEnv) slash(sub string, perms discord.Permissions, opts ...string) []discordtest.Response {
	e.t.Helper()
	return e.run(2, fmt.Sprintf(`{"type":1,"id":"4","name":"emoji","options":[{"type":1,"name":%q,"options":[%s]}]%s}`,
		sub, strings.Join(opts, ","), resolvedAttachment), perms)
}

// resolvedAttachment is /emoji upload's file: 100 bytes on Discord's CDN, or 300 KiB as attBig.
const resolvedAttachment = `,"resolved":{"attachments":{
	"7":{"id":"7","filename":"cat.png","size":100,"url":"https://cdn.discordapp.com/ephemeral-attachments/1/7/cat.png","proxy_url":"https://media.discordapp.net/x"},
	"8":{"id":"8","filename":"big.png","size":307200,"url":"https://cdn.discordapp.com/ephemeral-attachments/1/8/big.png","proxy_url":"https://media.discordapp.net/y"}}}`

func opt(name, value string) string {
	return fmt.Sprintf(`{"type":3,"name":%q,"value":%q}`, name, value)
}

func fileOpt(id string) string { return fmt.Sprintf(`{"type":11,"name":%q,"value":%q}`, optFile, id) }

// messageCmd is Add emoji on a message with content and a forwarded snapshot's.
func (e *cmdEnv) messageCmd(content, forwarded string, perms discord.Permissions) []discordtest.Response {
	e.t.Helper()
	msg := map[string]any{
		"id": "900", "channel_id": chanA.String(), "content": content, "type": 0, "timestamp": "2026-12-21T10:00:00Z",
		"author": map[string]any{"id": "77", "username": "poster"},
	}
	if forwarded != "" {
		msg["message_snapshots"] = []any{map[string]any{"message": map[string]any{
			"content": forwarded, "type": 0, "timestamp": "2026-12-21T09:00:00Z",
		}}}
	}
	data, err := json.Marshal(map[string]any{
		"type": 3, "id": "5", "name": CmdAddEmoji, "target_id": "900",
		"resolved": map[string]any{"messages": map[string]any{"900": msg}},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return e.run(2, string(data), perms)
}

// modal submits customID with components (JSON, each in a label).
func (e *cmdEnv) modal(customID string, perms discord.Permissions, components ...string) []discordtest.Response {
	e.t.Helper()
	labels := make([]string, len(components))
	for i, c := range components {
		labels[i] = fmt.Sprintf(`{"type":18,"id":%d,"component":%s}`, 100+i, c)
	}
	return e.run(5, fmt.Sprintf(`{"custom_id":%q,"components":[%s]}`, customID, strings.Join(labels, ",")), perms)
}

func textInput(value string) string {
	return fmt.Sprintf(`{"type":4,"custom_id":%q,"value":%q}`, inputName, value)
}

func pickSelect(values ...string) string {
	b, _ := json.Marshal(values)
	return fmt.Sprintf(`{"type":3,"custom_id":%q,"values":%s}`, inputPick, b)
}

// private is the only response's content, an ephemeral message pinging nobody.
func private(t *testing.T, got []discordtest.Response) string {
	t.Helper()
	if len(got) != 1 {
		t.Fatalf("responses %+v, want one", got)
	}
	mc, ok := got[0].Data.(discord.MessageCreate)
	if got[0].Type != discord.InteractionResponseTypeCreateMessage || !ok || mc.Flags&discord.MessageFlagEphemeral == 0 {
		t.Fatalf("response %+v, want an ephemeral message", got[0])
	}
	if am := mc.AllowedMentions; am == nil || len(am.Parse) != 0 {
		t.Errorf("allowed mentions %+v", am)
	}
	return mc.Content
}

// deferred checks the only response is an ephemeral defer and returns the answer's edit.
func (e *cmdEnv) deferred(got []discordtest.Response) string {
	e.t.Helper()
	if len(got) != 1 || got[0].Type != discord.InteractionResponseTypeDeferredCreateMessage {
		e.t.Fatalf("responses %+v, want a defer", got)
	}
	if mc, _ := got[0].Data.(discord.MessageCreate); mc.Flags&discord.MessageFlagEphemeral == 0 {
		e.t.Errorf("defer not ephemeral: %+v", got[0].Data)
	}
	edits := e.rest.Edits()
	if len(edits) == 0 || edits[len(edits)-1].Content == nil {
		e.t.Fatalf("edits %+v", edits)
	}
	last := edits[len(edits)-1]
	if am := last.AllowedMentions; am == nil || len(am.Parse) != 0 {
		e.t.Errorf("allowed mentions %+v", am)
	}
	return *last.Content
}

// created is the mention of the emoji named name on the fake server.
func (e *cmdEnv) created(name string) string {
	e.t.Helper()
	for _, em := range e.rest.Emojis(discordtest.GuildID) {
		if em.Name == name {
			return mention(em)
		}
	}
	e.t.Fatalf("no emoji %s in %+v", name, e.rest.Emojis(discordtest.GuildID))
	return ""
}

func TestCommandsShape(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cmds := e.m.Commands()
	if len(cmds) != 4 || cmds[0].Create.Name != cmdEmoji || cmds[0].Timeout != timeout || len(cmds[0].Caps) != 3 ||
		cmds[1].Create.Name != cmdManage || cmds[1].Timeout != timeout || len(cmds[1].Caps) != 2 ||
		cmds[2].Create.Name != cmdSuggest || cmds[2].Timeout != suggestTimeout || cmds[2].Caps["/suggest-emoji"] != core.Public ||
		cmds[3].Create.Name != cmdTop || cmds[3].Caps["/emojis"] != core.Public {
		t.Fatalf("commands %+v", cmds)
	}
	for path, c := range cmds[0].Caps {
		if c != CapAdd {
			t.Errorf("%s: %s", path, c)
		}
	}
	for path, c := range cmds[1].Caps {
		if c != CapManage {
			t.Errorf("%s: %s", path, c)
		}
	}
	mcs := e.m.MessageCommands()
	if len(mcs) != 1 || mcs[0].Create.Name != "Add emoji" || mcs[0].Cap != CapAdd || mcs[0].Timeout != timeout {
		t.Errorf("message commands %+v", mcs)
	}
}

// TestSlashAdd: /emoji add defers, adds and answers the result; several emoji answer a line
// each; a name with several, or bad text, is refused at once.
func TestSlashAdd(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.http.serve(rendition(emojiA, true, 128), served{body: webpImage(true, 500)})
	e.http.serve(rendition(emojiB, false, 128), served{body: pngImage(500)})
	if got := e.deferred(e.slash(subAdd, permsAdd, opt(optEmoji, fmt.Sprintf("<a:party:%d>", emojiA)), opt(optName, "dance"))); got != "Added: "+e.created("dance")+"." {
		t.Errorf("answer %q", got)
	}
	got := e.deferred(e.slash(subAdd, permsAdd, opt(optEmoji, fmt.Sprintf("<:blob:%d> <:dancing:%d> <:gone:1>", emojiB, emojiA+50))))
	want := "blob: Added: " + e.created("blob") + ".\ndancing: Image not found.\ngone: Image not found."
	if got != want {
		t.Errorf("answer %q, want %q", got, want)
	}
	if got := private(t, e.slash(subAdd, permsAdd, opt(optEmoji, "<:a1:1> <:b2:2>"), opt(optName, "both"))); got != msgNameWithMany().English() {
		t.Errorf("name with many %q", got)
	}
	if got := private(t, e.slash(subAdd, permsAdd, opt(optEmoji, "https://evil.test/x.png"))); got != unrec("https://evil.test/x.png").English() {
		t.Errorf("bad text %q", got)
	}
}

// TestSlashAddGate: the gate refuses a member without Create Expressions before the handler.
func TestSlashAddGate(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	got := private(t, e.slash(subAdd, permsPlain, opt(optEmoji, fmt.Sprintf("<:blob:%d>", emojiA))))
	if strings.Contains(got, "Added") || len(e.http.urls()) != 0 || len(e.rest.Calls()) != 0 {
		t.Errorf("answer %q, downloads %v, calls %v", got, e.http.urls(), e.rest.Calls())
	}
}

// TestSlashAddBackoffStopsBatch: a 429 stops the batch; the rest answer Not added.
func TestSlashAddBackoffStopsBatch(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.rest.Fail(discordtest.MethodCreateEmoji, tooMany("30", ""))
	for _, id := range []snowflake.ID{emojiA, emojiB} {
		e.http.serve(rendition(id, false, 128), served{body: pngImage(100)})
	}
	got := e.deferred(e.slash(subAdd, permsAdd, opt(optEmoji, fmt.Sprintf("<:one:%d> <:two:%d>", emojiA, emojiB))))
	lines := strings.Split(got, "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "one: Rate limited by Discord until <t:") || lines[1] != "two: Not added." {
		t.Errorf("answer %q", got)
	}
	if len(e.http.urls()) != 1 {
		t.Errorf("downloads %v", e.http.urls())
	}
}

// TestSlashUpload: over 256 KiB by the attachment's size is refused before the defer and any
// download; a fitting file is added under its name.
func TestSlashUpload(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.http.serve("https://cdn.discordapp.com/ephemeral-attachments/1/7/cat.png", served{body: pngImage(100)})
	if got := private(t, e.slash(subUpload, permsAdd, fileOpt("8"), opt(optName, "big"))); got != msgTooLarge().English() {
		t.Errorf("big %q", got)
	}
	if len(e.http.urls()) != 0 {
		t.Errorf("downloaded %v", e.http.urls())
	}
	if got := e.deferred(e.slash(subUpload, permsAdd, fileOpt("7"), opt(optName, "cat"))); got != "Added: "+e.created("cat")+"." {
		t.Errorf("answer %q", got)
	}
}

// TestAddEmojiMessageCommand: none, one (a modal with its name) or several (a multi-select of
// up to 10, valued <a|s>:<id>:<name>) emoji of the message and its snapshot.
func TestAddEmojiMessageCommand(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	if got := private(t, e.messageCmd("no emoji", "", permsAdd)); got != msgNoCustomEmoji().English() {
		t.Errorf("none %q", got)
	}
	got := e.messageCmd(fmt.Sprintf("hi <a:party:%d>", emojiA), "", permsAdd)
	mc, ok := got[0].Data.(discord.ModalCreate)
	if len(got) != 1 || got[0].Type != discord.InteractionResponseTypeModal || !ok || mc.CustomID != fmt.Sprintf("/emoji/steal/a/%d", emojiA) {
		t.Fatalf("one: %+v", got)
	}
	if body, _ := json.Marshal(mc); !strings.Contains(string(body), `"value":"party"`) {
		t.Errorf("modal lacks the name: %s", body)
	}
	var many strings.Builder
	for i := range 12 {
		fmt.Fprintf(&many, "<:e%d:%d>", i, 3000+i)
	}
	got = e.messageCmd(many.String(), fmt.Sprintf("<a:fwd:%d>", emojiB), permsAdd)
	mc, _ = got[0].Data.(discord.ModalCreate)
	body, _ := json.Marshal(mc)
	if mc.CustomID != "/emoji/pick" || !strings.Contains(string(body), `"max_values":10`) ||
		!strings.Contains(string(body), fmt.Sprintf(`"value":"a:%d:fwd"`, emojiB)) || strings.Contains(string(body), `"emoji"`) {
		t.Errorf("several: %s", body)
	}
	if got := private(t, e.messageCmd(fmt.Sprintf("<:x:%d>", emojiA), "", permsPlain)); strings.Contains(got, "Add") {
		t.Errorf("gate %q", got)
	}
}

// TestAddEmojiModals: the submits defer, then add; custom IDs and values are untrusted input,
// and emoji.add is checked again on submit.
func TestAddEmojiModals(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.http.serve(rendition(emojiA, true, 128), served{body: gifImage(500)})
	e.http.serve(rendition(emojiB, false, 128), served{body: pngImage(500)})
	if got := e.deferred(e.modal(fmt.Sprintf("/emoji/steal/a/%d", emojiA), permsAdd, textInput(" renamed "))); got != "Added: "+e.created("renamed")+"." {
		t.Errorf("one %q", got)
	}
	got := e.deferred(e.modal("/emoji/pick", permsAdd, pickSelect(fmt.Sprintf("s:%d:blob", emojiB), fmt.Sprintf("s:%d:blob", emojiB), fmt.Sprintf("a:%d:renamed", emojiA))))
	if want := "blob: Added: " + e.created("blob") + ".\nrenamed: Name in use: " + e.created("renamed") + "."; got != want {
		t.Errorf("pick %q, want %q", got, want)
	}
	for _, forged := range []struct {
		id    string
		parts []string
	}{
		{"/emoji/steal/x/123", []string{textInput("name")}},
		{"/emoji/steal/a/12ab", []string{textInput("name")}},
		{"/emoji/pick", []string{pickSelect("a:1:bad name")}},
		{"/emoji/pick", []string{pickSelect("s:1:a", "s:2:b", "s:3:c", "s:4:d", "s:5:e", "s:6:f", "s:7:g", "s:8:h", "s:9:i", "s:10:j", "s:11:k")}},
	} {
		got := private(t, e.modal(forged.id, permsAdd, forged.parts...))
		if got != msgNoInput().English() && got != msgTooMany(maxAdd).English() {
			t.Errorf("forged %s: %q", forged.id, got)
		}
	}
	if got := private(t, e.modal(fmt.Sprintf("/emoji/steal/s/%d", emojiB), permsPlain, textInput("sneaky"))); strings.Contains(got, "Added") {
		t.Errorf("submit without the capability %q", got)
	}
}

// TestPseudo: the module's text in en-XA comes from the catalog.
func TestPseudo(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t, envOpts{printer: i18ntest.Pseudo(t)})
	e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(100)})
	texts := make([]string, 0, 8)
	texts = append(texts,
		e.deferred(e.slash(subAdd, permsAdd, opt(optEmoji, fmt.Sprintf("<:one:%d> <:two:1>", emojiA)))),
		private(t, e.slash(subAdd, permsAdd, opt(optEmoji, "<:a1:1> <:b2:2>"), opt(optName, "both"))),
		private(t, e.messageCmd("nothing", "", permsAdd)),
		private(t, e.slash(subUpload, permsAdd, fileOpt("8"), opt(optName, "big"))),
	)
	for _, p := range e.posts.all() {
		texts = append(texts, p.post.Content)
	}
	i18ntest.NoEnglish(t, texts...)
}
