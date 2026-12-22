package filing

import (
	"context"
	"strconv"
	"strings"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

const (
	// failingAfter is the checks GitHub didn't answer in a row from which health degrades.
	failingAfter = 3
	dateFormat   = "2006-01-02"
)

// Health is filing's part of the github module's health.
type Health struct {
	// Connected: an account is connected, so the module isn't off whatever it indexes.
	Connected bool
	Fields    []core.Field
	// Problems are one short text each; any degrades the module.
	Problems []string
}

// Health reports the account and its expiry, the targets that are unavailable and the forms that
// are switched on but can't be offered (ADR 0026 §13).
func (s *Service) Health(ctx context.Context) Health {
	var h Health
	if len(s.Problems) > 0 {
		h.Problems = append(h.Problems, "Issue filing settings invalid")
	}
	a, ok, err := readAccount(ctx, s.Pool, s.GuildID)
	if err != nil {
		h.Problems = append(h.Problems, err.Error())
		return h
	}
	rev, revOK, err := readRevocation(ctx, s.Pool, s.GuildID)
	if err != nil {
		h.Problems = append(h.Problems, err.Error())
		return h
	}
	if revOK && !rev.finished.IsZero() && !rev.revoked {
		h.Fields = append(h.Fields, core.Field{Name: "Previous token", Value: "@" + rev.login + ": not revoked"})
	}
	if !ok {
		return h
	}
	h.Connected = true
	s.accountHealth(&a, &h)
	ts, err := listTargets(ctx, s.Pool, s.GuildID)
	if err != nil {
		h.Problems = append(h.Problems, err.Error())
		return h
	}
	available := 0
	for i := range ts {
		if ts[i].problem == "" {
			available++
			continue
		}
		h.Problems = append(h.Problems, discordfmt.Escape(ts[i].name)+": "+strings.ReplaceAll(string(ts[i].problem), "_", " "))
	}
	h.Fields = append(h.Fields, core.Field{Name: "Filing targets", Value: strconv.Itoa(available) + "/" + strconv.Itoa(len(ts)) + " available"})
	h.Problems = append(h.Problems, s.formsHealth(ts)...)
	return h
}

func (s *Service) accountHealth(a *account, h *Health) {
	v := "@" + a.login
	if !a.expires.IsZero() {
		v += ", expires " + a.expires.UTC().Format(dateFormat)
	}
	h.Fields = append(h.Fields, core.Field{Name: "Filing account", Value: v})
	switch a.state {
	case StateRejected:
		h.Problems = append(h.Problems, "GitHub account token rejected")
	case StateUnreadable:
		h.Problems = append(h.Problems, "Reconnect the GitHub account")
	case StateOK, StateNone:
		if noticeAt(a.expires, s.Now()) > 0 {
			h.Problems = append(h.Problems, "GitHub account token expires "+a.expires.UTC().Format(dateFormat))
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failures >= failingAfter {
		h.Problems = append(h.Problems, "GitHub account check failing: "+s.failing.Error())
	}
}

// formsHealth names the forms switched on that aren't offered.
func (s *Service) formsHealth(ts []target) []string {
	if s.Settings == nil {
		return nil
	}
	var out []string
	forms := s.parsedForms()
	for _, ref := range s.Settings.Current().Forms {
		if why := formProblem(ref.Form, ts, forms); why != "" {
			out = append(out, discordfmt.Escape(ref.Form)+": "+why)
		}
	}
	return out
}

// formProblem is why the form of key isn't offered; "" when it is, or when its target's own problem
// says it already.
func formProblem(key string, ts []target, forms []parsed) string {
	repo, name, _ := splitForm(key)
	for i := range ts {
		t := &ts[i]
		if !strings.EqualFold(t.name, repo) {
			continue
		}
		if t.problem != "" || t.formsRead.IsZero() {
			return ""
		}
		for _, p := range forms {
			if p.repo != t.id || p.file != name {
				continue
			}
			if p.err != nil {
				return p.err.Error()
			}
			return ""
		}
		return "form not found"
	}
	return "not a connected repository"
}
