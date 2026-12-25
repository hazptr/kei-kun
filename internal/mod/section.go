package mod

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Moderation section (ADR 0013 §5): the case list and a case, read through
// cases.Service inside db.Read.

// Section is what the Moderation section uses beside the commands' dependencies.
type Section struct {
	People peopleResolver
	// Read runs fn in a bounded read-only transaction: db.Read on the pool.
	Read func(ctx context.Context, fn func(q db.DBTX) error) error
}

// peopleResolver names the users a page shows (people.Resolver). It may wait on Discord for up to
// its budget: the section calls it from requests only.
type peopleResolver interface {
	Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person
}

var _ webapi.Provider = (*Module)(nil)

// Title implements webapi.Provider.
func (*Module) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider: the section is mod.cases.view.
func (*Module) Cap() core.CapID { return CapCasesView }

// API implements webapi.Provider: the case list and a case, under mod.cases.view, and the actions
// (sectionactions.go), each under its own capability. A module built
// without its Section can't serve them: listing it is a wiring bug, which fails the dashboard's
// start (webapi.Collect turns the panic into an error).
func (m *Module) API(r *webapi.Router) {
	if m.section.People == nil || m.section.Read == nil {
		panic("mod: listed as a dashboard section without its Section") //nolint:forbidigo // a wiring bug, see above
	}
	view := r.Need(CapCasesView)
	webapi.Get(view, PathCases, m.listCases)
	webapi.Get(view, PathCase, m.getCase)
	webapi.Patch(r.Need(CapCasesEdit), PathCaseReason, m.editReason)
	webapi.Post(r.Need(memberCap(ActionWarn)), PathWarn, m.warnMember)
	webapi.Post(r.Need(memberCap(ActionNote)), PathNote, m.noteMember)
	webapi.Post(r.Need(memberCap(ActionTimeout)), PathTimeout, m.timeoutMember)
	webapi.Post(r.Need(memberCap(ActionUntimeout)), PathUntimeout, m.untimeoutMember)
	webapi.Post(r.Need(memberCap(ActionKick)), PathKick, m.kickMember)
	webapi.Post(r.Need(memberCap(ActionBan)), PathBan, m.banMember)
	webapi.Post(r.Need(memberCap(ActionTempban)), PathTempban, m.tempbanMember)
	webapi.Post(r.Need(memberCap(ActionSoftban)), PathSoftban, m.softbanMember)
	webapi.Post(r.Need(memberCap(ActionUnban)), PathUnban, m.unbanMember)
	webapi.Get(view, PathReasons, m.listReasons)
	webapi.Get(view, PathChannels, m.listChannels)
	webapi.Get(view, PathChannelActions, m.listChannelActions)
	webapi.Get(view, PathChannelAction, m.getChannelAction)
	purge := r.Need(CapPurge)
	webapi.Query(purge, PathPurgePreview, m.previewPurge)
	webapi.Post(purge, PathPurge, m.purgeChannel)
	channels := r.Need(CapChannels)
	webapi.Post(channels, PathSlowmode, m.setSlowmode)
	webapi.Post(channels, PathLock, m.lockChannel)
	webapi.Post(channels, PathUnlock, m.unlockChannel)
	webapi.Get(view, PathActiveTimeouts, m.listActiveTimeouts)
	webapi.Get(view, PathActiveBans, m.listActiveBans)
	webapi.Get(view, PathActiveChannels, m.listActiveChannels)
	webapi.Get(view, PathLockdown, m.getLockdown)
	lockdown := r.Need(CapLockdown)
	webapi.Query(lockdown, PathLockdownPreview, m.previewLockdownRoute)
	webapi.Post(lockdown, PathLockdown, m.startLockdownRoute)
	webapi.Post(lockdown, PathLockdownEnd, m.endLockdownRoute)
}

// caseCursor is the case list's position: the last case's number.
type caseCursor struct {
	Number int `json:"number"`
}

// maxRowReason is how many characters of a reason a list row carries.
const maxRowReason = 200

// listCases answers GET /cases: a page of the bound server's cases, newest first.
func (m *Module) listCases(r *http.Request) (Cases, error) {
	f, err := parseCaseFilter(r)
	if err != nil {
		return Cases{}, err
	}
	limit := f.Limit
	f.Limit++ // one more tells whether a next page exists
	if checkErr := f.Check(); errors.Is(checkErr, cases.ErrTextShort) {
		days := int(cases.MaxShortTextRange / (24 * time.Hour))
		return Cases{}, &webapi.Error{Status: http.StatusBadRequest, Code: CodeQueryShort, Msg: msgQueryShort(days)}
	} else if checkErr != nil {
		return Cases{}, fmt.Errorf("case list: %w", checkErr)
	}
	ctx := r.Context()
	var found []cases.Case
	err = m.section.Read(ctx, func(q db.DBTX) error {
		var searchErr error
		found, searchErr = m.cases.Search(ctx, q, m.guild, f)
		if searchErr != nil {
			return fmt.Errorf("search: %w", searchErr)
		}
		return nil
	})
	if err != nil {
		return Cases{}, fmt.Errorf("case list: %w", err)
	}
	page := Cases{Items: make([]CaseRow, 0, min(len(found), limit))}
	if len(found) > limit {
		found = found[:limit]
		page.Next = webapi.Cursor(caseCursor{Number: found[limit-1].Number})
	}
	ids := make([]snowflake.ID, 0, 2*len(found))
	for i := range found {
		c := &found[i]
		page.Items = append(page.Items, CaseRow{
			Number: c.Number, Action: c.Action, TargetID: c.TargetID, ModeratorID: optionalID(c.ModeratorID), Source: c.Source,
			CreatedAt: c.At(), ExpiresAt: c.ExpiresAt, Ended: ended(c.End), Reason: rowReason(c.Reason), DM: string(c.DM),
		})
		ids = append(ids, c.TargetID, c.ModeratorID)
	}
	page.People = m.names(ctx, ids)
	return page, nil
}

// getCase answers GET /cases/{n}: the case in full; 404 without one.
func (m *Module) getCase(r *http.Request) (Case, error) {
	n := r.PathValue("n")
	number, err := strconv.Atoi(n)
	if !caseNumber(n) || err != nil { // err: past int, so no such case
		return Case{}, webapi.NotFound()
	}
	return m.caseView(r, number)
}

// caseView is case number in full, for the request's viewer; 404 without one.
func (m *Module) caseView(r *http.Request, number int) (Case, error) {
	ctx := r.Context()
	var (
		c     cases.Case
		found bool
	)
	if err := m.section.Read(ctx, func(q db.DBTX) error {
		var getErr error
		c, found, getErr = m.cases.Get(ctx, q, m.guild, number)
		if getErr != nil {
			return fmt.Errorf("get: %w", getErr)
		}
		return nil
	}); err != nil {
		return Case{}, fmt.Errorf("case %d: %w", number, err)
	}
	if !found {
		return Case{}, webapi.NotFound()
	}
	out := Case{
		Number: c.Number, Action: c.Action, TargetID: c.TargetID, ModeratorID: optionalID(c.ModeratorID), Reason: c.Reason,
		Source: c.Source, CreatedAt: c.At(), ExpiresAt: c.ExpiresAt, Ended: ended(c.End), DM: string(c.DM),
		ReasonEditedAt: c.ReasonEditedAt, ReasonEditedBy: optionalID(c.ReasonEditedBy),
		AuditEntryID: optionalID(c.AuditEntryID), Extra: c.Extra, Actions: caseActions(webapi.ViewerOf(r)),
	}
	if out.Extra == nil {
		out.Extra = map[string]any{}
	}
	if c.LogMessageID != 0 {
		out.JumpURL = discord.MessageURL(m.guild, c.LogChannelID, c.LogMessageID)
	}
	ids := []snowflake.ID{c.TargetID, c.ModeratorID}
	if c.ReasonEditedBy != 0 {
		ids = append(ids, c.ReasonEditedBy)
	}
	out.People = m.names(ctx, ids)
	return out, nil
}

// names resolves ids, each once; zero is nobody.
func (m *Module) names(ctx context.Context, ids []snowflake.ID) map[snowflake.ID]people.Person {
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > 0 && ids[0] == 0 {
		ids = ids[1:]
	}
	return m.section.People.Resolve(ctx, ids, nil)
}

// caseNumber reports whether s may be a case number: 1 to 10 digits without a leading zero.
func caseNumber(s string) bool {
	return s != "" && len(s) <= len(strconv.Itoa(maxCaseNumber)) && s[0] != '0' &&
		!strings.ContainsFunc(s, func(c rune) bool { return c < '0' || c > '9' })
}

// maxCaseNumber is the largest number a case may have (the INTEGER column).
const maxCaseNumber = 1<<31 - 1

// ended is e on the wire; nil for a case nothing ended.
func ended(e cases.End) *Ended {
	switch {
	case e.How == "":
		return nil
	case e.Case == 0:
		return &Ended{How: e.How}
	default:
		return &Ended{How: e.How, Case: &e.Case}
	}
}

// optionalID is id as a nullable wire value: nil for zero.
func optionalID(id snowflake.ID) *snowflake.ID {
	if id == 0 {
		return nil
	}
	return &id
}

// rowReason is a reason as a list row shows it: line breaks, tabs and other control spacing as
// one space each run, the first maxRowReason characters (a base character and its combining marks
// count as one and are never split), "…" right after a cut.
func rowReason(reason string) string {
	reason = strings.Join(strings.FieldsFunc(reason, func(c rune) bool {
		switch c {
		case '\n', '\r', '\t', '\v', '\f', '\u0085', '\u2028', '\u2029':
			return true
		}
		return false
	}), " ")
	end, n := 0, 0
	for end < len(reason) {
		if n == maxRowReason {
			return strings.TrimRightFunc(reason[:end], unicode.IsSpace) + "…"
		}
		end += norm.NFC.NextBoundaryInString(reason[end:], true)
		n++
	}
	return reason
}

// parseCaseFilter reads GET /cases's parameters into a cases.Filter. member, moderator, action
// and source may repeat (a set); an unknown parameter, any other given twice or a value that
// doesn't parse is 400 bad_request, a bad cursor 400 bad_cursor.
func parseCaseFilter(r *http.Request) (cases.Filter, error) {
	if err := webapi.Params(r, "member", "moderator", "action", "source", "active", "from", "to", "q", "before",
		"limit"); err != nil {
		return cases.Filter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	if err := webapi.Once(r, "active", "from", "to", "before"); err != nil {
		return cases.Filter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	var (
		q   = r.URL.Query()
		f   cases.Filter
		err error
	)
	if f.Targets, err = webapi.IDs(r, "member", MaxFilterIDs); err != nil {
		return cases.Filter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	if f.Moderators, err = webapi.IDs(r, "moderator", MaxFilterIDs); err != nil {
		return cases.Filter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	err = parseWhat(q, &f)
	if err != nil {
		return cases.Filter{}, err
	}
	if f.From, f.To, err = webapi.Range(r); err != nil {
		return cases.Filter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	if f.Text, _, err = webapi.Text(r, "q"); err != nil {
		return cases.Filter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	if v, ok := q["before"]; ok {
		var c caseCursor
		if cursorErr := webapi.DecodeCursor(v[0], &c); cursorErr != nil {
			return cases.Filter{}, cursorErr //nolint:wrapcheck // a *webapi.Error for the viewer
		}
		if c.Number < 1 {
			return cases.Filter{}, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadCursor}
		}
		f.Before = c.Number
	}
	if f.Limit, err = webapi.Limit(r); err != nil {
		return cases.Filter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	return f, nil
}

// parseWhat reads action, source and active into f.
func parseWhat(q url.Values, f *cases.Filter) error {
	for _, v := range q["action"] {
		if !slices.Contains(cases.Actions(), v) {
			return webapi.BadParam("action")
		}
		f.Actions = append(f.Actions, v)
	}
	for _, v := range q["source"] {
		if !slices.Contains(cases.Sources(), v) {
			return webapi.BadParam("source")
		}
		f.Sources = append(f.Sources, v)
	}
	if v, ok := q["active"]; ok {
		switch v[0] {
		case "true":
			f.Active = true
		case "false":
		default:
			return webapi.BadParam("active")
		}
	}
	return nil
}
