package main

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/botmsg"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/emoji"
	"github.com/hazptr/kei-kun/internal/updates"
)

// The people of a server the commands act in.
const (
	cliMod    = "1215000000000000201" // has Mods
	cliBoss   = "1215000000000000202" // has a role over Mods
	cliPerson = "1215000000000000203"
	cliNobody = "1215000000000000204"
	bossRole  = snowflake.ID(1215000000000000072)
	botRole   = snowflake.ID(1215000000000000073)
)

// startServer is startSocketHost with moderation and more On in a server with members, Mods being moderators.
func startServer(t *testing.T) (*shadowHost, kk) {
	t.Helper()
	get := socketEnv(t)
	s := startSocketHost(t, get, "mod", emoji.Name, botmsg.Name, updates.Name, "github")
	g := discord.Guild{ID: discordtest.GuildID, OwnerID: 1215000000000000200}
	roles := []discord.Role{
		{ID: g.ID, GuildID: g.ID, Name: "@everyone", Permissions: discord.PermissionViewChannel | discord.PermissionSendMessages},
		{ID: cliRole, GuildID: g.ID, Name: "Mods", Position: 1, Permissions: discord.PermissionBanMembers | discord.PermissionKickMembers |
			discord.PermissionModerateMembers | discord.PermissionManageMessages},
		{ID: bossRole, GuildID: g.ID, Name: "Boss", Position: 2},
		{ID: botRole, GuildID: g.ID, Name: "Bot", Position: 9, Permissions: discord.PermissionAdministrator},
	}
	s.client.Caches.AddGuild(discord.CacheGuild{Guild: g})
	s.rest.SetGuild(discord.RestGuild{Guild: g, Roles: roles})
	for i := range roles {
		s.client.Caches.AddRole(roles[i])
	}
	for id, role := range map[string]snowflake.ID{cliMod: cliRole, cliBoss: bossRole, cliPerson: 0, discordtest.SelfID.String(): botRole} {
		m := discord.Member{GuildID: g.ID, User: discord.User{ID: snowflake.MustParse(id), Username: "u" + id[len(id)-3:], Bot: role == botRole}}
		if role != 0 {
			m.RoleIDs = []snowflake.ID{role}
		}
		s.rest.SetMember(m)
		s.client.Caches.AddMember(m)
	}
	k := kk{t, get}
	k.ok("access", "edit", "--moderator-roles", "role:Mods", "--yes")
	return s, k
}

// called is how often the bot called method.
func (s *shadowHost) called(method string) int {
	n := 0
	for _, m := range s.rest.Methods() {
		if m == method {
			n++
		}
	}
	return n
}

// TestCLIAccess: access changes only with --yes, whole lists only as they were typed, and a role only by the ID
// of one; what a member holds is told.
func TestCLIAccess(t *testing.T) {
	t.Parallel()
	_, k := startServer(t)
	for _, tt := range []struct {
		code       int
		line, want string
	}{
		{2, "--staff-roles|role:Mods", "access edit needs --yes"},
		{2, "--staff-roles||--yes", "write null to clear it"},
		{2, "--staff-roles|--yes", "--staff-roles: no value"},
		{2, "--yes", "nothing to change"},
		{2, "--staff-roles|" + shadowChat.String() + "|--yes", "is a channel, not a role"},
		{1, "--staff-roles|" + cliPerson + "|--yes", "Unknown role"},
		{1, `--grants|[{"capability":"mod.ban","groups":[],"roles":[],"hand":true,"role":["1"]}]|--yes`, "bad_request"},
		{2, `--grants|[{"capability":"mod.ban"}]|--yes`, "--grants: groups: missing in object 1"},
		{2, `--grants|[{"capability":"mod.ban","groups":[],"roles":[]}]|--yes`, "--grants: hand: missing"},
		{2, `--scopes|[{"scope":"mod.protected","roles":["` + bossRole.String() + `"]}]|--yes`, "--scopes: groups: missing"},
		{2, `--scopes|{"scope":"mod.protected"}|--yes`, "not a list of objects"},
		{1, "--staff-roles|role:Mods|--base-revision|0|--yes", "conflict"},
	} {
		k.refused(tt.code, tt.want, "", append([]string{"access", "edit"}, strings.Split(tt.line, "|")...)...)
	}
	if out := k.ok("access", "check", cliMod); !strings.Contains(out, "\ngroups: moderators, staff\n") && !strings.Contains(out, "\ngroups: staff, moderators\n") {
		t.Errorf("a moderator: %s", out)
	}
	if out := k.ok("access", "check", cliPerson); !strings.Contains(out, "\ngroups: -\n") {
		t.Errorf("a member: %s", out)
	}
	// Each capability and scope that changed is named, with what it was.
	for _, tt := range []struct{ flag, value, want string }{
		{"--grants", `[{"capability":"mod.ban","groups":[],"roles":["` + bossRole.String() + `"],"hand":false}]`, "+ declarers.mod.caps.mod.ban.grant.roles: " + bossRole.String() + "\n"},
		{"--scopes", `[{"scope":"mod.protected","groups":[],"roles":["` + bossRole.String() + `"]}]`, "- declarers.mod.scopes.mod.protected.members.groups: staff\n"},
		{"--reset-scopes", "mod.protected", "+ declarers.mod.scopes.mod.protected.members.groups: staff\n"},
	} {
		if out := k.ok("access", "edit", tt.flag, tt.value, "--yes"); !strings.Contains(out, tt.want) || strings.Contains(out, "antispam") {
			t.Errorf("%s: %s", tt.flag, out)
		}
	}
	if out := k.ok("access", "edit", "--moderator-roles", "null", "--yes"); !strings.Contains(out, ".roles: "+cliRole.String()+"\n") {
		t.Errorf("cleared: %s", out)
	}
	k.refused(1, "forbidden", "", "mod", "cases", "list", "--by", cliMod)
}

// TestCLIModerates: an action on a member happens once, to the one named, within the rights of who acts; a line
// with something missing does nothing.
func TestCLIModerates(t *testing.T) {
	t.Parallel()
	s, k := startServer(t)
	const bans = discordtest.MethodAddBan
	for _, tt := range []struct {
		code       int
		line, want string
	}{
		{2, "ban|" + cliPerson, "mod members ban needs --yes"},
		{2, "ban|--yes", "missing user"},
		{2, "ban||--yes", "empty argument"},
		{2, "ban|" + cliPerson + "|--reason||--yes", "--reason: it is empty: leave it out"},
		{2, "ban|" + cliPerson + "|--delete-messages||--yes", "--delete-messages: it is empty"},
		{2, "ban|" + cliPerson + "|--once||--yes", "--once: it is empty"},
		{2, "ban|" + cliPerson + "|--reason|--yes", "--reason: no value"},
		{2, "ban|" + cliPerson + "|" + cliBoss + "|--yes", "unexpected"},
		{2, "ban|" + cliPerson + "|--dm=null|--yes", "neither true nor false"},
		{2, "ban|" + shadowChat.String() + "|--yes", "is a channel, not a member"},
		{2, "ban|" + bossRole.String() + "|--yes", "is a role, not a member"},
		{2, "ban|member:u203|--yes", "give the ID"},
		{1, "ban|1215000000000000999|--yes", "it may have been done: the same with --once"},
		{1, "ban|" + cliBoss + "|--yes|--by|" + cliMod, "refused: "},
		{1, "ban|" + cliPerson + "|--yes|--by|" + cliPerson, "forbidden: "},
		{2, "ban|" + cliPerson + "|--yes|--by|", "--by: want one user ID"},
		{1, "ban|" + discordtest.SelfID.String() + "|--yes", "refused: "},
		{1, "tempban|" + cliPerson + "|--yes", "refused: "},
		{2, "tempban|" + cliPerson + "|--duration||--yes", "--duration: it is empty"},
		{1, "timeout|" + cliPerson, "refused: "},
	} {
		k.refused(tt.code, tt.want, "", append([]string{"mod", "members"}, strings.Split(tt.line, "|")...)...)
	}
	if n := s.called(bans) + s.called(discordtest.MethodUpdateMember); n != 0 {
		t.Fatalf("%d actions", n)
	}
	if out := k.ok("mod", "members", "ban", cliPerson, "--reason", "spam", "--yes", "--by", cliMod); !strings.HasPrefix(out, "member: "+cliPerson+" (u203)\ncase: 1\n") || s.called(bans) != 1 {
		t.Errorf("%d bans: %s", s.called(bans), out)
	}
	if out := k.ok("mod", "cases", "reason", "1", "spam links"); !strings.HasPrefix(out, "- reason: spam\n") || !strings.Contains(out, "\n+ reason: spam links\n") {
		t.Errorf("reason: %s", out)
	}
	if out := k.ok("mod", "cases", "show", "1"); !strings.Contains(out, "\nreason: spam links\n") || !strings.Contains(out, "\nmoderatorId: "+cliMod+"\n") {
		t.Errorf("case: %s", out)
	}

	// Its answer lost, the same line with the ID it names bans nobody twice.
	direct := botOn(k.get("CLI_SOCKET")).Client.Transport
	s.rest.SetUser(discord.User{ID: snowflake.MustParse(cliNobody), Username: "gone"})
	code, out, errOut := through(t, func(r *http.Request) (*http.Response, error) {
		resp, err := direct.RoundTrip(r)
		if r.Method == http.MethodPost && err == nil {
			_ = resp.Body.Close()
			return nil, errors.New("connection lost")
		}
		return resp, err
	}, "", "mod", "members", "ban", cliNobody, "--yes")
	once := regexp.MustCompile(`it may have been done: the same with --once ([0-9a-f]{32}) doesn't do it twice, unless the bot restarted`).FindStringSubmatch(errOut)
	if code != 1 || out != "" || once == nil {
		t.Fatalf("no answer = %d, %s%s", code, out, errOut)
	}
	if out := k.ok("mod", "members", "ban", cliNobody, "--yes", "--once", once[1]); !strings.HasPrefix(out, "member: "+cliNobody+" (unknown: the bot is still reading the members)\ncase: 2\n") || s.called(bans) != 2 {
		t.Errorf("%d bans after the second try: %s", s.called(bans), out)
	}

	s.rest.Fail(discordtest.MethodDeleteBan, discordtest.RESTError(http.StatusForbidden, 50013))
	k.refused(1, "done, but: change: not_lifted", "", "mod", "members", "softban", cliBoss, "--yes")
}

// TestCLIPurge: a purge deletes a preview's messages, once, for its viewer; one that takes longer than its answer
// waits says that it runs. No line does it without a preview, or widens one.
func TestCLIPurge(t *testing.T) {
	t.Parallel()
	s, k := startServer(t)
	at := time.Now().Add(-time.Hour)
	for i := range 5 {
		s.rest.SetMessage(discord.Message{
			ID: snowflake.New(at.Add(time.Duration(i) * time.Minute)), ChannelID: shadowChat, Content: "x", CreatedAt: at,
			Author: discord.User{ID: snowflake.MustParse(cliPerson)},
		})
	}
	preview := []string{"mod", "channels", "purge", "preview", "channel:chat"}
	for _, tt := range []struct {
		code       int
		line, want string
	}{
		{1, "", "refused"},
		{2, "--count|", "is no number"},
		{2, "--count=null", "is no number"},
		{2, "--count|3|--member|", "is no ID"},
		{2, "--count|3|--member|" + cliRole.String(), "is a role, not a member"},
		{2, "--count|3|--contains|", "--contains: it is empty"},
		{2, "--count|3|--only|", "--only: it is empty"},
		{2, "--count|3|--before|", "--before: it is empty"},
		{2, "--after|", "--after: it is empty"},
	} {
		args := slices.Clone(preview)
		if tt.line != "" {
			args = append(args, strings.Split(tt.line, "|")...)
		}
		if code, out, errOut := k.run("", args...); code != tt.code && tt.line != "" || code == 0 || tt.line != "" && !strings.Contains(errOut, tt.want) {
			t.Errorf("%q = %d, %s%s", args, code, out, errOut)
		}
	}
	token := func() string {
		out := k.ok(append(preview[:len(preview):len(preview)], "--count", "3")...)
		if !strings.Contains(out, "\ncount: 3\n") {
			t.Fatal(out)
		}
		return strings.Fields(out)[1]
	}
	purge := []string{"mod", "channels", "purge", "channel:chat"}
	first := token()
	k.refused(2, "needs --yes", "", append(purge, first)...)
	k.refused(1, "", "", append(purge, "--yes")...)
	k.refused(1, "refused", "", append(purge, first, "--yes", "--by", cliMod)...)
	if n := s.called(discordtest.MethodBulkDeleteMessages); n != 0 {
		t.Fatalf("%d purges", n)
	}
	if out := k.ok(append(purge, first, "--yes")...); !strings.Contains(out, "\nstate: done\n") || !strings.Contains(out, "\npurge.deleted: 3\n") {
		t.Errorf("purge: %s", out)
	}
	k.refused(1, "refused", "", append(purge, first, "--yes")...)
	second := strings.Fields(k.ok(append(preview[:len(preview):len(preview)], "--count", "2")...))[1]
	s.rest.Block(discordtest.MethodBulkDeleteMessages)
	start := time.Now()
	if out := k.ok(append(purge, second, "--yes")...); !strings.Contains(out, "\nstate: running\n") {
		t.Errorf("a long purge: %s", out)
	}
	if d := time.Since(start); d < 5*time.Second || d > 14*time.Second {
		t.Errorf("answered after %s", d)
	}
}

// TestCLIChannels: a lock or a lockdown whose end came out empty isn't one without an end.
func TestCLIChannels(t *testing.T) {
	t.Parallel()
	s, k := startServer(t)
	for _, tt := range []struct {
		code       int
		line, want string
	}{
		{2, "channels|lock|channel:chat|--for|", "--for: it is empty: leave it out for none"},
		{2, "channels|lock|channel:chat|--for|--reason|x", "--for: no value"},
		{2, "channels|lock|" + cliPerson + "|--reason|", "--reason: it is empty"},
		{2, "channels|slowmode|channel:chat|", "it is empty"},
		{2, "lockdown|set|--version|x|--for||--yes", "--for: it is empty"},
		{2, "lockdown|set|--version|x", "mod lockdown set needs --yes"},
		{1, "lockdown|set|--yes", "conflict"},
		{2, "lockdown|end|--id||--yes", "--id: it is empty"},
		{1, "lockdown|end|--yes", "refused"},
	} {
		k.refused(tt.code, tt.want, "", append([]string{"mod"}, strings.Split(tt.line, "|")...)...)
	}
	if n := s.called(discordtest.MethodUpdateChannel); n != 0 {
		t.Fatalf("%d channels changed", n)
	}
	if out := k.ok("mod", "channels", "slowmode", "channel:chat", "10s"); !strings.Contains(out, "\ndelay: 10\n") {
		t.Errorf("slowmode: %s", out)
	}
	s.rest.Fail(discordtest.MethodUpdateChannel, discordtest.RESTError(http.StatusForbidden, 50013))
	k.refused(1, "", "", "mod", "channels", "slowmode", "channel:chat", "20s")
}

// TestCLIBlocks: a block needs its length and a member; one that isn't there isn't ended.
func TestCLIBlocks(t *testing.T) {
	t.Parallel()
	s, k := startServer(t)
	for _, tt := range []struct {
		code       int
		line, want string
	}{
		{2, "add|--user-id|" + cliPerson + "|--yes", "missing --days"},
		{2, "add|--user-id|" + cliPerson + "|--days||--yes", "is no number"},
		{2, "add|--user-id|" + cliPerson + "|--days|7", "needs --yes"},
		{2, "add|--days|7|--yes", "missing --user-id"},
		{2, "add|--user-id|" + shadowChat.String() + "|--days|7|--yes", "is a channel, not a member"},
		{1, "add|--user-id|" + cliPerson + "|--days|8|--yes", "bad_request"},
		{1, "delete|" + cliPerson + "|--yes", "not_found"},
	} {
		k.refused(tt.code, tt.want, "", append([]string{"github", "blocks"}, strings.Split(tt.line, "|")...)...)
	}
	if n := s.count(t, `SELECT count(*) FROM github_filing_blocks`); n != 0 {
		t.Fatalf("%d blocks", n)
	}
	if out := k.ok("github", "blocks", "add", "--user-id", cliPerson, "--days", "7", "--yes"); !strings.HasPrefix(out, "member: "+cliPerson+" (u203)\n") {
		t.Error(out)
	}
	if out := k.ok("github", "blocks", "delete", cliPerson, "--yes"); out != "member: "+cliPerson+" (u203)\ndeleted: "+cliPerson+"\n" {
		t.Error(out)
	}
}

// TestCLIEmoji: an emoji edit sends only what it changes and its version; deleting some of those named fails.
func TestCLIEmoji(t *testing.T) {
	t.Parallel()
	s, k := startServer(t)
	s.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{{ID: 501, Name: "wave"}, {ID: 502, Name: "wow", Roles: []snowflake.ID{cliRole}}, {ID: 503, Name: "bye"}})
	for _, tt := range []struct {
		code       int
		line, want string
	}{
		{2, "edit|wave|--name|hi", "needs --yes"},
		{2, "edit|wow|--roles||--yes", "write null to clear it"},
		{2, "edit|wow|--roles|" + shadowChat.String() + "|--yes", "is a channel, not a role"},
		{1, "edit|wave|--name|hi|--roles|role:Mods|--yes", "bad_request"},
		{1, "edit|wave|--name|hi|--base-name|old|--yes", "conflict"},
		{1, "edit|nothing|--name|hi|--yes", `nothing named "nothing"`},
		{2, "delete|501,|--yes", "is no ID"},
		{2, "delete||--yes", "it is empty"},
		{1, "delete|--yes", "bad_request"},
	} {
		k.refused(tt.code, tt.want, "", append([]string{"emoji"}, strings.Split(tt.line, "|")...)...)
	}
	if n := len(s.rest.EmojiWrites()); n != 0 {
		t.Fatalf("%d writes", n)
	}
	if out := k.ok("emoji", "edit", "wave", "--name", "hello", "--yes"); out != "- name: wave\n+ name: hello\n" {
		t.Error(out)
	}
	if out := k.ok("emoji", "edit", "502", "--roles", "null", "--yes"); out != "- roles: "+cliRole.String()+"\n+ roles: -\n" {
		t.Error(out)
	}
	k.refused(1, "not all deleted: done: false", "", "emoji", "delete", "503,599", "--yes")
	if got := s.rest.Emojis(discordtest.GuildID); len(got) != 2 {
		t.Errorf("left %+v", got)
	}
}

// TestCLIBotMessage: a message is sent once under its ID; without a clear answer from Discord the command fails.
func TestCLIBotMessage(t *testing.T) {
	t.Parallel()
	s, k := startServer(t)
	k.refused(2, "missing --channel-id", "", "botmsg", "add", "--content", "x")
	k.refused(2, "--content: it is empty", "", "botmsg", "add", "--channel", "channel:chat", "--title", "T", "--content", "")
	k.refused(2, "is no ID", "", "botmsg", "add", "--channel", "channel:chat", "--content", "x", "--ping-role-id", "channel:chat")
	id := "5f0c6f0ea7e54f0b8a55f0c6f0ea7e54"
	line := []string{"botmsg", "add", "--channel", "channel:chat", "--content", "Hello", "--id", id}
	k.ok(line...)
	k.ok(line...)
	if n := s.answers("Hello"); n != 1 {
		t.Errorf("sent %d times", n)
	}
	k.refused(1, "already_sent", "", "botmsg", "add", "--channel", "channel:chat", "--content", "Other", "--id", id)
	s.rest.Fail(discordtest.MethodCreateMessage, discordtest.RESTError(http.StatusBadGateway, 0))
	k.refused(1, "it may not be there: confirmed: false", "", "botmsg", "add", "--channel", "channel:chat", "--content", "Lost")
}

// TestCLIStatusUpdate: an update is written, posted, edited and ended; a post without an answer fails the command.
func TestCLIStatusUpdate(t *testing.T) {
	t.Parallel()
	s, k := startServer(t)
	id := "5f0c6f0e-a7e5-4f0b-8a55-f0c6f0ea7e54"
	k.ok("updates", "add", "--id", id, "--title", "Down", "--text", "Search is down", "--publish=false")
	k.refused(1, "No channel set.", "", "updates", "post", id)
	if code, _, errOut := cli(t, k.get, "set", "updates", "channel", shadowChat.String()); code != 0 {
		t.Fatal(errOut)
	}
	k.ok("updates", "post", id)
	if got := s.rest.Created(); !strings.HasPrefix(got[len(got)-1].Message.Content, "## Down\nSearch is down\n-# Updated ") {
		t.Errorf("posted %+v", got[len(got)-1].Message)
	}
	k.ok("updates", "edit", id, "--title", "Search down")
	k.refused(2, "--yes", "", "updates", "end", id)
	k.ok("updates", "end", id, "--yes")
	if n := s.count(t, `SELECT count(*) FROM status_updates WHERE NOT publish`); n != 1 {
		t.Errorf("%d updates that aren't to be published", n)
	}
	k.ok("updates", "add", "--title", "Up", "--text", "Search is back")
	if n := s.count(t, `SELECT count(*) FROM status_updates WHERE publish`); n != 1 {
		t.Errorf("%d updates to be published, want the one written without --publish", n)
	}
	s.rest.Fail(discordtest.MethodCreateMessage, discordtest.RESTError(http.StatusBadGateway, 0))
	k.refused(1, "it may not be there: status: not_confirmed", "", "updates", "post", id)
}

// TestCLIToken: a GitHub token comes from standard input alone, and no output, error, log or audit row has it.
func TestCLIToken(t *testing.T) {
	t.Parallel()
	s, k := startServer(t)
	secret := "ghp" + "_CanaryCanaryCanaryCanaryCanary12" // refused before GitHub is asked
	var said strings.Builder
	run := func(code int, want, stdin string, args ...string) {
		t.Helper()
		got, out, errOut := k.run(stdin, append([]string{"github", "account"}, args...)...)
		if got != code || !strings.Contains(errOut, want) {
			t.Errorf("%q = %d, %s%s", args, got, out, errOut)
		}
		said.WriteString(out + errOut)
	}
	rest := []string{"--targets", "example/app", "--account-id", "5", "--yes"}
	run(2, "takes no value but -", "", append([]string{"set", "--token", secret}, rest...)...)
	run(2, "takes no value but -", "", append([]string{"set", "--token=" + secret}, rest...)...)
	run(2, "too many words", "", append([]string{"set", secret}, rest...)...)
	run(2, `no command "github …"`, "", "sett", secret)
	run(2, "missing --token", "", append([]string{"set"}, rest...)...)
	run(2, "nothing on standard input", "", append([]string{"set", "--token", "-"}, rest...)...)
	run(1, "token: Not a fine-grained token", secret+"\n", append([]string{"set", "--token", "-"}, rest...)...)
	run(1, "token: Not a fine-grained token", secret, "check", "--token", "-", "--targets", "example/app", "--json")
	run(0, "", "", "set", "--help")
	if strings.Contains(said.String(), "Canary") {
		t.Errorf("the token was said: %s", said.String())
	}
	for _, r := range s.logs.All() {
		if strings.Contains(r.String(), "Canary") {
			t.Errorf("the token was logged: %s", r)
		}
	}
	if n := s.count(t, `SELECT count(*) FROM dashboard_audit a WHERE a::text LIKE '%Canary%'`); n != 0 {
		t.Errorf("%d audit rows have the token", n)
	}
}

// TestCLIOwnRoutes: the dashboard's own commands.
func TestCLIOwnRoutes(t *testing.T) {
	t.Parallel()
	s, k := startServer(t)
	if out := k.ok("status"); !strings.Contains(out, "gateway.state: ") {
		t.Error(out)
	}
	if out := k.ok("audit", "--section", "access"); !strings.HasPrefix(out, "items: ") {
		t.Error(out)
	}
	k.refused(2, "needs --yes", "", "restart")
	k.refused(1, dashboard.CodeRestartRefused, "", "restart", "--yes")
	k.refused(2, "members delete-data needs --yes\nmember: "+cliPerson+" (u203)", "", "members", "delete-data", cliPerson)
	k.refused(2, "is a role, not a member", "", "members", "delete-data", cliRole.String(), "--yes")
	k.refused(1, "missing_capability", "", "members", "delete-data", cliPerson, "--yes", "--by", cliMod)
	if out := k.ok("members", "delete-data", cliPerson, "--yes"); out != "member: "+cliPerson+" (u203)\nmoderation: false\n" {
		t.Error(out)
	}
	if n := s.count(t, `SELECT count(*) FROM dashboard_audit WHERE route LIKE '%delete-data' AND status = 200`); n != 1 {
		t.Errorf("%d deletions", n)
	}
	k.refused(2, `unexpected "extra"`, "", "restart", "extra", "--yes")
}

// TestCLIXP: XP changes by what was typed, once, and is set only from the newest change.
func TestCLIXP(t *testing.T) {
	t.Parallel()
	s, k := startServer(t)
	xp := []string{"levels", "members", "xp", cliPerson}
	k.refused(2, "missing --amount", "", append(xp, "--op", "add")...)
	k.refused(2, "is no number", "", append(xp, "--op", "add", "--amount", "")...)
	k.refused(1, "bad_request", "", append(xp, "--amount", "5")...)
	k.refused(2, "is a channel, not a member", "", "levels", "members", "xp", shadowChat.String(), "--op", "add", "--amount", "5")
	add := slices.Concat(xp, []string{"--op", "add", "--amount", "500", "--reason", "event", "--once", "a"})
	for range 2 {
		if out := k.ok(add...); !strings.HasPrefix(out, "member: "+cliPerson+" (u203)\noldXp: 0\nnewXp: 500\n") {
			t.Error(out)
		}
	}
	k.refused(1, "conflict", "", append(xp, "--op", "set", "--amount", "0", "--reason", "x")...)
	if n := s.count(t, `SELECT xp FROM xp`); n != 500 {
		t.Errorf("%d XP", n)
	}
}
