package emoji

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/emoji/internal/queries"
)

// suggestion is a waiting suggestion; of a new one, image and neither id nor hash.
type suggestion struct {
	id       int64
	user     snowflake.ID
	name     string
	animated bool
	image    []byte
	hash     []byte // the image's SHA-256
	at       time.Time
}

// stored is what became of a new suggestion.
type stored int

const (
	storedNew stored = iota + 1
	// storedReplaced: it took the place of the member's last one.
	storedReplaced
	// storedKnown: not stored, as the image waits already.
	storedKnown
	// storedFull: not stored, as maxSuggestions others wait.
	storedFull
)

// suggestionStore is the guild's suggestions.
type suggestionStore struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

// full reports whether a suggestion of user would be over maxSuggestions; add decides.
func (s suggestionStore) full(ctx context.Context, user snowflake.ID) (bool, error) {
	n, err := s.others(ctx, s.pool, user)
	return n >= maxSuggestions, err
}

// others is how many suggestions wait besides user's own.
func (s suggestionStore) others(ctx context.Context, q db.DBTX, user snowflake.ID) (int64, error) {
	n, err := queries.New().CountSuggestions(ctx, q, queries.CountSuggestionsParams{GuildID: db.ID64(s.guild), UserID: db.ID64(user)})
	if err != nil {
		return 0, fmt.Errorf("count emoji suggestions: %w", err)
	}
	return n, nil
}

// add stores n in place of its member's last one. An image that waits already, or is in a vote that isn't
// over, is storedKnown, but for the member's own waiting one under another name, which is a correction.
func (s suggestionStore) add(ctx context.Context, n *suggestion) (stored, error) {
	res := storedNew
	hash := sha256.Sum256(n.image)
	guild, user := db.ID64(s.guild), db.ID64(n.user)
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		qs := queries.New()
		if err := qs.LockSuggestions(ctx, tx, guild); err != nil {
			return fmt.Errorf("lock: %w", err)
		}
		same, err := qs.SuggestionWithImage(ctx, tx, queries.SuggestionWithImageParams{GuildID: guild, Sha256: hash[:]})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return fmt.Errorf("find the image: %w", err)
		case same.InVote || db.OrZero(same.UserID) != user || same.Name == n.name:
			res = storedKnown
			return nil
		}
		waiting, err := s.others(ctx, tx, n.user)
		if err != nil {
			return err
		}
		if waiting >= maxSuggestions {
			res = storedFull
			return nil
		}
		last, err := qs.DeleteOwnSuggestion(ctx, tx, queries.DeleteOwnSuggestionParams{GuildID: guild, UserID: user})
		if err != nil {
			return fmt.Errorf("delete the last one: %w", err)
		}
		if last > 0 {
			res = storedReplaced
		}
		if err := qs.InsertSuggestion(ctx, tx, queries.InsertSuggestionParams{
			GuildID: guild, UserID: user, Name: n.name, Animated: n.animated, Image: n.image, Sha256: hash[:], CreatedAt: n.at,
		}); err != nil {
			return fmt.Errorf("insert: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("add emoji suggestion: %w", err)
	}
	return res, nil
}

// list are the waiting suggestions, oldest first, without their images.
func (s suggestionStore) list(ctx context.Context) ([]suggestion, error) {
	var out []suggestion
	err := db.Read(ctx, s.pool, func(q db.DBTX) error {
		rows, err := queries.New().ListSuggestions(ctx, q, db.ID64(s.guild))
		out = make([]suggestion, len(rows))
		for i, r := range rows {
			out[i] = suggestion{id: r.ID, user: db.FromDB(db.OrZero(r.UserID)), name: r.Name, animated: r.Animated, hash: r.Sha256, at: r.CreatedAt}
		}
		return err //nolint:wrapcheck // wrapped below
	})
	if err != nil {
		return nil, fmt.Errorf("list emoji suggestions: %w", err)
	}
	return out, nil
}

// image is suggestion id's image, whose hash is hash; false without one.
func (s suggestionStore) image(ctx context.Context, id int64, hash []byte) ([]byte, bool, error) {
	b, err := queries.New().SuggestionImage(ctx, s.pool, queries.SuggestionImageParams{GuildID: db.ID64(s.guild), ID: id, Sha256: hash})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read emoji suggestion image: %w", err)
	}
	return b, true, nil
}

// decline deletes the waiting suggestion id and returns its name; false without one.
func (s suggestionStore) decline(ctx context.Context, id int64) (string, bool, error) {
	name, err := queries.New().DeclineSuggestion(ctx, s.pool, queries.DeclineSuggestionParams{GuildID: db.ID64(s.guild), ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("decline emoji suggestion: %w", err)
	}
	return name, true, nil
}

// declineAll deletes those of the suggestions ids that wait, and returns their IDs and names.
func (s suggestionStore) declineAll(ctx context.Context, ids []int64) (gone []int64, names []string, err error) {
	rows, err := queries.New().DeclineSuggestions(ctx, s.pool, queries.DeclineSuggestionsParams{GuildID: db.ID64(s.guild), Ids: ids})
	if err != nil {
		return nil, nil, fmt.Errorf("decline emoji suggestions: %w", err)
	}
	gone, names = make([]int64, len(rows)), make([]string, len(rows))
	for i, r := range rows {
		gone[i], names[i] = r.ID, r.Name
	}
	return gone, names, nil
}

// deleteOld deletes the waiting suggestions from before t and returns how many.
func (s suggestionStore) deleteOld(ctx context.Context, t time.Time) (int64, error) {
	n, err := queries.New().DeleteOldSuggestions(ctx, s.pool, queries.DeleteOldSuggestionsParams{GuildID: db.ID64(s.guild), CreatedAt: t})
	if err != nil {
		return 0, fmt.Errorf("delete old emoji suggestions: %w", err)
	}
	return n, nil
}

// DeleteMember deletes the emoji member suggested; of one in a vote that isn't over only whose it was, as the
// poll has it.
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID) error {
	qs := queries.New()
	// In this order: one put in a vote at the same moment is passed over by the first and found by the second.
	if err := qs.DeleteMemberSuggestions(ctx, q, db.ID64(member)); err != nil {
		return fmt.Errorf("delete a member's emoji suggestions: %w", err)
	}
	if err := qs.ForgetMember(ctx, q, db.ID64(member)); err != nil {
		return fmt.Errorf("forget a member's emoji suggestions in a vote: %w", err)
	}
	return nil
}

// vote is a vote on suggestions: a poll in channel.
type vote struct {
	id      int64
	channel snowflake.ID
	message snowflake.ID // 0 while it is being started
	started time.Time
	ends    time.Time
	final   bool // the votes are Discord's last word
	voteEnd
	candidates []candidate // in the order of the poll's answers
}

// voteEnd is what a vote does by itself once it is final.
type voteEnd struct {
	winners     int  // it adds this many of the first
	adding      bool // some of them may still have to be
	deletePoll  bool // then its poll is deleted
	pollDeleted bool // it is gone
}

// candidate is a suggestion in a vote.
type candidate struct {
	id       int64
	user     snowflake.ID // 0: their data was deleted
	name     string
	animated bool
	hash     []byte // the image's SHA-256
	votes    int    // of a final vote
	added    bool   // it is an emoji of the server now
	wins     bool   // the vote adds it by itself
	refusal  string // why the vote didn't add it by itself (refusalText)
}

// winner is a suggestion of a final vote, to add.
type winner struct {
	name  string
	added bool
	image []byte
}

var (
	// errVoteRuns is a vote started while another isn't over.
	errVoteRuns = errors.New("another vote isn't over")
	// errNotWaiting is a vote on a suggestion that doesn't wait.
	errNotWaiting = errors.New("a suggestion doesn't wait")
)

// sameNameError is a vote on two suggestions of one name, which the poll's answers wouldn't tell apart.
type sameNameError struct{ name string }

func (e *sameNameError) Error() string { return "two suggestions are named " + e.name }

// begin stores a vote on the waiting suggestions ids, whose poll comes next: errVoteRuns, errNotWaiting,
// a *sameNameError.
func (s suggestionStore) begin(ctx context.Context, channel snowflake.ID, ids []int64, now, ends time.Time, end voteEnd) (vote, error) {
	v := vote{channel: channel, started: now, ends: ends, voteEnd: end}
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		qs := queries.New()
		err := qs.LockSuggestions(ctx, tx, db.ID64(s.guild))
		if err != nil {
			return fmt.Errorf("lock: %w", err)
		}
		v.id, err = qs.InsertVote(ctx, tx, queries.InsertVoteParams{
			GuildID: db.ID64(s.guild), ChannelID: db.ID64(channel), StartedAt: now, EndsAt: ends,
			Winners: int32(end.winners), DeletePoll: end.deletePoll, //nolint:gosec // at most MaxCandidates
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return errVoteRuns
		}
		if err != nil {
			return fmt.Errorf("insert: %w", err)
		}
		n, err := qs.PutInVote(ctx, tx, queries.PutInVoteParams{GuildID: db.ID64(s.guild), VoteID: v.id, Ids: ids})
		if err != nil {
			return fmt.Errorf("put the suggestions in: %w", err)
		}
		if n != int64(len(ids)) {
			return errNotWaiting
		}
		if v.candidates, err = candidatesOf(ctx, tx, v.id); err != nil {
			return err
		}
		return distinct(v.candidates)
	})
	if err != nil {
		return vote{}, fmt.Errorf("begin emoji vote: %w", err)
	}
	return v, nil
}

// distinct is a *sameNameError when two of list have one name, in any case as in the server.
func distinct(list []candidate) error {
	seen := make(map[string]bool, len(list))
	for i := range list {
		key := strings.ToLower(list[i].name)
		if seen[key] {
			return &sameNameError{list[i].name}
		}
		seen[key] = true
	}
	return nil
}

func idsOf(list []candidate) []int64 {
	out := make([]int64, len(list))
	for i := range list {
		out[i] = list[i].id
	}
	return out
}

func candidatesOf(ctx context.Context, q db.DBTX, id int64) ([]candidate, error) {
	rows, err := queries.New().ListCandidates(ctx, q, id)
	if err != nil {
		return nil, fmt.Errorf("list the candidates: %w", err)
	}
	out := make([]candidate, len(rows))
	for i, r := range rows {
		out[i] = candidate{
			id: r.ID, user: db.FromDB(db.OrZero(r.UserID)), name: r.Name, animated: r.Animated, hash: r.Sha256, votes: int(r.Votes),
			added: r.Added, wins: r.Wins, refusal: r.Refusal,
		}
	}
	return out, nil
}

// unfinished is the vote that isn't over, by Discord's last word; false without one.
func (s suggestionStore) unfinished(ctx context.Context) (vote, bool, error) {
	r, err := queries.New().UnfinishedVote(ctx, s.pool, db.ID64(s.guild))
	return s.voteOf(ctx, &r, err)
}

// voteOf is the vote of the row r, which was read with err; false without one.
func (s suggestionStore) voteOf(ctx context.Context, r *queries.EmojiVote, err error) (vote, bool, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return vote{}, false, nil
	}
	if err != nil {
		return vote{}, false, fmt.Errorf("read an emoji vote: %w", err)
	}
	v := vote{
		id: r.ID, channel: db.FromDB(r.ChannelID), message: db.FromDB(db.OrZero(r.MessageID)), started: r.StartedAt, ends: r.EndsAt, final: r.Final,
		voteEnd: voteEnd{winners: int(r.Winners), adding: r.Adding, deletePoll: r.DeletePoll, pollDeleted: r.PollDeleted},
	}
	v.candidates, err = candidatesOf(ctx, s.pool, v.id)
	return v, err == nil, err
}

// vote is the vote id; false without one.
func (s suggestionStore) vote(ctx context.Context, id int64) (vote, bool, error) {
	r, err := queries.New().ReadVote(ctx, s.pool, id)
	return s.voteOf(ctx, &r, err)
}

// open are the IDs of the votes the job has something to do with.
func (s suggestionStore) open(ctx context.Context) ([]int64, error) {
	rows, err := queries.New().OpenVotes(ctx, s.pool, db.ID64(s.guild))
	if err != nil {
		return nil, fmt.Errorf("list the open emoji votes: %w", err)
	}
	return rows, nil
}

// endAdding stores that vote id adds no more by itself.
func (s suggestionStore) endAdding(ctx context.Context, id int64) error {
	if err := queries.New().EndAdding(ctx, s.pool, id); err != nil {
		return fmt.Errorf("end the adding of emoji vote %d: %w", id, err)
	}
	return nil
}

// setPollDeleted stores that the poll of vote id is gone.
func (s suggestionStore) setPollDeleted(ctx context.Context, id int64) error {
	if err := queries.New().SetPollDeleted(ctx, s.pool, id); err != nil {
		return fmt.Errorf("store that the poll of emoji vote %d is gone: %w", id, err)
	}
	return nil
}

// setRefusal stores why the vote didn't add the suggestions ids by itself, for those neither added nor refused.
func (s suggestionStore) setRefusal(ctx context.Context, code string, ids ...int64) error {
	if err := queries.New().SetRefusals(ctx, s.pool, queries.SetRefusalsParams{Refusal: code, Ids: ids}); err != nil {
		return fmt.Errorf("store why a vote didn't add an emoji: %w", err)
	}
	return nil
}

// last is the newest vote that is over; false without one.
func (s suggestionStore) last(ctx context.Context) (vote, bool, error) {
	r, err := queries.New().LastVote(ctx, s.pool, db.ID64(s.guild))
	return s.voteOf(ctx, &r, err)
}

// polled stores the poll of a vote being started.
func (s suggestionStore) polled(ctx context.Context, id int64, message snowflake.ID, ends time.Time) error {
	n, err := queries.New().SetVotePoll(ctx, s.pool, queries.SetVotePollParams{ID: id, MessageID: db.ID64(message), EndsAt: ends})
	if err == nil && n == 0 {
		err = pgx.ErrNoRows
	}
	if err != nil {
		return fmt.Errorf("store the poll of emoji vote %d: %w", id, err)
	}
	return nil
}

// end moves a vote's end to t when that is earlier.
func (s suggestionStore) end(ctx context.Context, id int64, t time.Time) error {
	if err := queries.New().EndVote(ctx, s.pool, queries.EndVoteParams{ID: id, EndsAt: t}); err != nil {
		return fmt.Errorf("end emoji vote %d: %w", id, err)
	}
	return nil
}

// finish stores Discord's last word on a vote, votes in the order of its candidates, and which of them it adds
// by itself; nothing when it is stored already.
func (s suggestionStore) finish(ctx context.Context, v *vote, votes []int32, t time.Time) error {
	list := slices.Clone(v.candidates)
	for i := range list {
		list[i].votes = int(votes[i])
	}
	wins, tied := ranked(list, v.winners)
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		qs := queries.New()
		n, err := qs.FinishVote(ctx, tx, queries.FinishVoteParams{ID: v.id, EndsAt: t})
		if err != nil || n == 0 {
			return err //nolint:wrapcheck // wrapped below
		}
		if err := qs.SetVotes(ctx, tx, queries.SetVotesParams{VoteID: v.id, Ids: idsOf(list), Votes: votes}); err != nil {
			return fmt.Errorf("the votes: %w", err)
		}
		if err := qs.SetWins(ctx, tx, idsOf(wins)); err != nil {
			return fmt.Errorf("the winners: %w", err)
		}
		return qs.SetRefusals(ctx, tx, queries.SetRefusalsParams{Refusal: refusalTied, Ids: idsOf(tied)})
	})
	if err != nil {
		return fmt.Errorf("finish emoji vote %d: %w", v.id, err)
	}
	return nil
}

// release deletes a vote that isn't over; its suggestions wait again, as if made at since when that is
// later. False when it is over or gone, which changes nothing.
func (s suggestionStore) release(ctx context.Context, id int64, since time.Time) (bool, error) {
	released := false
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		qs := queries.New()
		if err := qs.LockSuggestions(ctx, tx, db.ID64(s.guild)); err != nil {
			return fmt.Errorf("lock: %w", err)
		}
		_, err := qs.LockUnfinishedVote(ctx, tx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock the vote: %w", err)
		}
		if err := qs.DeleteNobodys(ctx, tx, id); err != nil {
			return fmt.Errorf("delete nobody's: %w", err)
		}
		if err := qs.TakeFromVote(ctx, tx, queries.TakeFromVoteParams{VoteID: id, Since: since}); err != nil {
			return fmt.Errorf("take the suggestions out: %w", err)
		}
		released = true
		return qs.DeleteVote(ctx, tx, id)
	})
	if err != nil {
		return false, fmt.Errorf("release emoji vote %d: %w", id, err)
	}
	return released, nil
}

// deleteOldVotes deletes the votes that ended before t, with their suggestions, and returns how many.
func (s suggestionStore) deleteOldVotes(ctx context.Context, t time.Time) (int64, error) {
	n, err := queries.New().DeleteOldVotes(ctx, s.pool, queries.DeleteOldVotesParams{GuildID: db.ID64(s.guild), EndsAt: t})
	if err != nil {
		return 0, fmt.Errorf("delete old emoji votes: %w", err)
	}
	return n, nil
}

// winner is suggestion id of a final vote; false without one.
func (s suggestionStore) winner(ctx context.Context, id int64) (winner, bool, error) {
	r, err := queries.New().WinnerImage(ctx, s.pool, queries.WinnerImageParams{GuildID: db.ID64(s.guild), ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return winner{}, false, nil
	}
	if err != nil {
		return winner{}, false, fmt.Errorf("read an emoji of a vote: %w", err)
	}
	return winner{name: r.Name, added: r.Added, image: r.Image}, true, nil
}

// setAdded marks suggestion id as an emoji of the server.
func (s suggestionStore) setAdded(ctx context.Context, id int64) error {
	if err := queries.New().SetAdded(ctx, s.pool, id); err != nil {
		return fmt.Errorf("mark an emoji of a vote as added: %w", err)
	}
	return nil
}

// voteImage is a vote's image as an emoji of the bot's application.
type voteImage struct {
	name  string       // unique among them
	emoji snowflake.ID // 0: its upload had no answer
	made  time.Time
}

// uploading stores that c's image goes up as name, for vote id.
func (s suggestionStore) uploading(ctx context.Context, id int64, c *candidate, name string, now time.Time) error {
	err := queries.New().InsertVoteImage(ctx, s.pool, queries.InsertVoteImageParams{
		GuildID: db.ID64(s.guild), Name: name, VoteID: id, SuggestionID: c.id, MadeAt: now,
	})
	if err != nil {
		return fmt.Errorf("store an image of emoji vote %d: %w", id, err)
	}
	return nil
}

// uploaded stores the emoji the image name became.
func (s suggestionStore) uploaded(ctx context.Context, name string, emoji snowflake.ID) error {
	err := queries.New().SetVoteImageEmoji(ctx, s.pool, queries.SetVoteImageEmojiParams{GuildID: db.ID64(s.guild), Name: name, EmojiID: db.ID64(emoji)})
	if err != nil {
		return fmt.Errorf("store the emoji %d of a vote: %w", emoji, err)
	}
	return nil
}

// imagesOf are the emoji of vote id's images.
func (s suggestionStore) imagesOf(ctx context.Context, id int64) (map[snowflake.ID]bool, error) {
	rows, err := queries.New().ListVoteImages(ctx, s.pool, id)
	if err != nil {
		return nil, fmt.Errorf("list the images of emoji vote %d: %w", id, err)
	}
	out := make(map[snowflake.ID]bool, len(rows))
	for _, r := range rows {
		out[db.FromDB(r)] = true
	}
	return out, nil
}

// unused are the images no vote has any more.
func (s suggestionStore) unused(ctx context.Context) ([]voteImage, error) {
	rows, err := queries.New().ListUnusedImages(ctx, s.pool, db.ID64(s.guild))
	if err != nil {
		return nil, fmt.Errorf("list the unused images of emoji votes: %w", err)
	}
	out := make([]voteImage, len(rows))
	for i, r := range rows {
		out[i] = voteImage{name: r.Name, emoji: db.FromDB(db.OrZero(r.EmojiID)), made: r.MadeAt}
	}
	return out, nil
}

// forgetImage deletes what is stored of the image name.
func (s suggestionStore) forgetImage(ctx context.Context, name string) error {
	if err := queries.New().DeleteVoteImage(ctx, s.pool, queries.DeleteVoteImageParams{GuildID: db.ID64(s.guild), Name: name}); err != nil {
		return fmt.Errorf("forget an image of an emoji vote: %w", err)
	}
	return nil
}
