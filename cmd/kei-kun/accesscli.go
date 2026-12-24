package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/locales"
)

// accessUsage is `kei-kun access`' usage line.
const accessUsage = "usage: kei-kun access check USER_ID"

// accessCommand runs `kei-kun access check USER_ID` (ADR 0018 §7): the member's groups,
// capabilities and scopes from the stored access document of the bound server and a REST read
// of the member, for "why can't X do Y" without the dashboard. It reads DISCORD_TOKEN and
// DATABASE_URL, never writes, never migrates.
func accessCommand(ctx context.Context, args []string, get func(string) string, out, errOut io.Writer) int {
	user, err := parseAccessArgs(args)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun access: %v\n%s\n", err, accessUsage) // the exit status is the result
		return exitUsage
	}
	if err := accessCheckEnv(ctx, get, user, out); err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun access: %v\n", err) // the exit status is the result
		return exitFailed
	}
	return exitOK
}

// parseAccessArgs parses the arguments after "access": the user to check. Any error is a usage
// error.
func parseAccessArgs(args []string) (snowflake.ID, error) {
	switch {
	case len(args) == 0:
		return 0, errors.New("want the subcommand check")
	case args[0] != "check":
		return 0, fmt.Errorf("unknown subcommand %q", args[0])
	case len(args) != 2:
		return 0, errors.New("want one user ID")
	}
	id, err := snowflake.Parse(args[1])
	if err != nil || id == 0 {
		return 0, fmt.Errorf("%q is not a user ID", args[1])
	}
	return id, nil
}

// accessCheckEnv connects (one attempt) with get's configuration and runs accessCheck.
func accessCheckEnv(ctx context.Context, get func(string) string, user snowflake.ID, out io.Writer) error {
	r := &envReader{get: get}
	token := r.required("DISCORD_TOKEN")
	url := r.required("DATABASE_URL")
	if err := errors.Join(r.errs...); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	catalog, err := i18n.Load(locales.FS)
	if err != nil {
		return fmt.Errorf("load message catalogs: %w", err)
	}
	pool, err := db.Connect(ctx, url, cliConnectTimeout)
	if err != nil {
		return err
	}
	defer pool.Close()
	client := rest.New(rest.NewClient(token, rest.WithLogger(slog.New(slog.DiscardHandler))))
	defer client.Close(context.WithoutCancel(ctx))
	return accessCheck(ctx, pool, client, catalog, user, out)
}

// memberREST is what accessCheck reads from Discord (dashboard.NewAccess's reads).
type memberREST interface {
	GetMember(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error)
	GetGuild(guildID snowflake.ID, withCounts bool, opts ...rest.RequestOpt) (*discord.RestGuild, error)
}

// accessCheck prints user's answers on the bound server in pool: the member (r), the stored
// access document (the defaults without a row; owner and Administrators only while invalid),
// then every group, capability and scope, and the records not applied.
func accessCheck(ctx context.Context, pool *pgxpool.Pool, r memberREST, catalog *i18n.Catalog, user snowflake.ID,
	out io.Writer,
) error {
	guild, err := cliBoundServer(ctx, pool)
	if err != nil {
		return err
	}
	cat, err := accessCatalog(catalog, guild)
	if err != nil {
		return err
	}
	log := slog.New(slog.DiscardHandler)
	doc, problems, err := settings.Read(ctx, settings.NewRegistry(pool, guild, catalog.English, log), access.SettingsSpec(guild))
	if err != nil {
		return fmt.Errorf("read access settings: %w", err)
	}
	var src core.Source[access.Settings]
	if len(problems) == 0 {
		src = core.Fixed(doc)
	}
	svc := access.New(cat, src, problems, log)
	cctx, cancel := context.WithTimeout(ctx, cliConnectTimeout)
	defer cancel()
	st, err := dashboard.NewAccess(r, guild).Check(cctx, user)
	if err != nil {
		return fmt.Errorf("member %d: %w", user, err)
	}
	printExplanation(out, user, st, svc, problems)
	return nil
}

// printExplanation writes accessCheck's report.
func printExplanation(out io.Writer, user snowflake.ID, st dashboard.Staff, svc *access.Service, problems []core.FieldError) {
	var b strings.Builder
	who := "member"
	switch {
	case st.Owner:
		who = "owner"
	case st.Permissions.Has(discord.PermissionAdministrator):
		who = "administrator"
	}
	fmt.Fprintf(&b, "%d (%s): %s, roles %s\n", user, st.Name, who, joinIDs(st.RoleIDs))
	for _, p := range problems {
		fmt.Fprintf(&b, "access settings invalid, owner and Administrators only: %s\n", p.Error())
	}
	e := svc.Explain(st.Member(user))
	groups := make([]string, len(e.Groups))
	for i, g := range e.Groups {
		groups[i] = string(g)
	}
	fmt.Fprintf(&b, "groups: %s\ncapabilities:\n", orNone(strings.Join(groups, ", ")))
	for _, c := range e.Caps {
		switch {
		case c.OK:
			fmt.Fprintf(&b, "  yes  %s\n", c.ID)
		case c.Missing != 0:
			fmt.Fprintf(&b, "  no   %s (missing %s)\n", c.ID, strings.Join(core.PermissionNames(c.Missing), ", "))
		default:
			fmt.Fprintf(&b, "  no   %s\n", c.ID)
		}
	}
	b.WriteString("scopes:\n")
	for _, s := range e.Scopes {
		in := "out"
		if s.In {
			in = "in "
		}
		fmt.Fprintf(&b, "  %s  %s\n", in, s.ID)
	}
	if skipped := svc.Skipped(); len(skipped) > 0 {
		b.WriteString("records not applied:\n")
		for _, r := range skipped {
			fmt.Fprintf(&b, "  %s\n", r)
		}
	}
	_, _ = io.WriteString(out, b.String()) // the exit status is the result
}

func joinIDs(ids []snowflake.ID) string {
	ss := make([]string, len(ids))
	for i, id := range ids {
		ss[i] = id.String()
	}
	return orNone(strings.Join(ss, ","))
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
