package tags

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
)

// press presses the Post here button of mc as by in ch and returns the refusal, "" when it posted.
func (e *cmdEnv) press(mc discord.MessageCreate, by, ch snowflake.ID) string {
	e.t.Helper()
	ev, got := postheretest.Press(e.t, e.client, &postheretest.Click{
		Message: postheretest.Shown(&mc), By: by, Channel: ch, Perms: permsSend, App: postheretest.CanWrite,
	})
	e.host.OnEvent(ev)
	text, _ := postheretest.Refusal(got)
	return text
}

// posted is the one message posted in ch since from, without a button and pinging nobody.
func (e *cmdEnv) posted(from int, ch snowflake.ID) discord.MessageCreate {
	e.t.Helper()
	posts := e.rest.Created()[from:]
	if len(posts) != 1 || posts[0].ChannelID != ch {
		e.t.Fatalf("posts %+v, want one in %d", posts, ch)
	}
	mc := *posts[0].Message
	if postheretest.Button(mc.Components) != "" || mc.AllowedMentions == nil || len(mc.AllowedMentions.Users)+len(mc.AllowedMentions.Parse) > 0 {
		e.t.Errorf("post %+v, want no button and no ping", mc)
	}
	return mc
}

// TestTagPostHere: /tag that couldn't post answers with Post here; the press is under the tags'
// cooldown, which the prefix and /tag share and which it starts, and the shared one; only the
// member who asked may press.
func TestTagPostHere(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.set.change(func(s *Settings) { s.Cooldown = time.Minute })
	e.create("cf", "Hi {mention}")
	if mc, eph := message(t, only(t, e.tagCmd("cf", memberID, permsSend, chanA))); eph || len(mc.Components) != 0 {
		t.Fatalf("first answer %+v, want it posted, without the button", mc)
	}
	mc, eph := message(t, only(t, e.tagCmd("cf", memberID, permsSend, chanA)))
	if !eph || postheretest.Button(mc.Components) == "" || strings.Contains(mc.Content, "Posted privately") {
		t.Fatalf("cooling answer %+v, want it private with the button", mc)
	}
	until := e.clk.now().Add(time.Minute)
	e.clk.advance(40 * time.Second) // past the shared 15 s, within the tags' minute
	if got, want := e.press(mc, memberID, chanA), fmt.Sprintf("Too soon. Try again <t:%d:R>.", until.Unix()); got != want {
		t.Errorf("press in the tags' cooldown %q, want %q", got, want)
	}
	if n := len(e.rest.Created()); n != 0 {
		t.Fatalf("%d posts during the cooldown", n)
	}
	e.clk.advance(20 * time.Second)
	if got := e.press(mc, modID, chanA); got != notAllowed {
		t.Errorf("another member's press %q", got)
	}
	if got := e.press(mc, memberID, chanA); got != "" {
		t.Fatalf("press after the cooldown %q", got)
	}
	if want := "Hi <@" + memberID.String() + ">\n-# Asked by "; !strings.HasPrefix(e.posted(0, chanA).Content, want) {
		t.Errorf("post %q, want %q", e.rest.Created()[0].Message.Content, want)
	}
	e.clk.advance(40 * time.Second)
	if _, eph := message(t, only(t, e.tagCmd("cf", memberID, permsSend, chanA))); !eph {
		t.Error("the post didn't start the tags' cooldown")
	}
}

// TestRestrictedTagStaysPrivate: a tag with allowed roles gets no button, from /tag or /tags info.
func TestRestrictedTagStaysPrivate(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.createWith("secret", "Staff only", Options{AllowedRoles: []snowflake.ID{staffRole}})
	mc, eph := message(t, only(t, e.tagCmd("secret", staffID, permsNoSend, chanA)))
	if !eph || len(mc.Components) != 0 || mc.Content != "Staff only\n\n-# Posted privately." {
		t.Errorf("/tag %+v, want it private, without the button", mc)
	}
	mc, eph = message(t, only(t, e.sub("info", staffID, opt(optName, "secret", false))))
	if !eph || len(mc.Embeds) != 1 || len(mc.Components) != 0 {
		t.Errorf("/tags info %+v, want it private, without the button", mc)
	}
}

// TestPostHereTagChanged: an answer about a tag limited to roles since, or deleted since, isn't
// posted any more, from /tag or /tags info; nothing is counted, and opened again it is.
func TestPostHereTagChanged(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		ask  func(e *cmdEnv) []discordtest.Response
	}{
		{"tag", func(e *cmdEnv) []discordtest.Response { return e.tagCmd("cf", memberID, permsNoSend, chanA) }},
		{"info", func(e *cmdEnv) []discordtest.Response {
			return e.sub("info", memberID, opt(optName, "cf", false))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newCmdEnv(t)
			id := e.create("cf", "x")
			mc, _ := message(t, only(t, c.ask(e)))
			e.limit(id, staffRole)
			if got := e.press(mc, memberID, chanA); got != notAllowed {
				t.Errorf("limited to roles: %q, want %q", got, notAllowed)
			}
			e.limit(id)
			if got := e.press(mc, memberID, chanA); got != "" {
				t.Errorf("open again: %q, want it posted", got)
			}
			e.clk.advance(time.Minute)
			ctx := t.Context()
			p, refusal, err := e.m.PrepareDelete(ctx, e.actor(staffID), id)
			if err == nil && !refused(refusal) {
				_, refusal, err = p.Run(ctx)
			}
			if err != nil || refused(refusal) {
				t.Fatalf("delete: %v, %q", err, refusal.English())
			}
			e.m.Reload(ctx)
			if got := e.press(mc, memberID, chanA); got != "Expired." {
				t.Errorf("deleted: %q, want Expired.", got)
			}
			if n := len(e.rest.Created()); n != 1 {
				t.Errorf("%d posts, want the one", n)
			}
		})
	}
}

// limit makes roles the tag id's allowed roles.
func (e *cmdEnv) limit(id int64, roles ...snowflake.ID) {
	e.t.Helper()
	ctx := e.t.Context()
	was, _ := e.tag(id)
	p, refusal, err := e.m.PrepareEdit(ctx, e.actor(staffID), id, Body{Content: was.Content}, Options{AllowedRoles: roles}, was.UpdatedAt)
	if err == nil && !refused(refusal) {
		_, refusal, err = p.Run(ctx)
	}
	if err != nil || refused(refusal) {
		e.t.Fatalf("limit to %v: %v, %q", roles, err, refusal.English())
	}
	e.m.Reload(ctx)
}

// TestInfoPostHere: /tags info of an open tag posts what it showed.
func TestInfoPostHere(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.create("cf", "x", "cloudflare")
	mc, _ := message(t, only(t, e.sub("info", memberID, opt(optName, "cf", false))))
	if got := e.press(mc, modID, chanB); got != notAllowed {
		t.Errorf("another member's press %q", got)
	}
	if got := e.press(mc, memberID, chanB); got != "" {
		t.Fatalf("press %q", got)
	}
	if p := e.posted(0, chanB); len(p.Embeds) != 1 || p.Embeds[0].Title != "cf" || len(p.Embeds[0].Fields) != len(mc.Embeds[0].Fields) {
		t.Errorf("post %+v, want the info shown", p)
	}
}

// TestListPostHere: /tags list posts only the tags everyone may use, whoever posts: a manager's list
// has every tag. With none open there is no button.
func TestListPostHere(t *testing.T) {
	t.Parallel()
	e := newCmdEnv(t)
	e.createWith("secret", "Staff only", Options{AllowedRoles: []snowflake.ID{staffRole}})
	mc, _ := message(t, only(t, e.sub("list", staffID)))
	if !strings.Contains(mc.Embeds[0].Description, "secret") || len(mc.Components) != 0 {
		t.Errorf("no open tag: %+v, want the list without the button", mc)
	}
	e.create("cf", "x")
	e.create("rules", "x")
	for i, by := range []snowflake.ID{staffID, memberID} {
		e.clk.advance(time.Minute)
		mc, _ = message(t, only(t, e.sub("list", by)))
		if strings.Contains(mc.Embeds[0].Description, "secret") != (by == staffID) {
			t.Errorf("%d's list %q", by, mc.Embeds[0].Description)
		}
		if got := e.press(mc, by, chanA); got != "" {
			t.Fatalf("press %q", got)
		}
		if d := e.posted(i, chanA).Embeds[0].Description; d != "`cf`, `rules`" {
			t.Errorf("%d posted %q, want the open tags alone", by, d)
		}
	}
}
