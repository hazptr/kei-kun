package accessapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The access group's keys, as ResetKeys and the settings patch name them.
const (
	keyStaff      = "staff_roles"
	keyModerators = "moderator_roles"
	keyGroups     = "groups"
	keyGrants     = "grants"
	keyScopes     = "scopes"
)

// keyOf is the document key a change's kind lives in.
func keyOf(kind string) string {
	switch kind {
	case access.KindStaff:
		return keyStaff
	case access.KindModerators:
		return keyModerators
	case access.KindGroup:
		return keyGroups
	case access.KindGrant:
		return keyGrants
	}
	return keyScopes
}

// patch answers PATCH /api/access (ADR 0018 §8). The change is applied to the stored document at
// the request's base revision (another revision is 409 with the page as it is now), diffed
// against it record by record, and authorised per difference: access.manage for anything
// outside scope records, a scope record's editor for it (403 naming the first capability the
// viewer lacks). Then the result must pass the document rules, name only roles the server has
// where it adds one, and keep every record the running code applies (422 per record); then it is
// saved through Set with the base revision, audited three ways (the group's revision, the
// request's audit row, the mod log) and answered with the page. A request that changes nothing
// is a no-op. An invalid stored document takes only resetKeys, from access.manage.
func (a *API) patch(w http.ResponseWriter, r *http.Request) error {
	server := a.locales.ForServer()
	a.audit(r, server, msgAuditBadRequest())
	var req Patch
	if err := webapi.Decode(r.Body, &req); err != nil {
		return err //nolint:wrapcheck // a 400 *webapi.Error for the viewer
	}
	v := webapi.ViewerOf(r)
	base := a.group.Snapshot()
	if base.Version != req.BaseRevision {
		return &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict, Data: a.view(r, base)}
	}
	doc, problems := settings.Decode(a.spec, base.Values)
	if err := checkShape(req, doc, len(problems) > 0); err != nil {
		return err
	}
	next := apply(doc, req)
	var changes []access.Change
	var skipped []access.Record
	if len(problems) == 0 {
		changes = access.Diff(doc, next)
		skipped = a.svc.Catalog().Resolve(doc).Skipped
	}
	lines := a.describe(server, a.roleText(false), changes, req.ResetKeys, doc, next)
	a.audit(r, server, msgAuditTried(joinLines(server, lines)))
	if len(changes) == 0 && len(req.ResetKeys) == 0 {
		a.audit(r, server, msgAuditNoChange())
		return answer(w, a.view(r, base))
	}
	if refused := a.authorise(v.Member, doc, changes, skipped, len(problems) > 0 || len(req.ResetKeys) > 0); refused != nil {
		return refused
	}
	if len(problems) == 0 {
		if refused := a.checkResult(r, doc, next, changes); refused != nil {
			return refused
		}
	}
	patch, err := a.settingsPatch(req, changes, next)
	if err != nil {
		return err
	}
	saved, err := a.save(r, v, patch, next)
	if err != nil {
		return err
	}
	if saved.Version == base.Version {
		a.audit(r, server, msgAuditNoChange())
		return answer(w, a.view(r, saved))
	}
	a.audit(r, server, msgAuditSaved(int(saved.Version), joinLines(server, lines)))
	a.postModLog(r, v.UserID, changes, req.ResetKeys, doc, next)
	return answer(w, a.view(r, saved))
}

// save writes patch as v through the group: 409 with the page on a conflict, 422 on a document
// Set refuses.
func (a *API) save(r *http.Request, v webapi.Viewer, patch settings.Patch, next access.Settings) (settings.Doc, error) {
	saved, err := a.group.Set(r.Context(), settings.Actor{UserID: v.UserID, Via: settings.ViaDashboard}, patch)
	var invalid settings.ValidationError
	switch {
	case errors.Is(err, settings.ErrConflict):
		return settings.Doc{}, &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict, Data: a.view(r, saved)}
	case errors.As(err, &invalid):
		return settings.Doc{}, a.invalid(r, invalid.Fields, next)
	case err != nil:
		return settings.Doc{}, fmt.Errorf("save access settings: %w", err)
	}
	return saved, nil
}

// audit sets the request's audit summary to m, rendered in the server's language.
func (a *API) audit(r *http.Request, server *i18n.Printer, m core.Msg) {
	webapi.SetAuditSummary(r, server.Text(m))
}

// badRequest is 400 bad_request with m.
func badRequest(m core.Msg) error {
	return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: m}
}

// checkShape refuses what no document change means (400): an ID twice across a kind's lists, a
// removal of a record the document doesn't hold, an unknown or repeated reset key, a key both
// reset and changed, and on an invalid document anything but resetKeys.
func checkShape(req Patch, doc access.Settings, invalid bool) error {
	if invalid && (req.StaffRoles != nil || req.ModeratorRoles != nil || len(req.Groups)+len(req.RemoveGroups)+
		len(req.Grants)+len(req.ResetGrants)+len(req.Scopes)+len(req.ResetScopes) > 0) {
		return badRequest(msgInvalidBase())
	}
	touched := map[string]bool{
		keyStaff: req.StaffRoles != nil, keyModerators: req.ModeratorRoles != nil,
		keyGroups: len(req.Groups)+len(req.RemoveGroups) > 0, keyGrants: len(req.Grants)+len(req.ResetGrants) > 0,
		keyScopes: len(req.Scopes)+len(req.ResetScopes) > 0,
	}
	seen := map[string]bool{}
	for _, k := range req.ResetKeys {
		known, ok := touched[k]
		switch {
		case !ok:
			return badRequest(msgUnknownKey(k))
		case seen[k]:
			return badRequest(msgTwice(k))
		case known:
			return badRequest(msgSetAndReset(k))
		}
		seen[k] = true
	}
	checks := []error{
		checkIDs(keys(req.Groups, func(g GroupRecord) string { return g.ID }), req.RemoveGroups, func(id string) bool {
			return slices.ContainsFunc(doc.Groups, func(g access.Group) bool { return g.ID == id })
		}),
		checkIDs(keys(req.Grants, func(g GrantRecord) string { return g.Capability }), req.ResetGrants, func(id string) bool {
			return slices.ContainsFunc(doc.Grants, func(g access.GrantRecord) bool { return g.Capability == id })
		}),
		checkIDs(keys(req.Scopes, func(s ScopeRecord) string { return s.Scope }), req.ResetScopes, func(id string) bool {
			return slices.ContainsFunc(doc.Scopes, func(s access.ScopeRecord) bool { return s.Scope == id })
		}),
	}
	for _, err := range checks {
		if err != nil {
			return err
		}
	}
	return nil
}

// keys are recs' IDs, in order.
func keys[R any](recs []R, id func(R) string) []string {
	out := make([]string, len(recs))
	for i, r := range recs {
		out[i] = id(r)
	}
	return out
}

// checkIDs refuses an ID twice across set and removed, and a removed one held is false for.
func checkIDs(set, removed []string, held func(string) bool) error {
	seen := map[string]bool{}
	for _, id := range slices.Concat(set, removed) {
		if seen[id] {
			return badRequest(msgTwice(id))
		}
		seen[id] = true
	}
	for _, id := range removed {
		if !held(id) {
			return badRequest(msgNoRecord(id))
		}
	}
	return nil
}

// apply is doc with req's changes: records set in place by ID (a new one last), removed ones
// gone, reset keys at their defaults.
func apply(doc access.Settings, req Patch) access.Settings {
	next := doc
	next.StaffRoles, next.ModeratorRoles = slices.Clone(doc.StaffRoles), slices.Clone(doc.ModeratorRoles)
	if req.StaffRoles != nil {
		next.StaffRoles = slices.Clone(*req.StaffRoles)
	}
	if req.ModeratorRoles != nil {
		next.ModeratorRoles = slices.Clone(*req.ModeratorRoles)
	}
	next.Groups = upsert(doc.Groups, req.Groups, req.RemoveGroups, func(g access.Group) string { return g.ID },
		func(g GroupRecord) access.Group {
			return access.Group{ID: g.ID, Name: g.Name, Roles: slices.Clone(g.Roles)}
		})
	next.Grants = upsert(doc.Grants, req.Grants, req.ResetGrants, func(g access.GrantRecord) string { return g.Capability },
		func(g GrantRecord) access.GrantRecord {
			return access.GrantRecord{Capability: g.Capability, Groups: slices.Clone(g.Groups), Roles: slices.Clone(g.Roles), Hand: g.Hand}
		})
	next.Scopes = upsert(doc.Scopes, req.Scopes, req.ResetScopes, func(s access.ScopeRecord) string { return s.Scope },
		func(s ScopeRecord) access.ScopeRecord {
			return access.ScopeRecord{Scope: s.Scope, Groups: slices.Clone(s.Groups), Roles: slices.Clone(s.Roles)}
		})
	for _, k := range req.ResetKeys {
		switch k {
		case keyStaff:
			next.StaffRoles = nil
		case keyModerators:
			next.ModeratorRoles = nil
		case keyGroups:
			next.Groups = nil
		case keyGrants:
			next.Grants = nil
		case keyScopes:
			next.Scopes = nil
		}
	}
	return next
}

// upsert is recs with each of set replacing the record of its ID in place (or appended), and
// the records of removed dropped.
func upsert[R, W any](recs []R, set []W, removed []string, id func(R) string, conv func(W) R) []R {
	out := slices.Clone(recs)
	for _, w := range set {
		rec := conv(w)
		if i := slices.IndexFunc(out, func(r R) bool { return id(r) == id(rec) }); i >= 0 {
			out[i] = rec
		} else {
			out = append(out, rec)
		}
	}
	return slices.DeleteFunc(out, func(r R) bool { return slices.Contains(removed, id(r)) })
}

// authorise refuses a member without the capability one of the changes needs (403 naming the
// first such, in the changes' order), judged on m against doc, the document at the base revision
// the change applies to (never the capabilities the session was checked with: a revocation saved
// since would not count). dashboard.use is always needed; any change to a record the base
// doesn't apply (skipped: stale or ignored) and manage (an invalid document, a reset key) need
// access.manage whatever the changes.
func (a *API) authorise(m core.Member, doc access.Settings, changes []access.Change, skipped []access.Record, manage bool,
) *webapi.Error {
	cat := a.svc.Catalog()
	holds := cat.Holder(doc)
	needs := make([]core.CapID, 0, len(changes)+2)
	needs = append(needs, webapi.CapUse)
	if manage {
		needs = append(needs, access.CapManage)
	}
	for i := range changes {
		ch := &changes[i]
		c := cat.Need(*ch)
		if slices.ContainsFunc(skipped, func(r access.Record) bool { return r.Kind == ch.Kind && r.ID == ch.ID }) {
			c = access.CapManage
		}
		needs = append(needs, c)
	}
	for _, c := range needs {
		if !holds(m, c) {
			cp, _ := cat.Capability(c) // Need names declared capabilities
			return webapi.ErrMissingCapability(c, cp.Label)
		}
	}
	return nil
}

// checkResult refuses a result that fails the document rules, adds a role the server doesn't
// have (503 while its roles aren't cached), or leaves a record the running code wouldn't apply
// (access.Catalog.Refused): 422 with the problems by record.
func (a *API) checkResult(r *http.Request, base, next access.Settings, changes []access.Change) error {
	var fe []core.FieldError
	var joined interface{ Unwrap() []error }
	if err := next.Validate(); errors.As(err, &joined) {
		for _, e := range joined.Unwrap() {
			var f core.FieldError
			if errors.As(e, &f) {
				fe = append(fe, f)
			}
		}
	}
	if len(fe) > 0 {
		return a.invalid(r, fe, next)
	}
	if refused := a.checkRoles(r, changes); refused != nil {
		return refused
	}
	refused := a.svc.Catalog().Refused(base, next, changes)
	if len(refused) == 0 {
		return nil
	}
	p := a.locales.ForRequest(r)
	out := make([]webapi.FieldError, 0, len(refused))
	for _, rec := range refused {
		m := a.refusal(rec, next)
		out = append(out, webapi.FieldError{Field: recordField(rec.Kind, rec.ID), Code: string(m.ID), Message: p.Text(m)})
	}
	return &webapi.Error{Status: http.StatusUnprocessableEntity, Code: CodeRefused, Msg: msgRefused(), Fields: out}
}

// refusal is why the running code wouldn't apply rec, naming its capability or scope.
func (a *API) refusal(rec access.Record, doc access.Settings) core.Msg {
	cat := a.svc.Catalog()
	label := core.Literal(rec.ID)
	if cp, ok := cat.Capability(core.CapID(rec.ID)); ok && rec.Kind == access.KindGrant {
		label = cp.Label
	} else if sc, ok := cat.Scope(core.ScopeID(rec.ID)); ok && rec.Kind == access.KindScope {
		label = sc.Label
	}
	switch {
	case rec.Stale:
		return msgRefusedUnknown(rec.ID)
	case rec.Reason == access.ReasonLocked:
		return msgRefusedLocked(label)
	case rec.Reason == access.ReasonHand:
		return msgRefusedHand(label)
	case rec.Reason == access.ReasonEveryone && rec.Via != "":
		return msgRefusedEveryoneVia(label, groupName(doc, rec.Via))
	}
	return msgRefusedEveryone(label)
}

// checkRoles refuses a role a change adds that the server doesn't have: 422 per record, or 503
// discord_unavailable while the server's roles aren't cached. Removing one is always allowed,
// and a deleted role a record already names stays.
func (a *API) checkRoles(r *http.Request, changes []access.Change) error {
	have := map[snowflake.ID]bool{}
	for role := range a.roles.Roles(a.guild) {
		have[role.ID] = true
	}
	p := a.locales.ForRequest(r)
	var out []webapi.FieldError
	for i := range changes {
		ch := &changes[i]
		for _, id := range ch.AddRoles {
			if len(have) == 0 {
				return &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
			}
			if !have[id] {
				m := msgUnknownRole(id.String())
				out = append(out, webapi.FieldError{Field: recordField(ch.Kind, ch.ID), Code: string(m.ID), Message: p.Text(m)})
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return &webapi.Error{Status: http.StatusUnprocessableEntity, Code: webapi.CodeValidation, Msg: msgInvalid(), Fields: out}
}

// invalid is 422 validation with the document problems fe of next, each at its record.
func (a *API) invalid(r *http.Request, fe []core.FieldError, next access.Settings) error {
	p := a.locales.ForRequest(r)
	fields := a.group.Fields()
	names := a.roleNames()
	out := make([]webapi.FieldError, 0, len(fe))
	for _, e := range fe {
		out = append(out, webapi.FieldError{
			Field: problemField(e.Field(), next), Code: string(e.Msg().ID), Message: settings.FormMessage(p, fields, e, names),
		})
	}
	return &webapi.Error{Status: http.StatusUnprocessableEntity, Code: webapi.CodeValidation, Msg: msgInvalid(), Fields: out}
}

// recordField is where the page shows a record's problem: "staffRoles", "moderatorRoles",
// "groups.<id>", "grants.<capability>", "scopes.<scope>".
func recordField(kind, id string) string {
	switch kind {
	case access.KindStaff:
		return "staffRoles"
	case access.KindModerators:
		return "moderatorRoles"
	case access.KindGroup:
		return "groups." + id
	case access.KindGrant:
		return "grants." + id
	}
	return "scopes." + id
}

// problemField is recordField for a document problem named by position ("groups.2.roles"); a
// group-level problem keeps "".
func problemField(name string, doc access.Settings) string {
	key, n, _, ok := core.SplitItemField(name)
	if !ok {
		switch core.SettingKey(name) {
		case keyStaff:
			return recordField(access.KindStaff, "")
		case keyModerators:
			return recordField(access.KindModerators, "")
		}
		return name
	}
	i := n - 1
	switch {
	case key == keyGroups && i < len(doc.Groups):
		return recordField(access.KindGroup, doc.Groups[i].ID)
	case key == keyGrants && i < len(doc.Grants):
		return recordField(access.KindGrant, doc.Grants[i].Capability)
	case key == keyScopes && i < len(doc.Scopes):
		return recordField(access.KindScope, doc.Scopes[i].Scope)
	}
	return key
}

// settingsPatch is the settings change: each changed key's value from next, each reset key
// removed from the document.
func (a *API) settingsPatch(req Patch, changes []access.Change, next access.Settings) (settings.Patch, error) {
	p := settings.Patch{BaseVersion: req.BaseRevision, Reset: slices.Clone(req.ResetKeys)}
	if len(changes) == 0 {
		return p, nil
	}
	enc, err := settings.Encode(a.spec, next)
	if err != nil {
		return settings.Patch{}, fmt.Errorf("encode access settings: %w", err)
	}
	p.Values = map[string]json.RawMessage{}
	for i := range changes {
		if k := keyOf(changes[i].Kind); !slices.Contains(req.ResetKeys, k) {
			p.Values[k] = enc[k]
		}
	}
	return p, nil
}

// joinLines joins change lines for an audit summary or a post.
func joinLines(p *i18n.Printer, lines []string) string {
	return strings.Join(lines, p.Text(msgSepChanges()))
}
