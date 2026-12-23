package tags

import (
	"reflect"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// botID is a bot in the server.
const botID = snowflake.ID(1215000000000000040)

func at(id snowflake.ID) string { return "<@" + id.String() + ">" }

// mentionEnv is env with reply_ping on, no cooldown, a bot in the server and the queue running.
func mentionEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.client.Caches.AddMember(discord.Member{User: discord.User{ID: botID, Username: "bot", Bot: true}, GuildID: discordtest.GuildID})
	e.set.change(func(s *Settings) { s.ReplyPing, s.Cooldown = true, 0 })
	e.start()
	return e
}

// call sends content as memberID and returns the tag's message.
func (e *env) call(content string, o msgOpts) *discord.MessageCreate {
	e.t.Helper()
	before := len(e.sent())
	e.step(chanA, content, o)
	e.settle()
	sent := e.sent()
	if len(sent) == before {
		e.t.Fatalf("%q: nothing sent", content)
	}
	return sent[len(sent)-1]
}

// TestStepMentions: the tag's message mentions first whom the call mentions, or lets {args} do it, and
// the allowed mentions list exactly them.
func TestStepMentions(t *testing.T) {
	t.Parallel()
	e := mentionEnv(t)
	e.create("cf", "Cloudflare")
	e.create("list", "- one\n- two")
	e.create("me", "Hi {mention}")
	e.create("echo", "Said: {args}")
	e.create("default", "Said: {args:nothing}")
	e.create("url", "https://example.org/?q={args_url}")
	e.create("long", strings.Repeat("a", maxMessage))
	e.create("rule", "Rules: {args}")
	e.create("rule-10", "Ten")
	e.create("rule-11", "Eleven: {args}")
	staff, mgr, mod, owner := at(staffID), at(managerID), at(modID), at(ownerID)
	nick := "<@!" + staffID.String() + ">"
	for _, tt := range []struct {
		name, content, want string
		users               []snowflake.ID
	}{
		{"one", "!cf " + staff, staff + " Cloudflare", []snowflake.ID{staffID}},
		{"nickname form", "!cf " + nick, staff + " Cloudflare", []snowflake.ID{staffID}},
		{"amid text", "!cf see " + staff + ", please", staff + " Cloudflare", []snowflake.ID{staffID}},
		{"the first three", "!cf " + staff + mgr + " " + mod + " " + owner, staff + " " + mgr + " " + mod + " Cloudflare", []snowflake.ID{staffID, managerID, modID}},
		{"each once", "!cf " + staff + " " + nick + " " + staff + " " + mgr, staff + " " + mgr + " Cloudflare", []snowflake.ID{staffID, managerID}},
		{"the caller", "!cf " + at(memberID), "Cloudflare", nil},
		{"a bot", "!cf " + at(botID), "Cloudflare", nil},
		{"someone who left, or a webhook", "!cf " + at(uncached), "Cloudflare", nil},
		{"those don't count", "!cf " + at(memberID) + at(botID) + at(uncached) + staff + mgr + mod, staff + " " + mgr + " " + mod + " Cloudflare", []snowflake.ID{staffID, managerID, modID}},
		{"a role", "!cf <@&" + staffRole.String() + ">", "Cloudflare", nil},
		{"a member's ID as a role", "!cf <@&" + staffID.String() + ">", "Cloudflare", nil},
		{"everyone and here", "!cf @everyone @here", "Cloudflare", nil},
		{"no ID", "!cf <@1> <@99999999999999999999> <@x>", "Cloudflare", nil},
		{"line-start markdown", "!list " + staff, staff + "\n- one\n- two", []snowflake.ID{staffID}},
		{"with {mention}", "!me " + staff, staff + " Hi " + at(memberID), []snowflake.ID{memberID, staffID}},
		{"{args} shows it", "!echo hey " + staff, "Said: hey " + staff, []snowflake.ID{staffID}},
		{"{args} in the nickname form", "!echo " + nick, "Said: " + nick, []snowflake.ID{staffID}},
		{"{args} shows whom it doesn't ping", "!echo " + at(botID) + " @everyone " + staff, "Said: " + at(botID) + " @everyone " + staff, []snowflake.ID{staffID}},
		{"{args:…}", "!default " + staff, "Said: " + staff, []snowflake.ID{staffID}},
		{"{args_url}", "!url " + staff, staff + " https://example.org/?q=%3C%40" + staffID.String() + "%3E", []snowflake.ID{staffID}},
		{"a child after it", "!rule " + staff + " 10", staff + " Ten", []snowflake.ID{staffID}},
		{"a child before it", "!rule 10 " + staff, staff + " Ten", []snowflake.ID{staffID}},
		{"a child after two, with {args}", "!rule " + staff + "  " + nick + " 11 now", "Eleven: " + staff + " " + nick + " now", []snowflake.ID{staffID}},
		{"no child", "!rule " + staff + " 12", "Rules: " + staff + " 12", []snowflake.ID{staffID}},
		{"only a mention", "!rule " + staff, "Rules: " + staff, []snowflake.ID{staffID}},
	} {
		mc := e.call(tt.content, msgOpts{})
		if mc.Content != tt.want {
			t.Errorf("%s: %q answers %q, want %q", tt.name, tt.content, mc.Content, tt.want)
		}
		if want := (discord.AllowedMentions{Users: tt.users}); !reflect.DeepEqual(*mc.AllowedMentions, want) {
			t.Errorf("%s: allowed mentions %+v, want %+v", tt.name, *mc.AllowedMentions, want)
		}
	}
	long := e.call("!long "+staff, msgOpts{}).Content
	if n := discordfmt.Units(long); n != maxMessage || !strings.HasPrefix(long, staff+" aaa") || !strings.HasSuffix(long, "a…") {
		t.Errorf("a full text with a mention is %d units: %.40q", n, long)
	}
}

// TestStepMentionsEmbed: a tag with an embed only gets the mention as its text, also where the embed
// shows the arguments: a mention in an embed pings nobody.
func TestStepMentionsEmbed(t *testing.T) {
	t.Parallel()
	e := mentionEnv(t)
	ctx := t.Context()
	p, refusal, err := e.m.PrepareCreate(ctx, e.actor(staffID), "card", Body{Embed: &Embed{Description: "For {args}"}}, Options{})
	if err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	if _, refusal, err := p.Run(ctx); err != nil || refused(refusal) {
		t.Fatal(err, refusal.English())
	}
	e.load()
	mc := e.call("!card "+at(staffID), msgOpts{})
	if mc.Content != at(staffID) || len(mc.Embeds) != 1 || mc.Embeds[0].Description != "For "+at(staffID) {
		t.Errorf("content %q, embeds %+v", mc.Content, mc.Embeds)
	}
	if want := (discord.AllowedMentions{Users: []snowflake.ID{staffID}}); !reflect.DeepEqual(*mc.AllowedMentions, want) {
		t.Errorf("allowed mentions %+v, want %+v", *mc.AllowedMentions, want)
	}
	if mc := e.call("!card", msgOpts{}); mc.Content != "" {
		t.Errorf("without a mention: content %q", mc.Content)
	}
}

// TestStepMentionsReply: a call that replies and mentions pings both, nobody twice, and keeps its
// reference; without the reference (the message is gone) it pings the same members.
func TestStepMentionsReply(t *testing.T) {
	t.Parallel()
	const ref = snowflake.ID(1215000000000000900)
	member := &discord.User{ID: managerID, Username: "asker"}
	bot := &discord.User{ID: botID, Username: "bot", Bot: true}
	staff, mgr := at(staffID), at(managerID)
	for _, tt := range []struct {
		name, content string
		author        *discord.User
		off           bool
		want          string // the reply's text, its users and whether it pings the replied member
		users         []snowflake.ID
		replied       bool
		retry         string // the same without its reference
		retryUsers    []snowflake.ID
	}{
		{
			name: "another member", content: "!cf " + staff, author: member,
			want: staff + " Cloudflare", users: []snowflake.ID{staffID}, replied: true,
			retry: mgr + " " + staff + " Cloudflare", retryUsers: []snowflake.ID{staffID, managerID},
		},
		{
			name: "the replied member", content: "!cf " + mgr, author: member,
			want: "Cloudflare", replied: true,
			retry: mgr + " Cloudflare", retryUsers: []snowflake.ID{managerID},
		},
		{
			name: "the replied member in {args}", content: "!echo " + mgr, author: member,
			want: "Said: " + mgr, replied: true,
			retry: "Said: " + mgr, retryUsers: []snowflake.ID{managerID},
		},
		{
			name: "a reply to a bot", content: "!cf " + staff, author: bot,
			want: staff + " Cloudflare", users: []snowflake.ID{staffID},
			retry: staff + " Cloudflare", retryUsers: []snowflake.ID{staffID},
		},
		{
			name: "reply_ping off", content: "!cf " + staff, author: member, off: true,
			want: "Cloudflare", retry: "Cloudflare",
		},
		{
			name: "reply_ping off, {args}", content: "!echo " + staff, author: member, off: true,
			want: "Said: " + staff, retry: "Said: " + staff,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := mentionEnv(t)
			e.create("cf", "Cloudflare")
			e.create("echo", "Said: {args}")
			e.set.change(func(s *Settings) { s.ReplyPing = !tt.off })
			o := msgOpts{typ: discord.MessageTypeReply, reference: ref, refAuthor: tt.author}
			mc := e.call(tt.content, o)
			if mc.Content != tt.want || mc.MessageReference == nil || *mc.MessageReference.MessageID != ref {
				t.Errorf("reply %q to %+v, want %q", mc.Content, mc.MessageReference, tt.want)
			}
			if want := (discord.AllowedMentions{Users: tt.users, RepliedUser: tt.replied}); !reflect.DeepEqual(*mc.AllowedMentions, want) {
				t.Errorf("reply's allowed mentions %+v, want %+v", *mc.AllowedMentions, want)
			}
			e.rest.FailWhere(discordtest.MethodCreateMessage, unknownReference(), func(c discordtest.Call) bool {
				return c.Message.MessageReference != nil
			})
			mc = e.call(tt.content, o)
			if mc.Content != tt.retry || mc.MessageReference != nil {
				t.Errorf("without the reference %q, want %q", mc.Content, tt.retry)
			}
			if want := (discord.AllowedMentions{Users: tt.retryUsers}); !reflect.DeepEqual(*mc.AllowedMentions, want) {
				t.Errorf("without the reference: allowed mentions %+v, want %+v", *mc.AllowedMentions, want)
			}
		})
	}
}
