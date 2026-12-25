// Package answer answers an interaction with a message only its user sees. A text answer pings nobody.
package answer

import (
	"fmt"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
)

// Create is an event's CreateMessage.
type Create = func(mc discord.MessageCreate, opts ...rest.RequestOpt) error

// Update is an event's UpdateInteractionResponse, which edits a deferred answer.
type Update = func(mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error)

// Private is text as a message only the interaction's user sees.
func Private(text string) discord.MessageCreate {
	return discord.MessageCreate{Content: text, Flags: discord.MessageFlagEphemeral, AllowedMentions: &discord.AllowedMentions{}}
}

// Edited is text as an edit of an answer; what else the message has stays.
func Edited(text string) discord.MessageUpdate {
	return discord.MessageUpdate{Content: &text, AllowedMentions: &discord.AllowedMentions{}}
}

// Text answers with Private text; what names a failure: "answer /tag".
func Text(create Create, text, what string) error { return Send(create, Private(text), what) }

// Send answers with mc.
func Send(create Create, mc discord.MessageCreate, what string) error {
	if err := create(mc); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// Edit makes a deferred answer mu.
func Edit(update Update, mu discord.MessageUpdate, what string, opts ...rest.RequestOpt) error {
	if _, err := update(mu, opts...); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}
