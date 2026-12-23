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

// SendDM sends userID a DM of embed (DMEmbed), mentioning nobody, through the bot's one DM rate
// limit, and returns what became of it: DMSent; DMSkipped, with nothing sent, when class has no
// token or DMs are cooling off after a 40003; DMFailed for any error, a ctx already done included
// (no token spent). A refusal that is the member's choice (closed DMs, no shared server) is
// logged at info, any other failure at warn; a 40003 starts the cool-off for every class.
// Nothing is retried. Record the result on the case (SetDM).
func (s *Service) SendDM(ctx context.Context, userID snowflake.ID, class DMClass, embed discord.Embed) DM {
	dm, _ := s.TryDM(ctx, userID, class, embed, "")
	return dm
}

// TryDM is SendDM for a caller that tries again: refused, with DMFailed, is the member's choice, so
// another try fails too. nonce, at most 25 characters, names the message: for some minutes Discord takes
// it only once, so a try after a lost answer doesn't send it twice; "" none.
func (s *Service) TryDM(ctx context.Context, userID snowflake.ID, class DMClass, embed discord.Embed, nonce string) (dm DM, refused bool) {
	if err := ctx.Err(); err != nil {
		s.log.WarnContext(ctx, "DM failed", slog.Uint64("user", uint64(userID)), slog.Any("err", err))
		return DMFailed, false
	}
	if reason := s.dmLimit.take(class); reason != "" {
		s.log.DebugContext(ctx, "DM skipped", slog.Uint64("user", uint64(userID)), slog.String("class", class.String()),
			slog.String("reason", reason))
		return DMSkipped, false
	}
	mc := discord.NewMessageCreate().WithEmbeds(embed).WithAllowedMentions(&discord.AllowedMentions{})
	mc.Nonce, mc.EnforceNonce = nonce, nonce != ""
	ch, err := s.dms.CreateDMChannel(userID, rest.WithCtx(ctx))
	if err == nil {
		_, err = s.dms.CreateMessage(ch.ID(), mc, rest.WithCtx(ctx))
	}
	if err == nil {
		return DMSent, false
	}
	level := slog.LevelWarn
	var re *rest.Error
	if errors.As(err, &re) {
		switch re.Code {
		case rest.JSONErrorCodeCannotSendMessagesToThisUser, rest.JSONErrorCodeCannotSendMessagesToThisUserDueToHavingNoMutualGuilds:
			level, refused = slog.LevelInfo, true
		case rest.JSONErrorCodeOpeningDirectMessagesTooFast:
			s.dmLimit.coolOff()
			s.log.WarnContext(ctx, "DMs paused", slog.Duration("for", dmCoolOff))
		default:
		}
	}
	s.log.Log(ctx, level, "DM failed", slog.Uint64("user", uint64(userID)), slog.Any("err", err))
	return DMFailed, refused
}
