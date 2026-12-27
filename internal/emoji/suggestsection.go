package emoji

import (
	"cmp"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The Emoji section's Vote tab (ADR 0022 §13, §14): the members' suggestions and the votes on them, under
// emoji.add.

// getSuggestions answers GET /suggestions. The votes first: a look at a poll can send suggestions back to wait.
func (m *Module) getSuggestions(r *http.Request) (Suggestions, error) {
	ctx := r.Context()
	now, problem, running, err := m.currentVote(ctx)
	if err != nil {
		return Suggestions{}, err
	}
	last, over, err := m.suggestions.last(ctx)
	if err != nil {
		return Suggestions{}, err
	}
	list, err := m.suggestions.list(ctx)
	if err != nil {
		return Suggestions{}, err
	}
	out := Suggestions{Items: make([]Suggestion, len(list)), Open: m.votes()}
	ids := make([]snowflake.ID, 0, len(list)+2*MaxCandidates)
	for i := range list {
		s := &list[i]
		ids = append(ids, s.user)
		out.Items[i] = Suggestion{ID: s.id, Name: s.name, Animated: s.animated, Hash: hex.EncodeToString(s.hash), UserID: s.user, At: s.at}
	}
	p := m.locales.ForRequest(r)
	if running {
		out.Vote = m.wireVote(&now, p)
		if problem.ID != "" {
			out.Vote.Problem = p.Text(problem)
		}
	}
	if over {
		out.Last = m.wireVote(&last, p)
	}
	for _, list := range [][]candidate{now.candidates, last.candidates} {
		for i := range list {
			if list[i].user != 0 {
				ids = append(ids, list[i].user)
			}
		}
	}
	out.People = m.people.Resolve(ctx, ids, nil)
	return out, nil
}

// wireVote is v for the wire, its texts by p.
func (m *Module) wireVote(v *vote, p *i18n.Printer) *Vote {
	out := &Vote{
		ID: v.id, State: VoteRunning, EndsAt: v.ends, Winners: v.winners, Adding: v.adding,
		DeletePoll: v.deletePoll, PollDeleted: v.pollDeleted, Candidates: make([]VoteCandidate, len(v.candidates)),
	}
	switch {
	case v.final:
		out.State = VoteOver
	case v.message == 0:
		out.State = VoteStarting
	case !m.now().Before(v.ends):
		out.State = VoteCounting
	}
	if v.message != 0 && !v.pollDeleted {
		out.URL = discord.MessageURL(m.guild, v.channel, v.message)
	}
	for i := range v.candidates {
		c := &v.candidates[i]
		out.Candidates[i] = VoteCandidate{
			ID: c.id, Name: c.name, Animated: c.animated, Hash: hex.EncodeToString(c.hash), UserID: c.user, Votes: c.votes,
			Added: c.added,
		}
		if c.refusal != "" {
			out.Candidates[i].Reason = p.Text(refusalText(c.refusal))
		}
	}
	if v.final {
		slices.SortStableFunc(out.Candidates, func(a, b VoteCandidate) int { return cmp.Compare(b.Votes, a.Votes) })
	}
	return out
}

// someOf reports whether ids are 1 to limit, none twice.
func someOf(ids []int64, limit int) bool {
	return len(ids) > 0 && len(ids) <= limit && len(slices.Compact(slices.Sorted(slices.Values(ids)))) == len(ids)
}

// voteDays reports whether staff may pick a vote of n days.
func voteDays(n int) bool { return n == 1 || n == DefaultVoteDays || n == 7 }

// postVote answers POST /votes: 200 with the vote; 409 refused, 503 busy or discord_unavailable.
func (m *Module) postVote(r *http.Request, req StartVote) (Vote, error) {
	if !someOf(req.IDs, MaxCandidates) || !voteDays(req.Days) || req.Winners < 0 || req.Winners > len(req.IDs) {
		return Vote{}, webapi.BadRequest()
	}
	v, ref, err := m.startVote(r.Context(), req.IDs, time.Duration(req.Days)*24*time.Hour,
		voteEnd{winners: req.Winners, deletePoll: req.DeletePoll})
	if err != nil {
		return Vote{}, err
	}
	if ref.Kind != 0 {
		return Vote{}, refusalError(ref)
	}
	names := make([]string, len(v.candidates))
	for i := range v.candidates {
		names[i] = v.candidates[i].name
	}
	p := m.locales.ForServer()
	webapi.SetAuditSummary(r, p.Text(msgAuditVoteStart(strings.Join(names, p.Text(msgListSep())))))
	return *m.wireVote(&v, m.locales.ForRequest(r)), nil
}

// postStop answers POST /votes/{id}/stop: 200, also for a vote that had ended; 404 once its poll is gone, 503 busy
// or discord_unavailable.
func (m *Module) postStop(r *http.Request, _ struct{}) (VoteStopped, error) {
	id, err := webapi.PathNumber(r, "id")
	if err != nil {
		return VoteStopped{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	ref, err := m.stopVote(r.Context(), id)
	if err != nil {
		return VoteStopped{}, err
	}
	if ref.Kind != 0 {
		return VoteStopped{}, manageError(ref)
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(msgAuditVoteStop()))
	return VoteStopped{ID: id}, nil
}

// postWinner answers POST /suggestions/{id}/add: 200 with the emoji; 404 unless the suggestion is in a vote that
// is over, else an add's refusals.
func (m *Module) postWinner(r *http.Request, req AddWinner) (Added, error) {
	id, err := webapi.PathNumber(r, "id")
	if err != nil {
		return Added{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	res, ref, err := m.addWinner(r.Context(), viewerActor(r), id, strings.TrimSpace(req.Name))
	switch {
	case err != nil:
		return Added{}, err
	case ref.Kind == NotFound:
		return Added{}, webapi.NotFound()
	case ref.Kind != 0:
		return Added{}, refusalError(ref)
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(msgAuditAdd(res.Emoji.Name, msgSourceVote())))
	return Added{Emoji: wireEmoji(res.Emoji)}, nil
}

// getSuggestionImage answers GET /suggestions/{id}/image/{hash}.
func (m *Module) getSuggestionImage(w http.ResponseWriter, r *http.Request) error {
	id, err := webapi.PathNumber(r, "id")
	if err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	hash, err := hex.DecodeString(r.PathValue("hash"))
	if err != nil {
		return webapi.NotFound()
	}
	b, ok, err := m.suggestions.image(r.Context(), id, hash)
	if err != nil {
		return err
	}
	sn, known := Sniff(b)
	if !ok || !known {
		return webapi.NotFound()
	}
	return writeImage(w, b, sn.Format)
}

// declineSuggestion answers DELETE /suggestions/{id}; 404 once it is decided on, deleted, or replaced by
// its member, whose new one has another ID.
func (m *Module) declineSuggestion(r *http.Request) (Declined, error) {
	id, err := webapi.PathNumber(r, "id")
	if err != nil {
		return Declined{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	name, ok, err := m.suggestions.decline(r.Context(), id)
	if err != nil {
		return Declined{}, err
	}
	if !ok {
		return Declined{}, webapi.NotFound()
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(msgAuditDecline(name)))
	return Declined{ID: id}, nil
}

// declineSuggestions answers POST /suggestions/decline: 200 with those declined, also when all were gone.
func (m *Module) declineSuggestions(r *http.Request, req DeclineSuggestions) (DeclinedMany, error) {
	if !someOf(req.IDs, MaxDecline) {
		return DeclinedMany{}, webapi.BadRequest()
	}
	gone, names, err := m.suggestions.declineAll(r.Context(), req.IDs)
	if err != nil {
		return DeclinedMany{}, err
	}
	if len(gone) > 0 {
		p := m.locales.ForServer()
		webapi.SetAuditSummary(r, p.Text(msgAuditDeclineMany(len(gone), strings.Join(names, p.Text(msgListSep())))))
	}
	return DeclinedMany{IDs: gone}, nil
}
