package discordtest

import (
	"bytes"
	"encoding/base64"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

// GetApplicationEmojis records the fetch and returns the application's emoji, which Emojis and SetEmojis have
// under its ID.
func (r *Rest) GetApplicationEmojis(app snowflake.ID, opts ...rest.RequestOpt) ([]discord.Emoji, error) {
	if err := r.record(Call{Method: MethodGetApplicationEmojis}, opts); err != nil {
		return nil, err
	}
	return r.Emojis(app), nil
}

// CreateApplicationEmoji records the create and adds the emoji with a new ID, animated as its image is; a name in use is
// refused, as Discord does for an application's.
func (r *Rest) CreateApplicationEmoji(app snowflake.ID, ec discord.EmojiCreate, opts ...rest.RequestOpt) (*discord.Emoji, error) {
	if err := r.record(Call{Method: MethodCreateApplicationEmoji}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if slices.ContainsFunc(r.emojis[app], func(e discord.Emoji) bool { return e.Name == ec.Name }) {
		return nil, FormError(`{"name":{"_errors":[{"code":"APPLICATION_EMOJI_NAME_ALREADY_TAKEN","message":"This name is already taken"}]}}`)
	}
	r.nextID++
	e := discord.Emoji{ID: r.nextID, Name: ec.Name, Available: true, Animated: animated(&ec.Image), Creator: &discord.User{ID: SelfID}}
	if r.emojis == nil {
		r.emojis = map[snowflake.ID][]discord.Emoji{}
	}
	r.emojis[app] = append(r.emojis[app], e)
	return &e, nil
}

// animated reports whether an image is a GIF or a WebP with an animation (its ANIM chunk).
func animated(i *discord.Icon) bool {
	b, err := base64.StdEncoding.DecodeString(string(i.Data))
	return err == nil && (i.Type == discord.IconTypeGIF || i.Type == discord.IconTypeWEBP && bytes.Contains(b, []byte("ANIM")))
}

// DeleteApplicationEmoji records the delete and removes the emoji; one the fake doesn't hold answers 10014.
func (r *Rest) DeleteApplicationEmoji(app, emojiID snowflake.ID, opts ...rest.RequestOpt) error {
	if err := r.record(Call{Method: MethodDeleteApplicationEmoji}, opts); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	i := slices.IndexFunc(r.emojis[app], func(e discord.Emoji) bool { return e.ID == emojiID })
	if i < 0 {
		return errUnknownEmoji
	}
	r.emojis[app] = slices.Delete(slices.Clone(r.emojis[app]), i, i+1)
	return nil
}

// pollOf is the poll of a message created with p: its answers numbered from 1, their emoji with the names the
// fake holds, its end counted from the message ID's time.
func (r *Rest) pollOf(p *discord.PollCreate, id snowflake.ID) *discord.Poll {
	if p == nil {
		return nil
	}
	ends := id.Time().Add(time.Duration(p.Duration) * time.Hour)
	out := &discord.Poll{Question: p.Question, AllowMultiselect: p.AllowMultiselect, Expiry: &ends, Results: &discord.PollResults{}}
	names := map[snowflake.ID]string{}
	for _, list := range r.emojis {
		for _, e := range list {
			names[e.ID] = e.Name
		}
	}
	for i, a := range p.Answers {
		n := i + 1
		if a.Emoji != nil && a.Emoji.ID != nil {
			name := names[*a.Emoji.ID]
			a.Emoji = &discord.PartialEmoji{ID: a.Emoji.ID, Name: &name}
		}
		out.Answers = append(out.Answers, discord.PollAnswer{AnswerID: &n, PollMedia: a})
	}
	return out
}

// SetPollVotes sets the votes of a held message's poll, by answer in order, and whether they are final. An
// answer without votes isn't in the results, as on Discord.
func (r *Rest) SetPollVotes(messageID snowflake.ID, final bool, votes ...int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.msgs[messageID]
	p := *m.Poll
	p.Results = &discord.PollResults{IsFinalized: final}
	for i, n := range votes {
		if n > 0 {
			p.Results.AnswerCounts = append(p.Results.AnswerCounts, discord.PollAnswerCount{ID: i + 1, Count: n})
		}
	}
	m.Poll = &p
	r.msgs[messageID] = m
}

// ExpirePoll records the call and returns the message as the fake holds it, its votes not final unless
// SetPollVotes made them.
func (r *Rest) ExpirePoll(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error) {
	if err := r.record(Call{Method: MethodExpirePoll, ChannelID: channelID, MessageID: messageID}, opts); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.msgs[messageID]
	if !ok || m.ChannelID != channelID {
		return nil, ErrUnknownMessage
	}
	return &m, nil
}
