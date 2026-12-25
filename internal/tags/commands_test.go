package tags

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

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

// Channel-level permissions as Discord resolves them for an interaction's member.
const (
	permsSend   = discord.PermissionViewChannel | discord.PermissionSendMessages
	permsNoSend = discord.PermissionViewChannel
)

// cmdEnv is env with the module on an inline host: interactions run to completion in OnEvent.
type cmdEnv struct {
	*env
	host *host.Host
}

func newCmdEnv(t *testing.T, opts ...envOpts) *cmdEnv {
	t.Helper()
	e := newEnv(t, opts...)
	p := i18ntest.Catalog(t).Printer()
	if len(opts) > 0 && opts[0].printer != nil {
		p = opts[0].printer
	}
	h := host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: p}, GuildID: discordtest.GuildID, Intents: gateway.IntentGuilds | gateway.IntentGuildMessages,
		Inline: true, Access: accesstest.Live(t, e.doc, e.m), Members: e.client.Caches,
	}, slog.New(slog.DiscardHandler))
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
	return &cmdEnv{env: e, host: h}
}

// member is an interaction's member JSON: user with their cached roles and perms in the channel.
func (e *cmdEnv) member(user snowflake.ID, perms discord.Permissions) string {
	mem, ok := e.client.Caches.Member(discordtest.GuildID, user)
	roles := []string{}
	if ok {
		for _, r := range mem.RoleIDs {
			roles = append(roles, fmt.Sprintf("%q", r.String()))
		}
	}
	return fmt.Sprintf(`{"user":{"id":"%d","username":"someone","global_name":"Some *One*"},"roles":[%s],"permissions":"%d"}`,
		user, strings.Join(roles, ","), perms)
}

// channelJSON is the interaction's channel: a text channel, or a public thread.
func channelJSON(ch snowflake.ID) string {
	if ch == threadA {
		return fmt.Sprintf(`{"id":"%d","type":11,"guild_id":"%d","parent_id":"%d","name":"t"}`, ch, discordtest.GuildID, chanA)
	}
	return fmt.Sprintf(`{"id":"%d","type":0,"guild_id":"%d","name":"general"}`, ch, discordtest.GuildID)
}

// run sends an interaction of type typ with data, by user with perms in ch, and returns what it
// answered.
func (e *cmdEnv) run(typ int, data string, user snowflake.ID, perms discord.Permissions, ch snowflake.ID) []discordtest.Response {
	e.t.Helper()
	payload := fmt.Sprintf(`{"type":%d,"id":"1","application_id":"2","token":"t","guild_id":"%d","channel_id":"%d","channel":%s,
		"member":%s,"locale":"en-US","data":%s}`, typ, discordtest.GuildID, ch, channelJSON(ch), e.member(user, perms), data)
	var (
		ev  *events.InteractionCreate
		got *discordtest.Responses
	)
	if typ == 2 {
		ev, got = discordtest.Slash(e.client, payload)
	} else {
		ev, got = discordtest.Interaction(e.client, payload)
	}
	e.host.OnEvent(ev)
	return got.All()
}

// opt is a string option's JSON.
func opt(name, value string, focused bool) string {
	f := ""
	if focused {
		f = `,"focused":true`
	}
	return fmt.Sprintf(`{"type":3,"name":%q,"value":%q%s}`, name, value, f)
}

// tagCmd is /tag name:<name>.
func (e *cmdEnv) tagCmd(name string, user snowflake.ID, perms discord.Permissions, ch snowflake.ID) []discordtest.Response {
	e.t.Helper()
	return e.run(2, fmt.Sprintf(`{"type":1,"id":"4","name":"tag","options":[%s]}`, opt(optName, name, false)), user, perms, ch)
}

// sub is /tags <sub> with options, by user.
func (e *cmdEnv) sub(name string, user snowflake.ID, opts ...string) []discordtest.Response {
	e.t.Helper()
	return e.run(2, fmt.Sprintf(`{"type":1,"id":"4","name":"tags","options":[{"type":1,"name":%q,"options":[%s]}]}`,
		name, strings.Join(opts, ",")), user, permsSend, chanA)
}

// modal submits the modal customID with the text inputs fields (custom ID, value), by user.
func (e *cmdEnv) modal(customID string, user snowflake.ID, fields ...[2]string) []discordtest.Response {
	e.t.Helper()
	labels := make([]string, len(fields))
	for i, f := range fields {
		labels[i] = fmt.Sprintf(`{"type":18,"id":%d,"component":{"type":4,"id":%d,"custom_id":%q,"value":%q}}`, 2*i+1, 2*i+2, f[0], f[1])
	}
	return e.run(5, fmt.Sprintf(`{"custom_id":%q,"components":[%s]}`, customID, strings.Join(labels, ",")), user, permsSend, chanA)
}

// only is the one response, failing otherwise.
func only(t *testing.T, got []discordtest.Response) discordtest.Response {
	t.Helper()
	if len(got) != 1 {
		t.Fatalf("responses %+v, want one", got)
	}
	return got[0]
}

// message is the response as a new message, with whether it is ephemeral.
func message(t *testing.T, r discordtest.Response) (discord.MessageCreate, bool) {
	t.Helper()
	mc, ok := r.Data.(discord.MessageCreate)
	if r.Type != discord.InteractionResponseTypeCreateMessage || !ok {
		t.Fatalf("response %+v, want a message", r)
	}
	return mc, mc.Flags&discord.MessageFlagEphemeral != 0
}

// private is the response's text, failing unless it is an ephemeral message.
func private(t *testing.T, got []discordtest.Response) string {
	t.Helper()
	mc, eph := message(t, only(t, got))
	if !eph {
		t.Fatalf("%q is public", mc.Content)
	}
	if am := mc.AllowedMentions; am == nil || len(am.Parse) != 0 || len(am.Roles) != 0 || am.RepliedUser {
		t.Errorf("allowed mentions %+v", mc.AllowedMentions)
	}
	return mc.Content
}

func english(m core.Msg) string { return m.English() }

func TestCommandsShape(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOpts{noLoad: true})
	cmds := e.m.Commands()
	if len(cmds) != 2 {
		t.Fatalf("%d commands", len(cmds))
	}
	tag, tags := cmds[0].Create, cmds[1].Create
	if tag.Name != "tag" || tags.Name != "tags" {
		t.Fatalf("commands %+v %+v", cmds[0].Create, cmds[1].Create)
	}
	for _, c := range []discord.SlashCommandCreate{tag, tags} {
		if !c.DefaultMemberPermissions.IsZero() || !reflect.DeepEqual(c.Contexts, []discord.InteractionContextType{discord.InteractionContextTypeGuild}) {
			t.Errorf("/%s: permissions %v contexts %v", c.Name, c.DefaultMemberPermissions, c.Contexts)
		}
	}
	subs := make([]string, 0, len(tags.Options))
	for _, o := range tags.Options {
		subs = append(subs, o.OptionName())
	}
	if want := []string{"create", "edit", "delete", "alias", "info", "list", "export"}; !reflect.DeepEqual(subs, want) {
		t.Errorf("subcommands %q", subs)
	}
}

func TestSlashTag(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	id := e.create("cf", "Hi {user} ({mention}) @everyone", "cloudflare")
	mc, eph := message(t, only(t, e.tagCmd("CloudFlare", memberID, permsSend, chanA)))
	want := `Hi Some \*One\* (<@` + memberID.String() + `>) @everyone`
	if eph || mc.Content != want {
		t.Errorf("public answer %q (ephemeral %v), want %q", mc.Content, eph, want)
	}
	if !reflect.DeepEqual(mc.AllowedMentions, &discord.AllowedMentions{Users: []snowflake.ID{memberID}}) {
		t.Errorf("allowed mentions %+v", mc.AllowedMentions)
	}
	// The channel now cools down: the next answer is private.
	got := private(t, e.tagCmd("cf", memberID, permsSend, chanA))
	if got != want {
		t.Errorf("cooling answer %q", got)
	}
	// A member who can't post there gets it privately too, in a thread by its own permission.
	private(t, e.tagCmd("cf", memberID, permsNoSend, chanB))
	if _, eph := message(t, only(t, e.tagCmd("cf", memberID, discord.PermissionSendMessagesInThreads, threadA))); eph {
		t.Error("thread answer private with Send Messages in Threads")
	}
	if tag, _ := e.tag(id); tag.Uses != 4 {
		t.Errorf("uses %d, want 4", tag.Uses)
	}
	if got := private(t, e.tagCmd("nope", memberID, permsSend, chanB)); got != english(msgNotFound(core.Quoted("nope"))) {
		t.Errorf("unknown tag answer %q", got)
	}
}

// TestSlashTagEmpty: a tag that comes out empty says so privately and starts no cooldown.
func TestSlashTagEmpty(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	id := e.create("say", "{args}")
	e.create("cf", "Cloudflare")
	if got := private(t, e.tagCmd("say", memberID, permsSend, chanA)); got != english(msgNothing()) {
		t.Errorf("answer %q", got)
	}
	if tag, _ := e.tag(id); tag.Uses != 0 {
		t.Errorf("uses %d", tag.Uses)
	}
	if _, eph := message(t, only(t, e.tagCmd("cf", memberID, permsSend, chanA))); eph {
		t.Error("the empty tag started the cooldown")
	}
}

func TestPrivatelyFitsAMessage(t *testing.T) {
	t.Parallel()
	p := i18ntest.Catalog(t).Printer()
	got := privately(p, strings.Repeat("a", maxMessage))
	if n := len([]rune(got)); n > maxMessage || !strings.HasSuffix(got, "-# Posted privately.") {
		t.Errorf("%d characters, ends %q", n, got[len(got)-30:])
	}
}

func TestAutocomplete(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.create("cf", "x", "cloudflare")
	e.create("rules", "x")
	r := only(t, e.run(4, fmt.Sprintf(`{"type":1,"id":"4","name":"tag","options":[%s]}`, opt(optName, "c", true)), memberID, permsSend, chanA))
	res, ok := r.Data.(discord.AutocompleteResult)
	if r.Type != discord.InteractionResponseTypeAutocompleteResult || !ok {
		t.Fatalf("response %+v", r)
	}
	names := make([]string, 0, len(res.Choices))
	for _, c := range res.Choices {
		names = append(names, c.ChoiceName())
	}
	if !reflect.DeepEqual(names, []string{"cf", "cloudflare"}) {
		t.Errorf("choices %q", names)
	}
	r = only(t, e.run(4, fmt.Sprintf(`{"type":1,"id":"4","name":"tags","options":[{"type":1,"name":"info","options":[%s]}]}`,
		opt(optName, "", true)), memberID, permsSend, chanA))
	if res, _ := r.Data.(discord.AutocompleteResult); len(res.Choices) != 3 {
		t.Errorf("info choices %+v", res.Choices)
	}
	// Under a path gated on tags.manage, names are offered to managers only.
	edit := fmt.Sprintf(`{"type":1,"id":"4","name":"tags","options":[{"type":1,"name":"edit","options":[%s]}]}`, opt(optName, "", true))
	r = only(t, e.run(4, edit, memberID, permsSend, chanA))
	if res, ok := r.Data.(discord.AutocompleteResult); !ok || len(res.Choices) != 0 {
		t.Errorf("edit choices for a member %+v, want none", r.Data)
	}
	r = only(t, e.run(4, edit, modID, permsSend, chanA))
	if res, _ := r.Data.(discord.AutocompleteResult); len(res.Choices) != 3 {
		t.Errorf("edit choices for a manager %+v", res.Choices)
	}
}

// notAllowed is the host gate's refusal.
const notAllowed = "Not allowed."

// TestManageCapability: tags.manage is Staff and, by hand, Manage Messages; an override naming a
// manager role with the hand grant off is ADR 0016 §3's manager role. The gate refuses the rest,
// before the handler.
func TestManageCapability(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	check := func(when string, want map[snowflake.ID]bool) {
		t.Helper()
		for user, w := range want {
			r := only(t, e.sub("create", user))
			mc, _ := r.Data.(discord.MessageCreate)
			if got := r.Type != discord.InteractionResponseTypeCreateMessage || mc.Content != notAllowed; got != w {
				t.Errorf("%s: %d may manage = %v, want %v", when, user, !w, w)
			}
		}
	}
	check("default", map[snowflake.ID]bool{ownerID: true, staffID: true, modID: true, managerID: false, memberID: false})
	e.doc.Set(managers())
	check("manager roles", map[snowflake.ID]bool{ownerID: true, staffID: true, modID: false, managerID: true, memberID: false})
}

func TestCreateByModal(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	if got := private(t, e.sub("create", memberID)); got != notAllowed {
		t.Errorf("member create = %q", got)
	}
	r := only(t, e.sub("create", modID, opt(optName, " cf ", false)))
	mc, ok := r.Data.(discord.ModalCreate)
	if r.Type != discord.InteractionResponseTypeModal || !ok || mc.CustomID != "/tags/create" || mc.Title != "New tag" {
		t.Fatalf("response %+v", r)
	}
	if body, _ := json.Marshal(mc); !strings.Contains(string(body), `"value":"cf"`) {
		t.Errorf("modal lacks the name: %s", body)
	}
	got := private(t, e.modal("/tags/create", modID, [2]string{inputName, "cf"}, [2]string{inputBody, "Cloudflare {user}"}))
	if got != english(msgCreated(core.Quoted("cf"))) {
		t.Errorf("created answer %q", got)
	}
	hit, ok := e.m.index.get().lookup("cf")
	if !ok || hit.content != "Cloudflare {user}" {
		t.Fatalf("not indexed: %+v", hit)
	}
	if tag, _ := e.tag(hit.id); tag.OwnerID != modID {
		t.Errorf("owner %d", tag.OwnerID)
	}
	if got := private(t, e.modal("/tags/create", modID, [2]string{inputName, "CF"}, [2]string{inputBody, "x"})); got != english(msgNameTaken(core.Quoted("CF"))) {
		t.Errorf("duplicate answer %q", got)
	}
	// tags.manage is checked again at the submit.
	if got := private(t, e.modal("/tags/create", memberID, [2]string{inputName, "new"}, [2]string{inputBody, "x"})); got != notAllowed {
		t.Errorf("member submit %q", got)
	}
}

func TestEditByModal(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	id := e.create("cf", "old body", "cloudflare")
	if got := private(t, e.sub("edit", memberID, opt(optName, "cf", false))); got != notAllowed {
		t.Errorf("member edit = %q", got)
	}
	if got := private(t, e.sub("edit", staffID, opt(optName, "nope", false))); got != english(msgNotFound(core.Quoted("nope"))) {
		t.Errorf("edit unknown = %q", got)
	}
	r := only(t, e.sub("edit", staffID, opt(optName, "CLOUDFLARE", false)))
	mc, ok := r.Data.(discord.ModalCreate)
	opened, _ := e.tag(id)
	if !ok || mc.CustomID != fmt.Sprintf("/tags/edit/%d/%d", id, opened.UpdatedAt.UnixMicro()) || mc.Title != english(msgModalEdit("cf")) {
		t.Fatalf("response %+v", r)
	}
	if body, _ := json.Marshal(mc); !strings.Contains(string(body), `"value":"old body"`) {
		t.Errorf("modal lacks the body: %s", body)
	}
	got := private(t, e.modal(mc.CustomID, staffID, [2]string{inputBody, "new body"}))
	if got != english(msgUpdated(core.Quoted("cf"))) {
		t.Errorf("edit answer %q", got)
	}
	if tag, _ := e.tag(id); tag.Content != "new body" || *tag.UpdatedBy != staffID {
		t.Errorf("stored %+v", tag)
	}
	// The same modal again: the tag changed since it opened, so the save is refused.
	if got := private(t, e.modal(mc.CustomID, staffID, [2]string{inputBody, "stale"})); got != english(msgEditStale()) {
		t.Errorf("stale edit answer %q", got)
	}
	if tag, _ := e.tag(id); tag.Content != "new body" {
		t.Errorf("stale save stored %q", tag.Content)
	}
	if got := private(t, e.modal("/tags/edit/999999/0", staffID, [2]string{inputBody, "x"})); got != english(msgGone()) {
		t.Errorf("edit gone %q", got)
	}
}

func TestDeleteAndAlias(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	id := e.create("cf", "x")
	if got := private(t, e.sub("alias", memberID, opt(optName, "cf", false), opt(optAlias, "c", false))); got != notAllowed {
		t.Errorf("member alias %q", got)
	}
	if got := private(t, e.sub("alias", modID, opt(optName, "cf", false), opt(optAlias, "Cloudflare", false))); got != english(msgAliasAdded(core.Quoted("Cloudflare"), core.Quoted("cf"))) {
		t.Errorf("alias answer %q", got)
	}
	if got := private(t, e.sub("alias", modID, opt(optName, "nope", false), opt(optAlias, "x", false))); got != english(msgNotFound(core.Quoted("nope"))) {
		t.Errorf("alias of unknown %q", got)
	}
	if got := private(t, e.sub("delete", memberID, opt(optName, "cf", false))); got != notAllowed {
		t.Errorf("member delete %q", got)
	}
	if got := private(t, e.sub("delete", memberID, opt(optName, "nope", false))); got != notAllowed {
		t.Errorf("member delete unknown %q", got)
	}
	// An alias's name removes the alias; the primary name the tag.
	if got := private(t, e.sub("delete", modID, opt(optName, "cloudflare", false))); got != english(msgAliasRemoved(core.Quoted("Cloudflare"))) {
		t.Errorf("unalias answer %q", got)
	}
	if _, ok := e.tag(id); !ok {
		t.Fatal("deleting an alias deleted the tag")
	}
	if got := private(t, e.sub("delete", modID, opt(optName, "CF", false))); got != english(msgDeleted(core.Quoted("cf"))) {
		t.Errorf("delete answer %q", got)
	}
	if _, ok := e.tag(id); ok {
		t.Error("tag not deleted")
	}
	if got := private(t, e.sub("delete", modID, opt(optName, "cf", false))); got != english(msgNotFound(core.Quoted("cf"))) {
		t.Errorf("delete again %q", got)
	}
}

func TestInfoAndList(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	if r := only(t, e.sub("list", memberID)); embedOf(t, r).Description != english(msgListEmpty()) {
		t.Errorf("empty list %+v", r)
	}
	id := e.create("cf", "x", "cloudflare", "c")
	e.create("Rules", "x")
	if _, err := e.pool.Exec(t.Context(), `UPDATE tags SET review = true, uses = 7 WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	em := embedOf(t, only(t, e.sub("info", memberID, opt(optName, "C", false))))
	if em.Title != "cf" || em.Description != english(msgInfoReview()) || len(em.Fields) != 7 {
		t.Fatalf("info embed %+v", em)
	}
	if em.Fields[0].Value != "`c`, `cloudflare`" && em.Fields[0].Value != "`cloudflare`, `c`" {
		t.Errorf("aliases %q", em.Fields[0].Value)
	}
	if em.Fields[1].Value != "<@"+staffID.String()+">" || em.Fields[2].Value != english(msgInfoCount(7)) {
		t.Errorf("owner %q uses %q", em.Fields[1].Value, em.Fields[2].Value)
	}
	if got := private(t, e.sub("info", memberID, opt(optName, "nope", false))); got != english(msgNotFound(core.Quoted("nope"))) {
		t.Errorf("info unknown %q", got)
	}
	if d := embedOf(t, only(t, e.sub("list", memberID))).Description; d != "`cf`, `Rules`" {
		t.Errorf("list %q", d)
	}
}

func embedOf(t *testing.T, r discordtest.Response) discord.Embed {
	t.Helper()
	mc, eph := message(t, r)
	if !eph || len(mc.Embeds) != 1 {
		t.Fatalf("response %+v, want one ephemeral embed", mc)
	}
	return mc.Embeds[0]
}

func TestListText(t *testing.T) {
	t.Parallel()
	p := i18ntest.Catalog(t).Printer()
	names := make([]string, 400)
	for i := range names {
		names[i] = english(msgListName(fmt.Sprintf("tag-%03d-%s", i, strings.Repeat("x", 20))))
	}
	got := listText(p, names)
	if n := len([]rune(got)); n > maxDescription {
		t.Fatalf("%d characters", n)
	}
	shown := strings.Count(got, "`tag-")
	if !strings.HasPrefix(got, "`tag-000-") || !strings.HasSuffix(got, english(msgListMore(len(names)-shown))) {
		t.Errorf("%d shown, list ends %q", shown, got[len(got)-40:])
	}
	if listText(p, []string{english(msgListName("a"))}) != "`a`" {
		t.Error("one name")
	}
}

func TestExport(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	if got := private(t, e.sub("export", memberID)); got != notAllowed {
		t.Errorf("member export %q", got)
	}
	e.create("cf", "Cloudflare", "cloudflare")
	e.create("ua", "User agent")
	r := only(t, e.sub("export", staffID))
	if r.Type != discord.InteractionResponseTypeDeferredCreateMessage {
		t.Fatalf("response %+v, want deferred", r)
	}
	edits := e.rest.Edits()
	if len(edits) != 1 || len(edits[0].Files) != 1 || *edits[0].Content != english(msgExported(2)) {
		t.Fatalf("edits %+v", edits)
	}
	f := edits[0].Files[0]
	body, err := io.ReadAll(f.Reader)
	if err != nil || f.Name != "tags.json" {
		t.Fatal(f.Name, err)
	}
	back, _, err := ReadFile(body, FormatKei)
	if err != nil || len(back.Tags) != 2 || back.Tags[0].Name != "cf" || back.Tags[0].Aliases[0] != "cloudflare" ||
		back.Tags[0].OwnerID != staffID || back.Tags[0].CreatedAt == nil {
		t.Errorf("export %s (%v)", body, err)
	}
}

func TestExportTooBig(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	// Bodies of control characters, each \u0001 in JSON: 1,000 of them pass Discord's limit.
	if _, err := e.pool.Exec(t.Context(), `
		WITH t AS (INSERT INTO tags (guild_id, content, owner_id) SELECT $1, repeat(chr(1), 2000), $3 FROM generate_series(1, $2) RETURNING id)
		INSERT INTO tag_names (guild_id, name, tag_id, is_primary) SELECT $1, 'bulk' || id, id, true FROM t`,
		int64(discordtest.GuildID), MaxTags, int64(ownerID)); err != nil {
		t.Fatal(err)
	}
	only(t, e.sub("export", staffID))
	edits := e.rest.Edits()
	if len(edits) != 1 || len(edits[0].Files) != 0 || !strings.HasPrefix(*edits[0].Content, "Export too big to attach: ") {
		t.Fatalf("edits %+v", edits)
	}
}

// TestAllowedRolesDuringRefill: a tag's edit modal opened while the server's GUILD_CREATE is handled
// again has all the allowed roles; saved without them, everyone could use the tag.
func TestAllowedRolesDuringRefill(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := e.client.Caches
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID}})
	allowed := []snowflake.ID{staffRole, mgrRole}
	for _, id := range append([]snowflake.ID{discordtest.GuildID}, allowed...) {
		c.AddRole(discord.Role{ID: id, GuildID: discordtest.GuildID})
	}
	discordtest.Refill(c, discordtest.Snapshot(c), func() {
		if got, ok := e.m.cachedRoles(allowed); !ok || !slices.Equal(got, allowed) {
			t.Errorf("cachedRoles = %v, %v", got, ok)
		}
	})
}
