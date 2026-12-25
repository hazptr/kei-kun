package filing

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
)

// failingAfter is the checks, or reads of a repository's forms, GitHub didn't answer in a row
// from which health degrades.
const failingAfter = 3

// Health adds filing to the github module's health: the account and its expiry, a previous token that
// wasn't revoked, the targets that are unavailable or whose forms can't be read, and the forms that
// are switched on but can't be offered (ADR 0026 §13).
func (s *Service) Health(ctx context.Context, h *core.Health) {
	h.AddAll(s.Problems)
	if err := s.report(ctx, h); err != nil {
		s.Log.WarnContext(ctx, "read github account for health", slog.Any("err", err))
		h.Add(core.NoStatus())
	}
}

// pageProblem is one of filing's problems, fixed on the page that connects the account.
func pageProblem(subject core.Value, text core.Msg) core.Problem {
	return core.Problem{State: core.StateDegraded, Subject: subject, Text: text, Fix: core.FixSetting(Group, "")}
}

func (s *Service) report(ctx context.Context, h *core.Health) error {
	a, ok, err := readAccount(ctx, s.Pool, s.GuildID)
	if err != nil {
		return err
	}
	rev, revOK, err := readRevocation(ctx, s.Pool, s.GuildID)
	if err != nil {
		return err
	}
	if revOK {
		if what, bad := revocationProblem(&rev, s.Now()); bad {
			h.Add(pageProblem(core.Literal("@"+rev.login), what))
		}
	}
	if !ok {
		return nil
	}
	ts, err := listTargets(ctx, s.Pool, s.GuildID)
	if err != nil {
		return err
	}
	s.accountHealth(&a, h)
	available := 0
	var bad []core.Problem
	for i := range ts {
		if ts[i].problem == "" {
			available++
			continue
		}
		bad = append(bad, pageProblem(core.Literal(ts[i].name), ts[i].problem.msg()))
	}
	h.Figure(msgHealthTargets(), core.Ratio{N: int64(available), Of: int64(len(ts))})
	for i := range ts {
		if f, ok := s.readFailed(&ts[i]); ok && f.times >= failingAfter {
			bad = append(bad, pageProblem(core.Literal(ts[i].name), msgHealthForms(readMsg(f.err))))
		}
		if f, ok := s.silent.last(ts[i].id); ok && f.times >= failingAfter {
			bad = append(bad, pageProblem(core.Literal(ts[i].name), readMsg(f.err)))
		}
	}
	h.AddAll(bad)
	h.AddAll(s.formsHealth(ts))
	return s.queueHealth(ctx, h)
}

const (
	// waitsLong is how long the oldest filing may wait before health degrades.
	waitsLong = time.Hour
	// outcomesFor is how far back health counts what went wrong.
	outcomesFor = duration.Day
)

// queueHealth adds what waits to be filed, and what lately wasn't or lost its labels.
func (s *Service) queueHealth(ctx context.Context, h *core.Health) error {
	now := s.stamp()
	waits, err := countOpen(ctx, s.Pool, s.GuildID)
	if err != nil {
		return err
	}
	failed, unlabelled, err := countOutcomes(ctx, s.Pool, s.GuildID, now.Add(-outcomesFor))
	if err != nil {
		return err
	}
	q := core.QueueHealth{Label: msgHealthQueue(), Waiting: waits.count, Max: maxWaiting}
	if waits.count > 0 {
		q.OldestAt = waits.oldest
		if s.mode() != ModeOff && now.Sub(waits.oldest) >= waitsLong { // Off holds them on purpose
			h.Add(pageProblem(nil, msgHealthWaiting()))
		}
	}
	h.Queues = append(h.Queues, q)
	if failed > 0 {
		h.Add(pageProblem(nil, msgHealthFailed(failed)))
	}
	if unlabelled > 0 {
		h.Add(pageProblem(nil, msgHealthUnlabelled(unlabelled)))
	}
	return nil
}

// revocationProblem is what is wrong with a replaced token's revocation; false for nothing.
func revocationProblem(r *revocation, now time.Time) (core.Msg, bool) {
	switch {
	case r.late(now):
		return msgHealthRevokeLate(), true
	case r.state == RevocationStateFailed:
		return msgHealthRevokeFailed(), true
	case r.state == RevocationStateUnreadable:
		return msgHealthRevokeUnreadable(), true
	}
	return core.Msg{}, false
}

func (s *Service) accountHealth(a *account, h *core.Health) {
	login := core.Literal("@" + a.login)
	h.Figure(msgHealthAccount(), login)
	if !a.expires.IsZero() {
		h.Figure(msgHealthExpires(), core.At(a.expires))
	}
	switch a.state {
	case StateRejected:
		h.Add(pageProblem(login, msgHealthRejected()))
	case StateUnreadable:
		h.Add(pageProblem(login, msgHealthUnreadable()))
	case StateOK, StateNone:
		if noticeAt(a.expires, s.Now()) > 0 {
			h.Add(pageProblem(login, msgHealthExpiring()))
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failures >= failingAfter {
		h.Add(pageProblem(login, readMsg(s.failing)))
	}
}

// formsHealth is a problem per form switched on that isn't offered.
func (s *Service) formsHealth(ts []target) []core.Problem {
	if s.Settings == nil {
		return nil
	}
	var out []core.Problem
	forms := s.parsedForms()
	for _, ref := range s.Settings.Current().Forms {
		if why, bad := formProblem(ref.Form, ts, forms); bad {
			out = append(out, pageProblem(core.Literal(ref.Form), why))
		}
	}
	return out
}

// formProblem is why the form of key isn't offered; false when it is, or when its target's own
// problem says it already.
func formProblem(key string, ts []target, forms []parsed) (core.Msg, bool) {
	repo, name, _ := splitForm(key)
	for i := range ts {
		t := &ts[i]
		if !strings.EqualFold(t.name, repo) {
			continue
		}
		if t.problem != "" || t.formsRead.IsZero() {
			return core.Msg{}, false
		}
		for _, p := range forms {
			if p.repo != t.id || p.file != name {
				continue
			}
			if p.err != nil {
				return formMsg(p.err), true
			}
			return core.Msg{}, false
		}
		return msgHealthFormGone(), true
	}
	return msgHealthNotConnected(), true
}
