package mod

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The Active page's people (ADR 0025 §10), and the member page's Active panel: who is timed out, and the
// temporary bans. Its channels are in channelsection.go.

// timedOutMember is a member with a timeout running.
type timedOutMember struct {
	member discord.Member
	until  time.Time
}

// listActiveTimeouts answers GET /active/timeouts from the member cache, which has the timeouts given
// outside the bot too.
func (m *Module) listActiveTimeouts(r *http.Request) (ActiveTimeouts, error) {
	ctx := r.Context()
	if err := webapi.Params(r, "member"); err != nil {
		return ActiveTimeouts{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	only, err := parseMember(r.URL.Query())
	if err != nil {
		return ActiveTimeouts{}, err
	}
	found := m.timedOutMembers(only)
	out := ActiveTimeouts{Items: []ActiveTimeout{}, Total: len(found)}
	found = found[:min(len(found), MaxTimeouts)]
	ids := make([]snowflake.ID, len(found))
	ends := make(map[snowflake.ID]time.Time, len(found))
	for i := range found {
		ids[i] = found[i].member.User.ID
		ends[ids[i]] = found[i].until
	}
	var of map[snowflake.ID]cases.Case
	if len(ids) > 0 {
		if err := m.section.Read(ctx, func(q db.DBTX) (err error) {
			of, err = m.cases.TimeoutsEnding(ctx, q, m.guild, ends)
			return err //nolint:wrapcheck // names the read
		}); err != nil {
			return ActiveTimeouts{}, err
		}
	}
	v := webapi.ViewerOf(r)
	for i := range found {
		f := &found[i]
		item := ActiveTimeout{UserID: ids[i], EndsAt: f.until, CanLift: v.Can(CapTimeout) && m.mayLift(v, &f.member)}
		// Without a case someone changed the timeout outside the bot, and nothing says who.
		if c, ok := of[item.UserID]; ok {
			item.Case, item.ModeratorID, item.Reason = &c.Number, optionalID(c.ModeratorID), rowReason(c.Reason)
			ids = append(ids, c.ModeratorID)
		}
		out.Items = append(out.Items, item)
	}
	out.People = m.names(ctx, ids)
	return out, nil
}

// timedOutMembers are the members timed out now, the first to end first; only alone unless 0.
func (m *Module) timedOutMembers(only snowflake.ID) []timedOutMember {
	members := m.caches.Members(m.guild)
	if only != 0 {
		members = func(yield func(discord.Member) bool) {
			if mem, ok := m.caches.Member(m.guild, only); ok {
				yield(mem)
			}
		}
	}
	var out []timedOutMember
	now := m.now()
	for mem := range members { // under the cache's lock: nothing else is read of it here
		if until := mem.CommunicationDisabledUntil; until != nil && until.After(now) {
			out = append(out, timedOutMember{member: mem, until: *until})
		}
	}
	slices.SortFunc(out, func(a, b timedOutMember) int {
		return cmp.Or(a.until.Compare(b.until), cmp.Compare(a.member.User.ID, b.member.User.ID))
	})
	return out
}

// mayLift reports whether the viewer's untimeout of mem would pass the checks of who they are.
func (m *Module) mayLift(v webapi.Viewer, mem *discord.Member) bool {
	refusal, err := m.targetRefusal(Actor{Member: v.Member},
		Target{ID: mem.User.ID, Bot: mem.User.Bot || mem.User.System, Member: mem}, targetRules{member: true, botRank: true, actorRank: true})
	return err == nil && !refused(refusal)
}

// listActiveBans answers GET /active/bans: a page of the temporary bans that haven't ended.
func (m *Module) listActiveBans(r *http.Request) (ActiveBans, error) {
	ctx := r.Context()
	if err := webapi.Params(r, "member", "before", "limit"); err != nil {
		return ActiveBans{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	q := r.URL.Query()
	only, err := parseMember(q)
	if err != nil {
		return ActiveBans{}, err
	}
	after, err := parseUnbanCursor(q)
	if err != nil {
		return ActiveBans{}, err
	}
	limit, err := webapi.Limit(r)
	if err != nil {
		return ActiveBans{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	var (
		rows []unban
		of   map[int64]cases.Case
	)
	if err := m.section.Read(ctx, func(q db.DBTX) (err error) {
		if rows, err = listUnbans(ctx, q, m.guild, only, after, limit+1); err != nil {
			return err
		}
		ids := make([]int64, 0, len(rows))
		for i := range rows {
			if rows[i].caseID != 0 {
				ids = append(ids, rows[i].caseID)
			}
		}
		of, err = m.cases.ByIDs(ctx, q, ids)
		return err //nolint:wrapcheck // names the read
	}); err != nil {
		return ActiveBans{}, err
	}
	page := ActiveBans{Items: []ActiveBan{}}
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		page.Next = webapi.Cursor(unbanCursor{RunAt: last.runAt, ID: last.id})
	}
	canUnban := webapi.ViewerOf(r).Can(CapBan)
	ids := make([]snowflake.ID, 0, 2*len(rows))
	for i := range rows {
		item := rows[i].wire(of)
		item.CanUnban = canUnban
		page.Items = append(page.Items, item)
		ids = append(ids, item.UserID)
		if item.ModeratorID != nil {
			ids = append(ids, *item.ModeratorID)
		}
	}
	page.People = m.names(ctx, ids)
	return page, nil
}

// wire is u on the wire, its reason and moderator those of its case among of, where they may have been
// changed; before it has one, those it will be opened with.
func (u *unban) wire(of map[int64]cases.Case) ActiveBan {
	out := ActiveBan{UserID: u.target, EndsAt: u.runAt, ModeratorID: optionalID(u.Moderator), Reason: rowReason(u.Reason)}
	if c, ok := of[u.caseID]; ok {
		out.Case, out.ModeratorID, out.Reason = &c.Number, optionalID(c.ModeratorID), rowReason(c.Reason)
	}
	switch u.cause {
	case "", causePermissions, causeRateLimited, causeNoAnswer:
		out.Cause = string(u.cause)
	default:
		out.Cause = string(causeOther) // an earlier version kept the error's text
	}
	return out
}

// parseUnbanCursor is the place the cursor before holds; the start without one.
func parseUnbanCursor(q url.Values) (unbanCursor, error) {
	var c unbanCursor
	switch v := q["before"]; len(v) {
	case 0:
		return c, nil
	case 1:
		if err := webapi.DecodeCursor(v[0], &c); err != nil {
			return c, err //nolint:wrapcheck // a *webapi.Error for the viewer
		}
		if c.ID < 1 || c.RunAt.IsZero() {
			return c, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadCursor}
		}
		return c, nil
	default:
		return c, badParam("before")
	}
}

// parseMember reads member, one user's ID; 0 without it.
func parseMember(q url.Values) (snowflake.ID, error) {
	ids, err := parseIDs(q, "member")
	switch {
	case err != nil:
		return 0, err
	case len(ids) > 1:
		return 0, badParam("member")
	case len(ids) == 0:
		return 0, nil
	}
	return ids[0], nil
}
