package discordtest

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

// reactionKey is one kind of reaction to a message.
type reactionKey struct {
	message snowflake.ID
	emoji   string
	typ     discord.MessageReactionType
}

// SetReactions makes users those who reacted to the message id with emoji, in the way typ: a Unicode
// one, or a server's as name:id. GetMessage counts them, GetReactions lists them.
func (r *Rest) SetReactions(id snowflake.ID, emoji string, typ discord.MessageReactionType, users ...discord.User) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.reacted == nil {
		r.reacted = map[reactionKey][]discord.User{}
	}
	users = slices.Clone(users)
	slices.SortFunc(users, func(a, b discord.User) int { return compareIDs(a.ID, b.ID) })
	r.reacted[reactionKey{message: id, emoji: emoji, typ: typ}] = users
}

// addReactions puts the reactions held of m on it. The caller holds mu.
func (r *Rest) addReactions(m *discord.Message) {
	m.Reactions = slices.Clone(m.Reactions)
	for k, users := range r.reacted {
		if k.message != m.ID || len(users) == 0 {
			continue
		}
		emoji := emojiOf(k.emoji)
		i := slices.IndexFunc(m.Reactions, func(x discord.MessageReaction) bool { return x.Emoji.ID == emoji.ID && x.Emoji.Name == emoji.Name })
		if i < 0 {
			i = len(m.Reactions)
			m.Reactions = append(m.Reactions, discord.MessageReaction{Emoji: emoji})
		}
		x := &m.Reactions[i]
		x.Count += len(users)
		if k.typ == discord.MessageReactionTypeBurst {
			x.CountDetails.Burst += len(users)
		} else {
			x.CountDetails.Normal += len(users)
		}
	}
}

// emojiOf is the emoji s names, as SetReactions takes it.
func emojiOf(s string) discord.Emoji {
	name, id, _ := strings.Cut(s, ":")
	n, err := snowflake.Parse(id)
	if err != nil {
		return discord.Emoji{Name: s}
	}
	return discord.Emoji{Name: name, ID: n}
}

// GetReactions records the read and returns those who reacted (SetReactions), lowest ID first, after after,
// at most limit. Like Discord it takes the emoji only as a URL holds it.
func (r *Rest) GetReactions(channelID, messageID snowflake.ID, emoji string, typ discord.MessageReactionType, after, limit int,
	opts ...rest.RequestOpt,
) ([]discord.User, error) {
	if err := r.record(Call{Method: MethodGetReactions, ChannelID: channelID, MessageID: messageID}, opts); err != nil {
		return nil, err
	}
	name, err := url.PathUnescape(emoji)
	if err != nil || name == emoji && emojiOf(name).ID == 0 {
		return nil, restError(http.StatusBadRequest, rest.JSONErrorCodeUnknownEmoji)
	}
	if limit < 1 || limit > 100 {
		return nil, fmt.Errorf("limit %d", limit)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if m, ok := r.msgs[messageID]; !ok || m.ChannelID != channelID {
		return nil, ErrUnknownMessage
	}
	var out []discord.User
	for _, u := range r.reacted[reactionKey{message: messageID, emoji: name, typ: typ}] {
		if int(u.ID) > after && len(out) < limit { //nolint:gosec // a snowflake fits
			out = append(out, u)
		}
	}
	return out, nil
}
