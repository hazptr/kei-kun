package starboard

import (
	"context"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

// The bot's quotes on the starboard (ADR 0042 §1): one is looked at like any message, but it is the quoted member's.
// A message and a quote of it are never both up.

// quoteContent is what is shown of m, a quote of original, or why nothing is.
func quoteContent(m *discord.Message, original snowflake.ID) (content, unshown) {
	c, why := partsOf(m)
	if why != "" {
		return content{}, why
	}
	c.original = original
	for i := range m.Attachments {
		if d := m.Attachments[i].Description; d != nil {
			c.alt = *d
			break
		}
	}
	return c, ""
}

// quoteShown is quoteContent of msg, one of the bot's own messages. original is what its row says it is a quote of; 0:
// Quotes is asked. One that is no quote isn't for the starboard.
func (m *Module) quoteShown(ctx context.Context, msg *discord.Message, original snowflake.ID) (content, unshown, error) {
	if original == 0 {
		var err error
		if original, err = m.quoteOf(ctx, msg.ID); err != nil {
			return content{}, "", err
		}
	}
	if original == 0 {
		return content{}, unshownKind, nil
	}
	c, why := quoteContent(msg, original)
	return c, why, nil
}

// credit makes msg, whose content is c, the quoted member's if it is a quote: their stars don't count and their name is
// shown. False when the original is gone.
func (m *Module) credit(ctx context.Context, msg *discord.Message, c *content) (bool, error) {
	if c.original == 0 {
		return true, nil
	}
	original, err := call(ctx, func(opt rest.RequestOpt) (*discord.Message, error) {
		return m.rest.GetMessage(msg.ChannelID, c.original, opt)
	})
	if isGone(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	msg.Author = original.Author
	return true, nil
}

// known reports whether message, or a quote of it, is on the starboard or was taken off it for good; in Shadow also
// whether either was recorded.
func (m *Module) known(ctx context.Context, message snowflake.ID) (bool, error) {
	if m.inShadow && m.recorded.has(message) {
		return true, nil
	}
	return m.db.taken(ctx, message)
}
