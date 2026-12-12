package cases

import (
	"context"
	"errors"
	"log/slog"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// dmSender sends a member a DM (the client's Rest).
type dmSender interface {
	CreateDMChannel(userID snowflake.ID, opts ...rest.RequestOpt) (*discord.DMChannel, error)
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
}

// Embed limits Discord sets.
const (
	maxTitle       = 256
	maxDescription = 4096
	maxFooter      = 2048
)

// DMContent is a DM to a member about a moderation action. cases knows no feature's
// vocabulary: the caller renders Body, Fields and Footer.
type DMContent struct {
	Action string               // the case action: title and colour
	Server string               // the guild's name, raw; DMEmbed escapes it
	Body   string               // Markdown, escaped by the caller
	Fields []discord.EmbedField // the caller's, rendered
	Footer string               // the caller's, rendered; "" for none
	Case   int                  // case number; 0 before the case exists
}

// DMEmbed builds the DM: title "<action> · <server>", Body as the description, Fields, then a
// footer of "Case <n>" (when Case is set) and Footer joined by " · ". It reads nothing but its
// arguments.
func DMEmbed(d DMContent) discord.Embed {
	e := discord.NewEmbed().
		WithTitle(discordfmt.Truncate(msgDMTitle(d.Action, discordfmt.Escape(d.Server)), maxTitle)).
		WithColor(actionColor(d.Action)).
		WithDescription(discordfmt.Truncate(d.Body, maxDescription))
	for _, f := range d.Fields {
		e = e.AddField(f.Name, f.Value, f.Inline != nil && *f.Inline)
	}
	if footer := msgDMFooter(d.Case, d.Footer); footer != "" {
		e = e.WithFooter(discordfmt.Truncate(footer, maxFooter), "")
	}
	return e
}

// SendDM sends userID a DM of embed (DMEmbed), mentioning nobody, and returns what became of it: DMSent, or
// DMFailed for any error. A refusal that is the member's choice (closed DMs, no shared server)
// is logged at info, any other failure at warn. Record the result on the case (SetDM).
func (s *Service) SendDM(ctx context.Context, userID snowflake.ID, embed discord.Embed) DM {
	mc := discord.NewMessageCreate().WithEmbeds(embed).WithAllowedMentions(&discord.AllowedMentions{})
	ch, err := s.dms.CreateDMChannel(userID, rest.WithCtx(ctx))
	if err == nil {
		_, err = s.dms.CreateMessage(ch.ID(), mc, rest.WithCtx(ctx))
	}
	if err == nil {
		return DMSent
	}
	level := slog.LevelWarn
	var re *rest.Error
	if errors.As(err, &re) && (re.Code == rest.JSONErrorCodeCannotSendMessagesToThisUser ||
		re.Code == rest.JSONErrorCodeCannotSendMessagesToThisUserDueToHavingNoMutualGuilds) {
		level = slog.LevelInfo
	}
	s.log.Log(ctx, level, "DM failed", slog.Uint64("user", uint64(userID)), slog.Any("err", err))
	return DMFailed
}
