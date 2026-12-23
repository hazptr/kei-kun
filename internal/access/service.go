// Package access is the access service (ADR 0018): it owns the access settings group (the
// role groups, the grant overrides and the scope overrides) and answers every capability and
// scope check from an in-memory snapshot of it, rebuilt when the document changes. Modules
// declare capabilities and scopes (core.Capable, core.Scoped); the host and the dashboard gate
// on them; a feature asks In where a scope applies and Can only where a check depends on data.
//
// A shared service (ADR 0017 §1): it imports core and settings only and knows no feature's
// capability. Only cmd/kei-kun imports it (the access-consumers lint rule); everything else
// sees it through a consumer interface.
package access

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// Name is the access service's declarer and module name, and its settings group's.
const Name = "access"

// CapManage is the Access page's capability: groups, grants, removing stale or ignored
// records. Locked: the owner and Administrators only.
const CapManage core.CapID = "access.manage"

// Capabilities are the access service's own declarations.
func Capabilities() []core.Capability {
	return []core.Capability{{
		ID: CapManage, Label: msgCapManage(), Help: msgCapManageHelp(), Locked: true, Dangerous: true,
	}}
}

// Service answers capability and scope checks. Create it with New; safe for concurrent use.
type Service struct {
	cat *Catalog
	src core.Source[Settings] // nil: no valid document stored
	log *slog.Logger
	// problems are the stored document's, when src is nil.
	problems []core.FieldError

	snap   atomic.Pointer[snapshot]
	mu     sync.Mutex // serialises rebuilds
	logged sync.Map   // undeclared IDs logged once
}

var (
	_ core.Module   = (*Service)(nil)
	_ core.Reporter = (*Service)(nil)
	_ core.Capable  = (*Service)(nil)
)

// New returns the service over the catalog and the access group's live value; src nil (the
// stored document is invalid, problems saying why) leaves the owner and Administrators only
// until a restart with a valid one (ADR 0004 decision 2). It logs each declarer's capabilities
// and scopes.
func New(cat *Catalog, src core.Source[Settings], problems []core.FieldError, log *slog.Logger) *Service {
	s := &Service{cat: cat, src: src, log: log.With(slog.String("module", Name)), problems: problems}
	if src == nil {
		s.snap.Store(fallback(cat))
		s.log.Error("access settings invalid: owner and Administrators only", slog.Any("problems", problems))
	} else {
		s.snap.Store(build(cat, src.Current()))
	}
	for _, d := range cat.declarers {
		caps := make([]string, len(d.Caps))
		for i := range d.Caps {
			caps[i] = string(d.Caps[i].ID)
		}
		scopes := make([]string, len(d.Scopes))
		for i := range d.Scopes {
			scopes[i] = string(d.Scopes[i].ID)
		}
		if len(caps)+len(scopes) > 0 {
			s.log.Info("access declared", slog.String("declarer", d.Name), slog.Any("capabilities", caps),
				slog.Any("scopes", scopes))
		}
	}
	return s
}

// Name implements core.Module: the access health row.
func (*Service) Name() string { return Name }

// Capabilities implements core.Capable.
func (*Service) Capabilities() []core.Capability { return Capabilities() }

// Catalog is the service's catalog.
func (s *Service) Catalog() *Catalog { return s.cat }

// current is the snapshot of the document in force, rebuilt first when the source holds a new
// one.
func (s *Service) current() *snapshot {
	snap := s.snap.Load()
	if s.src == nil {
		return snap
	}
	doc := s.src.Current()
	if sameDocument(&snap.from, &doc) {
		return snap
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if snap = s.snap.Load(); sameDocument(&snap.from, &doc) {
		return snap
	}
	snap = build(s.cat, doc)
	s.snap.Store(snap)
	return snap
}

// sameDocument reports whether a and b are one installed document: each install decodes fresh,
// so every list of a new document is a new array (an empty one equals an empty one, which is
// the same value).
func sameDocument(a, b *Settings) bool {
	return sameSlice(a.StaffRoles, b.StaffRoles) && sameSlice(a.ModeratorRoles, b.ModeratorRoles) &&
		sameSlice(a.Groups, b.Groups) && sameSlice(a.Grants, b.Grants) && sameSlice(a.Scopes, b.Scopes) &&
		a.guild == b.guild
}

func sameSlice[E any](a, b []E) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

// Check is whether m holds c, and when not, the Discord permission it lacks (Required) or 0 for
// no grant (ADR 0018 §2): an undeclared c is false (logged once at error); the owner and
// Administrators hold every capability, locked ones included; a locked one nobody else; then a
// grant (one of m's roles, or @everyone, which every member holds, in the grant's roles or
// groups, or a hand grant and m holding the Permission), and for a Required capability the
// Permission too.
func (s *Service) Check(m core.Member, c core.CapID) (ok bool, missing discord.Permissions) {
	i, declared := s.cat.capIdx[c]
	if !declared {
		s.undeclared("capability", string(c))
		return false, 0
	}
	return s.current().check(&s.cat.caps[i], i, &m)
}

// Can is Check's ok.
func (s *Service) Can(m core.Member, c core.CapID) bool {
	ok, _ := s.Check(m, c)
	return ok
}

// In is whether m is in any group assigned to scope; an undeclared scope is false (logged once).
// The owner and Administrators are in Staff, and otherwise only in a group holding @everyone.
func (s *Service) In(m core.Member, scope core.ScopeID) bool {
	i, declared := s.cat.scopeIdx[scope]
	if !declared {
		s.undeclared("scope", string(scope))
		return false
	}
	snap := s.current()
	return snap.memberGroups(&m)&snap.scopes[i] != 0
}

// Roles are the roles of the groups assigned to scope, sorted, for a feature that acts on roles
// rather than a member; none for an undeclared scope (logged once). @everyone is never one: a
// record that would make it one doesn't apply. The owner and Administrators, who count as Staff without a role of it, aren't told.
func (s *Service) Roles(scope core.ScopeID) []snowflake.ID {
	i, declared := s.cat.scopeIdx[scope]
	if !declared {
		s.undeclared("scope", string(scope))
		return nil
	}
	snap := s.current()
	var out []snowflake.ID
	for id, r := range snap.roles {
		if r.groups&snap.scopes[i] != 0 {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// ScopeDeclared reports whether scope is a declared scope.
func (s *Service) ScopeDeclared(scope core.ScopeID) bool {
	_, ok := s.cat.scopeIdx[scope]
	return ok
}

// Assignment is scope's groups in force, named for a settings page (ADR 0018 §8): Staff and
// Moderators by their catalog names, a custom group by its name; false for an undeclared scope.
func (s *Service) Assignment(scope core.ScopeID) (core.ScopeAssignment, bool) {
	i, declared := s.cat.scopeIdx[scope]
	if !declared {
		return core.ScopeAssignment{}, false
	}
	snap := s.current()
	a := core.ScopeAssignment{
		Label: s.cat.scopes[i].Label, Groups: make([]core.Msg, 0, len(snap.scopeGroups[i])), Default: !snap.scopeChanged[i],
	}
	for _, g := range snap.scopeGroups[i] {
		a.Groups = append(a.Groups, groupName(snap, g))
	}
	return a, true
}

// groupName is g's name: a built-in group's catalog message, a custom group's own.
func groupName(snap *snapshot, g core.GroupID) core.Msg {
	switch g {
	case core.GroupStaff:
		return msgGroupStaff()
	case core.GroupModerators:
		return msgGroupModerators()
	}
	for _, rec := range snap.from.Groups {
		if rec.ID == string(g) {
			return core.Literal(rec.Name)
		}
	}
	return core.Literal(string(g))
}

// Caps are the capabilities m holds, sorted.
func (s *Service) Caps(m core.Member) []core.CapID {
	snap := s.current()
	var out []core.CapID
	for i := range s.cat.caps {
		if ok, _ := snap.check(&s.cat.caps[i], i, &m); ok {
			out = append(out, s.cat.caps[i].ID)
		}
	}
	slices.Sort(out)
	return out
}

// Declared reports whether c is a declared capability.
func (s *Service) Declared(c core.CapID) bool { return s.cat.Declared(c) }

// Capability is the declared capability c, and false for an undeclared c.
func (s *Service) Capability(c core.CapID) (core.Capability, bool) { return s.cat.Capability(c) }

// Label is c's label, and false for an undeclared c.
func (s *Service) Label(c core.CapID) (core.Msg, bool) {
	cp, ok := s.cat.Capability(c)
	return cp.Label, ok
}

func (s *Service) undeclared(kind, id string) {
	if _, seen := s.logged.LoadOrStore(kind+" "+id, true); !seen {
		s.log.Error("undeclared access ID checked", slog.String("kind", kind), slog.String("id", id))
	}
}

// Explanation is what the service finds about a member: their groups, every capability with
// whether they hold it, and every scope with whether they are in it.
type Explanation struct {
	// Invalid: the document in force is the fallback, the owner and Administrators only.
	Invalid bool
	Groups  []core.GroupID
	Caps    []CapAnswer
	Scopes  []ScopeAnswer
}

// CapAnswer is one capability's answer for a member: whether they hold it, the required
// permission they lack, and why they are granted it (also when only Missing keeps it from them).
type CapAnswer struct {
	ID      core.CapID
	OK      bool
	Missing discord.Permissions
	Why     Why
}

// ScopeAnswer is one scope's answer for a member.
type ScopeAnswer struct {
	ID core.ScopeID
	In bool
}

// Explain answers every capability and scope for m, in declaration order.
func (s *Service) Explain(m core.Member) Explanation {
	snap := s.current()
	e := Explanation{Invalid: snap.invalid}
	g := snap.memberGroups(&m)
	for id, bit := range snap.groups {
		if g&(1<<bit) != 0 {
			e.Groups = append(e.Groups, id)
		}
	}
	slices.Sort(e.Groups)
	for i := range s.cat.caps {
		ok, missing := snap.check(&s.cat.caps[i], i, &m)
		e.Caps = append(e.Caps, CapAnswer{
			ID: s.cat.caps[i].ID, OK: ok, Missing: missing, Why: snap.why(&s.cat.caps[i], i, &m, ok || missing != 0),
		})
	}
	for i := range s.cat.scopes {
		e.Scopes = append(e.Scopes, ScopeAnswer{ID: s.cat.scopes[i].ID, In: g&snap.scopes[i] != 0})
	}
	return e
}

// Skipped are the override records the document holds but the service doesn't apply.
func (s *Service) Skipped() []Record { return slices.Clone(s.current().skipped) }

// Health implements core.Reporter: Down while the document is invalid (the owner and
// Administrators only), Degraded with a problem per ignored record, and one for the stale ones.
func (s *Service) Health(context.Context) core.Health {
	var h core.Health
	snap := s.current()
	if snap.invalid {
		h.Add(core.Problem{State: core.StateDown, Text: msgHealthInvalid(), Fix: core.FixSetting(Name, "")})
		return h
	}
	stale := 0
	var ignored []core.Problem
	for _, r := range snap.skipped {
		if r.Stale {
			stale++
			continue
		}
		ignored = append(ignored, core.Problem{
			State: core.StateDegraded, Subject: s.cat.recordLabel(r), Text: ignoredText(r), Fix: core.FixSetting(Name, ""),
		})
	}
	h.AddAll(ignored)
	if stale > 0 {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthStale(stale), Fix: core.FixSetting(Name, "")})
	}
	return h
}

// recordLabel is the label of r's capability or scope, its ID when nothing declares it.
func (c *Catalog) recordLabel(r Record) core.Msg {
	if cp, ok := c.Capability(core.CapID(r.ID)); ok && r.Kind == kindGrant {
		return cp.Label
	}
	if i, ok := c.scopeIdx[core.ScopeID(r.ID)]; ok && r.Kind == kindScope {
		return c.scopes[i].Label
	}
	return core.Literal(r.ID)
}

// ignoredText is why an ignored record isn't applied.
func ignoredText(r Record) core.Msg {
	switch r.Reason {
	case ReasonLocked:
		return msgHealthLocked()
	case ReasonHand:
		return msgHealthHand()
	default: // ReasonEveryone
		return msgHealthEveryone()
	}
}
