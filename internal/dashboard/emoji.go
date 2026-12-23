package dashboard

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// The server's emoji for the text fields' picker: listed over REST when asked for, as the bot caches
// no emoji from the gateway (ADR 0022), and kept for a moment for every viewer. Apart from the
// emoji module, which may be Off.
const (
	// emojiFresh is how long a list answers without asking Discord again.
	emojiFresh = time.Minute
	// emojiRetry is how long after a failure Discord isn't asked again.
	emojiRetry = 30 * time.Second
	// emojiTimeout bounds one list.
	emojiTimeout = 5 * time.Second
)

// emojiREST lists the server's emoji (the client's Rest).
type emojiREST interface {
	GetEmojis(guildID snowflake.ID, opts ...rest.RequestOpt) ([]discord.Emoji, error)
}

// emojiList is the server's emoji as last listed.
type emojiList struct {
	rest  emojiREST
	guild snowflake.ID
	now   func() time.Time
	log   *slog.Logger
	// lock holds one value while a request reads or fetches: one fetch at a time.
	lock    chan struct{}
	list    []discord.Emoji
	at      time.Time // of list; zero: none yet
	retryAt time.Time
}

func newEmojiList(r emojiREST, guild snowflake.ID, now func() time.Time, log *slog.Logger) *emojiList {
	return &emojiList{rest: r, guild: guild, now: now, log: log, lock: make(chan struct{}, 1)}
}

// get is the list, at most emojiFresh old unless Discord fails, then the last one it gave; false
// without one.
func (e *emojiList) get(ctx context.Context) ([]discord.Emoji, bool, error) {
	select {
	case e.lock <- struct{}{}:
		defer func() { <-e.lock }()
	case <-ctx.Done():
		return nil, false, fmt.Errorf("wait for the emoji: %w", ctx.Err())
	}
	now := e.now()
	known := !e.at.IsZero()
	if known && now.Sub(e.at) < emojiFresh || now.Before(e.retryAt) {
		return e.list, known, nil
	}
	fctx, cancel := context.WithTimeout(ctx, emojiTimeout)
	defer cancel()
	list, err := e.rest.GetEmojis(e.guild, rest.WithCtx(fctx))
	switch {
	case err == nil:
		e.list, e.at = list, now
		return list, true, nil
	case ctx.Err() != nil: // the viewer left
		return nil, false, fmt.Errorf("list emoji: %w", err)
	}
	e.retryAt = now.Add(emojiRetry)
	e.log.WarnContext(ctx, "list emoji", slog.Any("err", err))
	return e.list, known, nil
}

// emoji answers GET /api/emoji: the server's emoji the bot can use, by name. Those are the available
// ones not limited to roles the bot lacks.
func (d *Dashboard) emoji(w http.ResponseWriter, r *http.Request) error {
	if err := webapi.Params(r); err != nil {
		return fmt.Errorf("emoji: %w", err)
	}
	list, ok, err := d.emojis.get(r.Context())
	if err != nil {
		return err
	}
	if !ok {
		return &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
	}
	var roles []snowflake.ID
	if self, known := d.self(); known {
		if m, cached := d.names.Member(d.store.guildID, self.ID); cached {
			roles = m.RoleIDs
		}
	}
	out := EmojiChoices{Emoji: make([]EmojiChoice, 0, len(list))}
	for _, e := range list {
		if e.Available && usable(e, roles) {
			out.Emoji = append(out.Emoji, EmojiChoice{ID: e.ID, Name: e.Name, Animated: e.Animated})
		}
	}
	slices.SortFunc(out.Emoji, func(x, y EmojiChoice) int {
		return cmp.Or(cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)), cmp.Compare(x.ID, y.ID))
	})
	return writeJSON(w, out)
}

// usable reports whether a member with roles may use e.
func usable(e discord.Emoji, roles []snowflake.ID) bool {
	return len(e.Roles) == 0 || slices.ContainsFunc(e.Roles, func(id snowflake.ID) bool { return slices.Contains(roles, id) })
}
