package quotes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/answer"
	"github.com/hazptr/kei-kun/internal/card"
	"github.com/hazptr/kei-kun/internal/cardlook"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/msgtext"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/reply"
)

const (
	// makeTimeout bounds a quote from the public answer on: the pictures, waiting for a drawer, drawing and
	// the upload.
	makeTimeout = 20 * time.Second
	// claimFor is how long a claim stands without its quote: longer than one can take, so that the job never
	// gives up on one that is being made.
	claimFor = time.Minute
	// giveUpTimeout bounds what follows a failed quote.
	giveUpTimeout = 5 * time.Second
	// maxAlt is Discord's limit on an attachment's description, in characters.
	maxAlt = 1024
)

// errCalledOff is a quote whose message was deleted, or whose author refused quotes, while it was made.
var errCalledOff = errors.New("quote called off")

// quote answers Quote. What stands against it is found before the public answer, which can't be made
// private later: in memory, then with one statement that claims the message.
func (m *Module) quote(data discord.MessageCommandInteractionData, e *handler.CommandEvent) error {
	p, server := m.locales.ForInteraction(e.ApplicationCommandInteraction), m.locales.ForServer()
	msg := data.TargetMessage()
	refuse := func(text core.Msg) error { return answer.Text(e.CreateMessage, p.Text(text), "answer "+CmdQuote) }

	author, refusal := m.admit(e.ApplicationCommandInteraction, &msg)
	if refusal.ID != "" {
		return refuse(refusal)
	}
	text := m.textOf(server, &msg)
	if err := m.draw.Drawable(text); err != nil {
		return refuse(refusalOf(err))
	}
	release, until := m.limits.take(e.ApplicationCommandInteraction)
	if release == nil {
		return refuse(msgCooldown(discordfmt.Relative(until)))
	}
	o := original{message: msg.ID, channel: msg.ChannelID, author: author.User.ID, by: e.User().ID}
	id, no, err := m.claim(e, p, o)
	if err != nil {
		release()
		return err
	}
	if no != nil {
		return answer.Send(e.CreateMessage, *no, "answer "+CmdQuote)
	}
	quote, err := m.post(e, server, id, o, author, text)
	if err != nil {
		refusal = refusalOf(err)
		if refusal.ID == "" { // a refusal keeps the cooldown: it took a drawing
			release()
			refusal = msgFailed()
			m.log.WarnContext(e.Ctx, "message not quoted", slog.Int64("quote", id), slog.Any("err", err))
		}
		m.takeBack(e, p, id, quote, refusal)
		return nil // told, or nothing can be: an error would be answered in the channel
	}
	m.log.InfoContext(e.Ctx, "message quoted", slog.Uint64("channel", uint64(o.channel)), slog.Uint64("message", uint64(o.message)),
		slog.Uint64("quote", uint64(quote)))
	return nil
}

// admit is msg's author when it may be quoted where i was used, or why it may not.
func (m *Module) admit(i discord.Interaction, msg *discord.Message) (discord.Member, core.Msg) {
	if !reply.MemberText(msg) {
		return discord.Member{}, msgCantQuote()
	}
	// Someone who left couldn't remove it.
	author, ok := m.caches.Member(m.guild, msg.Author.ID)
	if !ok {
		return discord.Member{}, msgCantQuote()
	}
	// The quote goes where the command was used, so the message has to be from there.
	if ch := i.Channel(); ch.MessageChannel == nil || ch.ID() != msg.ChannelID || m.exempt(ch) || !posthere.MayPost(i, needed) {
		return discord.Member{}, msgNotHere()
	}
	return author, core.Msg{}
}

// exempt reports whether nothing is quoted in ch: it is in the setting, or a thread of one that is.
func (m *Module) exempt(ch discord.InteractionChannel) bool {
	list := m.settings.Current().Exempt
	if slices.Contains(list, ch.ID()) {
		return true
	}
	thread, ok := ch.MessageChannel.(discord.GuildThread)
	return ok && thread.ParentID() != nil && slices.Contains(list, *thread.ParentID())
}

// refusalOf is why a message can't be quoted, by err; none for a failure.
func refusalOf(err error) core.Msg {
	switch {
	case errors.Is(err, errCalledOff):
		return msgCantQuote()
	case errors.Is(err, card.ErrNoText):
		return msgNoText()
	case errors.Is(err, card.ErrNoFont):
		return msgNoFont()
	}
	return core.Msg{}
}

// claim starts o's quote, or gives the answer why there can't be one. That the author refused isn't said:
// it reads as any other message that can't be quoted.
func (m *Module) claim(e *handler.CommandEvent, p *i18n.Printer, o original) (int64, *discord.MessageCreate, error) {
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	id, ok, err := m.db.claim(ctx, o, m.now().Add(claimFor))
	if err != nil || ok {
		return id, nil, err
	}
	if o.author != o.by {
		var refuses bool
		refuses, err = m.db.refuses(ctx, o.author)
		if err != nil {
			return 0, nil, err
		}
		if refuses {
			no := answer.Private(p.Text(msgCantQuote()))
			return 0, &no, nil
		}
	}
	quote, err := m.db.posted(ctx, o.message)
	if err != nil {
		return 0, nil, err
	}
	no := answer.Private(p.Text(msgAlready()))
	if quote != 0 {
		no.Components = []discord.LayoutComponent{discord.NewActionRow(discord.NewLinkButton(p.Text(msgButtonShow()), m.linkTo(o.channel, quote)))}
	}
	return 0, &no, nil
}

// linkTo is the link of a message.
func (m *Module) linkTo(channel, message snowflake.ID) string {
	return discordfmt.ChannelURL(m.guild, channel) + "/" + message.String()
}

// post answers in the channel and puts the quote id of o in that answer. The answer's ID is stored before
// there is a picture in it, so whatever stops the bot from here on, the job finds the quote and deletes it
// until confirm says it stays. It returns the answer's ID as far as it is known, after an error too.
func (m *Module) post(e *handler.CommandEvent, p *i18n.Printer, id int64, o original, author discord.Member, text msgtext.Text) (snowflake.ID, error) {
	ctx, cancel := context.WithTimeout(e.Ctx, makeTimeout)
	defer cancel()
	if err := e.DeferCreateMessage(false, rest.WithCtx(ctx)); err != nil {
		return 0, fmt.Errorf("defer: %w", err)
	}
	sent, err := e.GetInteractionResponse(rest.WithCtx(ctx))
	if err != nil {
		return 0, fmt.Errorf("read the answer: %w", err)
	}
	quote := sent.ID
	err = m.stands(ctx, func(ctx context.Context) (bool, error) { return m.db.attach(ctx, id, quote) })
	if err != nil {
		return quote, err
	}
	// A deletion from here on finds the row; one before it doesn't, but then the message is gone.
	if _, err = m.rest.GetMessage(o.channel, o.message, rest.WithCtx(ctx)); err != nil {
		if isGone(err) {
			return quote, errCalledOff
		}
		return quote, fmt.Errorf("read the original: %w", err)
	}
	file, err := m.picture(ctx, p, author, text)
	if err != nil {
		return quote, err
	}
	if _, err := e.UpdateInteractionResponse(discord.MessageUpdate{
		Files: []*discord.File{file}, Components: &[]discord.LayoutComponent{m.buttons(p, o)}, AllowedMentions: &discord.AllowedMentions{},
	}, rest.WithCtx(ctx)); err != nil {
		if isGone(err) { // the job was faster: the quote was called off
			return quote, errCalledOff
		}
		return quote, fmt.Errorf("post the quote: %w", err)
	}
	return quote, m.stands(ctx, func(ctx context.Context) (bool, error) { return m.db.confirm(ctx, id) })
}

// stands runs a step of a quote's row, errCalledOff when the row was called off.
func (*Module) stands(ctx context.Context, step func(ctx context.Context) (bool, error)) error {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	ok, err := step(ctx)
	if err == nil && !ok {
		return errCalledOff
	}
	return err
}

// buttons are a quote's: its original, and Remove, which holds what a press needs, since the row is kept
// for a year only.
func (m *Module) buttons(p *i18n.Printer, o original) discord.ActionRowComponent {
	return discord.NewActionRow(
		discord.NewLinkButton(p.Text(msgButtonOriginal()), m.linkTo(o.channel, o.message)),
		discord.NewSecondaryButton(p.Text(msgButtonRemove()), "/"+Name+"/remove/"+o.message.String()+"/"+o.author.String()+"/"+o.by.String()),
	)
}

// picture draws text as author's, in the look of the server's cards.
func (m *Module) picture(ctx context.Context, p *i18n.Printer, author discord.Member, text msgtext.Text) (*discord.File, error) {
	who := people.FromMember(m.guild, author)
	q := &card.Quote{
		Person: card.Person{Name: who.Name, Username: author.User.Username, Seed: uint64(who.ID)}, Text: text,
		Emoji: map[snowflake.ID]*image.RGBA{},
	}
	emoji := text.Emoji()
	paths := make([]string, len(emoji))
	for i, id := range emoji {
		paths[i] = "emojis/" + id.String()
	}
	var wg sync.WaitGroup
	wg.Go(func() { q.Avatar = m.pictures.Get(ctx, []string{who.Avatar}, card.QuoteAvatarPx)[0] })
	for i, img := range m.pictures.Get(ctx, paths, card.EmojiPx) {
		if img != nil {
			q.Emoji[emoji[i]] = img
		}
	}
	wg.Wait() // ends by itself, soon after ctx at the latest
	b, err := cardlook.Draw(ctx, m.look.Look, func(l cardlook.Look) ([]byte, error) {
		return m.draw.Quote(ctx, l.Theme(m.look.Image), q)
	})
	if err != nil {
		return nil, fmt.Errorf("draw the quote: %w", err)
	}
	alt := p.Text(msgAlt(who.Name, text.Describe(p.Text(msgSpoiler()))))
	return discord.NewFile("quote.png", discordfmt.Truncate(alt, maxAlt), bytes.NewReader(b)), nil
}

// takeBack takes back the quote id: the job deletes what is in the channel, even if this stops here. Then it
// deletes the public answer itself and says why in private, which works only once that answer is gone: until
// then Discord puts what is said next in its place, for all to see.
func (m *Module) takeBack(e *handler.CommandEvent, p *i18n.Printer, id int64, quote snowflake.ID, why core.Msg) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.Ctx), giveUpTimeout) // e's may be why
	defer cancel()
	storing, done := db.Bound(ctx)
	defer done()
	if err := m.db.giveUp(storing, id, quote); err != nil {
		m.log.WarnContext(ctx, "quote not taken back yet", slog.Any("err", err)) // the job does when the claim ends
	}
	err := e.DeleteInteractionResponse(rest.WithCtx(ctx))
	m.woken.Signal()
	if err != nil && !isGone(err) {
		m.log.WarnContext(ctx, "answer of a failed quote not deleted yet", slog.Any("err", err))
		return
	}
	if _, err := e.CreateFollowupMessage(answer.Private(p.Text(why)), rest.WithCtx(ctx)); err != nil {
		m.log.WarnContext(ctx, "failed quote not told", slog.Any("err", err))
	}
}

// isGone reports whether Discord says that a message, or its channel, isn't there.
func isGone(err error) bool {
	code := discorderr.Classify(err).Code
	return code == rest.JSONErrorCodeUnknownMessage || code == rest.JSONErrorCodeUnknownChannel
}
