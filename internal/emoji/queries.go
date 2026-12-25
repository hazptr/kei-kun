package emoji

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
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

// add stores n in place of its member's last one. An image that waits already is storedKnown, but for
// the member's own under another name, which is a correction.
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
		case same.UserID != user || same.Name == n.name:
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
			out[i] = suggestion{id: r.ID, user: db.FromDB(r.UserID), name: r.Name, animated: r.Animated, hash: r.Sha256, at: r.CreatedAt}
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

// decline deletes suggestion id and returns its name; false without one.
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

// deleteOld deletes the suggestions from before t and returns how many.
func (s suggestionStore) deleteOld(ctx context.Context, t time.Time) (int64, error) {
	n, err := queries.New().DeleteOldSuggestions(ctx, s.pool, queries.DeleteOldSuggestionsParams{GuildID: db.ID64(s.guild), CreatedAt: t})
	if err != nil {
		return 0, fmt.Errorf("delete old emoji suggestions: %w", err)
	}
	return n, nil
}

// DeleteMember deletes the emoji member suggested.
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID) error {
	if err := queries.New().DeleteMemberSuggestions(ctx, q, db.ID64(member)); err != nil {
		return fmt.Errorf("delete a member's emoji suggestions: %w", err)
	}
	return nil
}
