package filing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/webapi"
)

const (
	// fieldChannel is the field a refused channel stands at.
	fieldChannel = "channel"
	// maxOnce bounds the ID of a press, maxNonce a message's nonce: Discord's limit.
	maxOnce  = 64
	maxNonce = 25
	// postTimeout bounds posting the button.
	postTimeout = 10 * time.Second
)

// startMessage is the public message whose button opens filing.
func (s *Service) startMessage() discord.MessageCreate {
	return discord.MessageCreate{
		Components:      buttonRows(discord.NewPrimaryButton(s.Locales.ForServer().Text(msgButtonStart()), idPrefix+pathStart)),
		AllowedMentions: &discord.AllowedMentions{},
	}
}

// postButton posts it in a channel the viewer sees.
func (s *Service) postButton(r *http.Request, in NewButton) (Button, error) {
	if in.Once == "" || len(in.Once) > maxOnce {
		return Button{}, badRequest(core.Msg{})
	}
	if s.inShadow {
		return Button{}, refusedAction(msgShadow())
	}
	v := webapi.ViewerOf(r)
	ch, ok := s.Caches.Channel(in.Channel)
	if !ok || ch.GuildID() != s.GuildID || !pickers.Sees(s.Caches, s.GuildID, v)(ch) ||
		(ch.Type() != discord.ChannelTypeGuildText && ch.Type() != discord.ChannelTypeGuildNews) {
		return Button{}, s.viewerError(r, refuse(fieldChannel, msgChannelMissing()))
	}
	mc := s.startMessage()
	h := sha256.Sum256([]byte(v.UserID.String() + " " + in.Once))
	mc.Nonce, mc.EnforceNonce = hex.EncodeToString(h[:])[:maxNonce], true
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), postTimeout)
	defer cancel()
	m, err := s.REST.CreateMessage(ch.ID(), mc, rest.WithCtx(ctx))
	if discorderr.MissingPermissions(err) {
		return Button{}, s.viewerError(r, refuse(fieldChannel, msgChannelRefused()))
	}
	if err != nil {
		s.Log.WarnContext(ctx, "post filing button", slog.Any("err", err))
		return Button{}, &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
	}
	s.audit(r, msgAuditButton("#"+ch.Name()))
	return Button{URL: fmt.Sprintf("https://discord.com/channels/%d/%d/%d", s.GuildID, ch.ID(), m.ID)}, nil
}
