package main

import (
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// featurePackages are the packages under internal/ that hold features (depguard's
// features-independent), component and modal handlers included.
func featurePackages() []string {
	return []string{
		"antispam", "modlog", "status", "healthcheck", "mod", "cmdsync", "extannounce", "extlookup",
		"github", "tags", "autoresp", "sticky", "botmsg", "updates", "welcome", "levels", "extindex", "emoji", "reports", "quotes", "starboard",
	}
}

// accessReadExceptions are the places a feature may still read roles or permissions (ADR 0018 §2),
// as "<package>/<file>:<declaration>: <what>". An entry nothing matches fails too, so the list
// stays as short as the code.
func accessReadExceptions() []string {
	return []string{
		// The bot's own permissions, for its invite and the health check.
		"antispam/antispam.go:Permissions: discord.Permission",
		"modlog/modlog.go:Permissions: discord.Permission",
		"mod/mod.go:Permissions: discord.Permission",
		"extannounce/send.go:Permissions: discord.Permission",
		"github/github.go:Permissions: discord.Permission",
		"tags/tags.go:Permissions: discord.Permission",
		"autoresp/autoresp.go:Permissions: discord.Permission",
		"sticky/sticky.go:Permissions: discord.Permission",
		"botmsg/botmsg.go:Permissions: discord.Permission",
		"updates/updates.go:Permissions: discord.Permission",
		"welcome/welcome.go:Permissions: discord.Permission",
		"levels/levels.go:Permissions: discord.Permission",
		"emoji/emoji.go:Permissions: discord.Permission",
		"reports/reports.go:Permissions: discord.Permission",
		"quotes/quotes.go:Permissions: discord.Permission",
		"starboard/starboard.go:Permissions: discord.Permission",
		"starboard/look.go:search: discord.Permission",       // the bot's, before it reads the starboard
		"starboard/remove.go:deletePost: discord.Permission", // the bot's, before it deletes there
		"starboard/remove.go:access: discord.Permission",     // the bot's, whether it sees a channel
		// Which roles see a channel, no member's: a message is shown only where all of them can read it.
		"starboard/audience.go:rightsIn: Permissions",
		"starboard/audience.go:can: discord.Permission",
		"quotes/quotes.go:needed: discord.Permission",           // the bot's in a channel, before a quote
		"quotes/text.go:Channel: discord.Permission",            // everyone's: whether a channel's name may be drawn
		"reports/reports.go:pingPermission: discord.Permission", // the bot's, named when it's missing
		"sticky/item.go:missing: discord.Permission",            // what it lacks in a channel, found before a call
		"welcome/welcome.go:placeProblem: discord.Permission",   // the same
		"botmsg/send.go:toSend: discord.Permission",             // the same
		"botmsg/send.go:toEdit: discord.Permission",
		"botmsg/send.go:toFind: discord.Permission",
		"botmsg/botmsg.go:pingPermission: discord.Permission", // the bot's in a channel, before a ping
		"updates/updates.go:toFind: discord.Permission",       // the same
		"updates/post.go:sees: discord.Permission",            // before the look for a post
		"github/references.go:mayReply: discord.Permission",   // the bot's in a channel, before a reply
		"cmdsync/cmdsync.go:invite: Permissions",
		// Whom Discord shows a command to: the permissions of the roles granted it, no member's (§6).
		"cmdsync/listing.go:PickerCaps: discord.Permission",
		"cmdsync/listing.go:standIns: discord.Permission",
		"cmdsync/listing.go:holds: Permissions",
		"cmdsync/listing.go:holds: discord.Permission",
		"antispam/notice.go:noticePermissions: discord.Permission", // the notice's, named when Discord refuses it
		"mod/native.go:nativeHealth: discord.Permission",           // the bot's, named when it's missing
		"mod/native.go:auditLogDenied: discord.Permission",
		// A capability's Discord permission, in its declaration (§6, §11).
		"mod/access.go:Capabilities: discord.Permission",
		"tags/access.go:Capabilities: discord.Permission",
		"autoresp/access.go:Capabilities: discord.Permission",
		"sticky/access.go:Capabilities: discord.Permission",
		"botmsg/access.go:Capabilities: discord.Permission",
		"updates/access.go:Capabilities: discord.Permission",
		"levels/access.go:Capabilities: discord.Permission",
		"emoji/access.go:Capabilities: discord.Permission",
		// Discord's own gates: the permission the bot needs for a member action, and the role
		// hierarchy of the bot and the caller against a target or a reward role.
		"mod/checks.go:botPermission: discord.Permission",
		"mod/checks.go:botRankRefusal: RoleIDs",
		"mod/checks.go:actorRankRefusal: RoleIDs",
		"antispam/antispam.go:botCanBan: discord.Permission",
		"antispam/antispam.go:botCanBan: RoleIDs",
		// Who has the bot delete messages could do it themselves.
		"autoresp/section.go:mayDelete: Permissions",
		"autoresp/section.go:mayDelete: discord.Permission",
		// A channel action's permissions in the very channel, of the bot and the caller, and the
		// channels a viewer of the dashboard can see (ADR 0025 §4, §10).
		"mod/place.go:needs: discord.Permission",
		"mod/place.go:actorLacks: RoleIDs",
		"mod/place.go:visibilityOf: RoleIDs",
		"mod/place.go:visibilityOf: discord.Permission",
		// Who can read the reports channel: they would see who reported them (ADR 0038 §4).
		"reports/channel.go:sees: discord.Permission",
		"mod/purge.go:purgePermission: discord.Permission",
		"mod/slowmode.go:slowmodePermission: discord.Permission",
		// A lock changes four permissions in a channel: those it takes, who had them, and who of the
		// bot, the exempt roles and everyone else gets which (ADR 0025 §7).
		"mod/lockplan.go:lockPermissions: discord.Permission",
		"mod/lockplan.go:permissions: Permissions",
		"mod/lockplan.go:permissions: discord.Permission",
		"mod/lockplan.go:administrator: Permissions",
		"mod/lockplan.go:administrator: discord.Permission",
		"mod/lockplan.go:open: discord.Permission",
		"mod/lockplan.go:byRoles: discord.Permission",
		"mod/lockplan.go:plan: discord.Permission",
		"mod/locks.go:lockPlaceRefusal: discord.Permission",
		"mod/locks.go:botLacksToLock: discord.Permission",
		"mod/lockwork.go:serverScene: RoleIDs",
		"mod/lockwork.go:writeOverwrite: discord.Permission",
		"mod/mod.go:discordREST: discord.Permission",
		"levels/roles.go:botTop: RoleIDs",
		"emoji/add.go:botMay: discord.Permission",
		// What the bot needs in the vote channel.
		"emoji/vote.go:votePermissions: discord.Permission",
		"levels/section.go:viewerTop: RoleIDs",
		// Reward roles the member holds, to add and remove the difference (not an access check).
		"levels/roles.go:syncRoles: RoleIDs",
		"levels/promotions.go:findPromotions: discord.Permission", // the bot's, to give them
		// What the bot needs for Post here (posthere.Permissions), part of what each declares.
		"emoji/emoji.go:Permissions: Permissions",
		"extlookup/lookup.go:Permissions: Permissions",
		"github/github.go:Permissions: Permissions",
		"levels/levels.go:Permissions: Permissions",
		"tags/tags.go:Permissions: Permissions",
		// The reward role a member holds, shown on their rank card (not an access check).
		"levels/rank.go:memberOf: RoleIDs",
		// A member's channel permissions before a public answer in their name (core.CanPostIn).
		"tags/commands.go:slashTag: Permissions",
		// A tag's allowed roles (ADR 0016 §4): Discord roles picked per tag,
		// a deliberate exception to ADR 0018 §5's scopes.
		"tags/options.go:may: RoleIDs",
		// Who may use a saved command (ADR 0034 §2): the roles picked per command, the same exception,
		// kept in the setting that names them.
		"mod/settings.go:SettingsSpec: settings.Roles",
		"mod/saved.go:mayUse: RoleIDs",
		// The dashboard applies the same rule to the session's roles (ADR 0016 §4).
		"tags/section.go:viewerOf: RoleIDs",
		// The roles an auto response is not for (ADR 0023): picked per rule, the same exception.
		"autoresp/step.go:placeOf: RoleIDs",
		// Log content: the roles a leaving member had and a member update's role changes.
		"modlog/embeds.go:LeaveEmbed: RoleIDs",
		"modlog/embeds.go:MemberUpdateEmbeds: RoleIDs",
	}
}

// No feature decides access from roles or permissions itself, nor keeps a role list of its own
// (ADR 0018 §2, §5): it names a capability or a scope. Flags, outside accessReadExceptions,
// Discord permission constants, reads of a member's RoleIDs or Permissions, and settings.Roles
// fields.
func TestNoAccessReadsInFeatures(t *testing.T) {
	t.Parallel()
	exceptions := accessReadExceptions()
	used := map[string]bool{}
	for _, pkg := range featurePackages() {
		dir := filepath.Join("..", "..", "internal", pkg)
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Fatalf("%s: no Go files", pkg)
		}
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			for _, r := range accessReads(t, path) {
				key := fmt.Sprintf("%s/%s:%s: %s", pkg, filepath.Base(path), r.decl, r.what)
				if r.what == "settings.Roles" && !slices.Contains(exceptions, key) {
					t.Errorf("%s: a role-list setting; declare a scope instead (Spec.Scopes)", r.pos)
					continue
				}
				if !slices.Contains(exceptions, key) {
					t.Errorf("%s: %s reads %s; name a capability or scope (ADR 0018 §2), or add %q "+
						"to accessReadExceptions if it's one of §2's exceptions", r.pos, r.decl, r.what, key)
					continue
				}
				used[key] = true
			}
		}
	}
	for _, e := range exceptions {
		if !used[e] {
			t.Errorf("exception %q matches nothing; drop it", e)
		}
	}
}

type accessRead struct {
	pos  token.Position
	decl string // the top-level declaration it is in
	what string // "discord.Permission", "RoleIDs", "Permissions", "settings.Roles"
}

func accessReads(t *testing.T, path string) []accessRead {
	t.Helper()
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	f, err := goparser.ParseFile(fset, path, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []accessRead
	for _, d := range f.Decls {
		name := declName(d)
		ast.Inspect(d, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			what := ""
			if x, ok := sel.X.(*ast.Ident); ok && (x.Name == "discord" || x.Name == "settings") {
				switch {
				case x.Name == "discord" && strings.HasPrefix(sel.Sel.Name, "Permission") &&
					sel.Sel.Name != "Permissions":
					what = "discord.Permission"
				case x.Name == "settings" && sel.Sel.Name == "Roles":
					what = "settings.Roles"
				}
			} else if sel.Sel.Name == "RoleIDs" || sel.Sel.Name == "Permissions" {
				what = sel.Sel.Name
			}
			if what != "" {
				out = append(out, accessRead{pos: fset.Position(sel.Pos()), decl: name, what: what})
			}
			return true
		})
	}
	return out
}

// declName is a top-level declaration's name: a function's (without its receiver), or a
// const, var or type spec's first name.
func declName(d ast.Decl) string {
	switch d := d.(type) {
	case *ast.FuncDecl:
		return d.Name.Name
	case *ast.GenDecl:
		for _, s := range d.Specs {
			switch s := s.(type) {
			case *ast.ValueSpec:
				return s.Names[0].Name
			case *ast.TypeSpec:
				return s.Name.Name
			}
		}
	}
	return "?"
}
