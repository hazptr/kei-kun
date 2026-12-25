package filing

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
	"github.com/hazptr/kei-kun/internal/secrets"
)

// problem is why a target is unavailable, as stored.
type problem string

const (
	problemNotFound  problem = "not_found"
	problemForbidden problem = "forbidden"
	problemMoved     problem = "moved"
	problemReplaced  problem = "replaced"
	problemPrivate   problem = "private"
	problemArchived  problem = "archived"
	problemIssuesOff problem = "issues_off"
	problemRefused   problem = "refused"
)

// msg says what p is and what to change on GitHub.
func (p problem) msg() core.Msg {
	switch p {
	case problemForbidden:
		return msgProblemForbidden()
	case problemMoved:
		return msgProblemMoved()
	case problemReplaced:
		return msgProblemReplaced()
	case problemPrivate:
		return msgProblemPrivate()
	case problemArchived:
		return msgProblemArchived()
	case problemIssuesOff:
		return msgProblemIssuesOff()
	case problemRefused:
		return msgProblemRefused()
	default:
		return msgProblemNotFound()
	}
}

// The fields a refusal names.
const (
	fieldToken   = "token"
	fieldTargets = "targets"
)

// targetField is the field of target i.
func targetField(i int) string { return fieldTargets + "." + strconv.Itoa(i) }

// refusal is what a request has to change, by field; it says what to do on GitHub.
type refusal []refused

type refused struct {
	field string
	msg   core.Msg
}

// Error implements error.
func (r refusal) Error() string {
	parts := make([]string, len(r))
	for i := range r {
		parts[i] = r[i].field + ": " + r[i].msg.English()
	}
	return strings.Join(parts, "; ")
}

func refuse(field string, msg core.Msg) error { return refusal{{field, msg}} }

// maxToken bounds a pasted token; GitHub's are about 93 characters.
const maxToken = 255

// fineGrained is a fine-grained token (ADR 0026: a classic one could change code).
var fineGrained = regexp.MustCompile(`^github_pat_[A-Za-z0-9_]+$`)

// tokenShape refuses a token GitHub needn't be asked about.
func (s *Service) tokenShape(tok secrets.Value) error {
	switch {
	case tok.Empty():
		return refuse(fieldToken, msgTokenMissing())
	case !s.indexToken.Empty() && tok.Equal(s.indexToken):
		return refuse(fieldToken, msgTokenIsBotToken())
	case tok.Len() > maxToken || !tok.Match(fineGrained):
		return refuse(fieldToken, msgTokenNotFineGrained())
	}
	return nil
}

// targetNames are names as asked of GitHub: in lower case, checked.
func targetNames(names []string) ([]string, error) {
	switch {
	case len(names) == 0:
		return nil, refuse(fieldTargets, msgTargetsNone())
	case len(names) > MaxTargets:
		return nil, refuse(fieldTargets, msgTargetsTooMany(MaxTargets))
	}
	var bad refusal
	out := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	first := ""
	for i, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		if !ghhttp.ValidRepo(n) {
			bad = append(bad, refused{targetField(i), msgTargetBadName()})
			continue
		}
		owner, _, _ := strings.Cut(n, "/")
		if first == "" {
			first = owner
		}
		switch {
		case seen[n]:
			bad = append(bad, refused{targetField(i), msgTargetTwice()})
		case owner != first:
			bad = append(bad, refused{targetField(i), msgTargetOtherOwner()})
		}
		seen[n] = true
		out = append(out, n)
	}
	if len(bad) > 0 {
		return nil, bad
	}
	return out, nil
}

// wanted is a target to look at; id is the stored one's, 0 for a name that was entered.
type wanted struct {
	name string
	id   int64
}

func entered(names []string) []wanted {
	out := make([]wanted, len(names))
	for i, n := range names {
		out[i].name = n
	}
	return out
}

func stored(ts []target) []wanted {
	out := make([]wanted, len(ts))
	for i := range ts {
		out[i] = wanted{name: ts[i].name, id: ts[i].id}
	}
	return out
}

// found is what GitHub says of a target.
type found struct {
	id      int64
	name    string
	role    Role
	problem problem
	opens   Opens
	silent  error // GitHub's answer when it was none; the rest says nothing then
}

// inspect reads each wanted target and, with ask, whether the token can open issues there (ADR
// 0026 §2), which creates nothing. An error is GitHub's; one about a single target is that target's, and
// the others are read.
func (s *Service) inspect(ctx context.Context, tok secrets.Value, want []wanted, ask bool) ([]found, error) {
	out := make([]found, len(want))
	for i, w := range want {
		f, err := s.inspectOne(ctx, tok, w)
		if isRepository(err) {
			out[i] = found{id: w.id, name: w.name, silent: err}
			continue
		}
		if err != nil {
			return nil, err
		}
		if ask && f.problem == "" {
			if f.opens, err = s.Client.opens(ctx, tok, f.name); err != nil {
				return nil, err
			}
			if f.opens == OpensNo {
				f.problem = problemRefused
			}
		}
		out[i] = f
	}
	return out, nil
}

func (s *Service) inspectOne(ctx context.Context, tok secrets.Value, w wanted) (found, error) {
	f := found{id: w.id, name: w.name, role: RoleNone, opens: OpensUnknown}
	r, err := s.Client.repo(ctx, tok, w.name)
	switch {
	case isStatus(err, http.StatusNotFound):
		f.problem = problemNotFound
		return f, nil
	case isStatus(err, http.StatusForbidden):
		f.problem = problemForbidden
		return f, nil
	case isStatus(err, http.StatusMovedPermanently):
		f.problem = problemMoved
		return f, nil
	case err != nil:
		return found{}, err
	}
	f.role = r.Role
	switch {
	case w.id != 0 && w.id != r.ID:
		f.problem = problemReplaced
		return f, nil // its name and ID stay the stored target's
	case !strings.EqualFold(r.FullName, w.name):
		f.problem = problemMoved
	case r.Private:
		f.problem = problemPrivate
	case r.Archived:
		f.problem = problemArchived
	case !r.Issues:
		f.problem = problemIssuesOff
	}
	f.id = r.ID
	if f.problem != problemMoved {
		f.name = r.FullName
	}
	return f, nil
}

// unread is GitHub's first answer that was none.
func unread(ts []found) error {
	for i := range ts {
		if ts[i].silent != nil {
			return ts[i].silent
		}
	}
	return nil
}

// failed refuses the targets that failed; nil when none did.
func failed(ts []found) error {
	var bad refusal
	for i := range ts {
		if ts[i].problem != "" {
			bad = append(bad, refused{targetField(i), ts[i].problem.msg()})
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return bad
}
