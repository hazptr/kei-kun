package posthere

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/reply"
)

const (
	// postTimeout bounds one post: its files' downloads, the wait for a free copy, and the message.
	// It leaves the rest of the interaction's time for saying that it failed.
	postTimeout = 15 * time.Second
	// failTimeout bounds what follows a failed post.
	failTimeout = 5 * time.Second
	// maxFiles is how many bytes of files one answer may have.
	maxFiles = 4 << 20
	// maxCopies is how many answers' files are held at once.
	maxCopies = 2
	// maxContent is a message's length in UTF-16 units, Discord's limit.
	maxContent = 2000
	// maxEmbeds is how many embeds a message may have, Discord's limit.
	maxEmbeds = 10
)

// press answers a press of the button (ADR 0033 §5): only the member it was made for, while they and
// the bot may write in the channel, the answer may still be posted (Options.Check) and the cooldowns
// have ended. The button is disabled first, as
// the interaction's answer, so a second press finds none; then the answer is posted. A post that
// fails brings the button back.
func (p *Poster) press(data discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	caller, embeds, err := parse(e.Vars)
	if err != nil {
		return fmt.Errorf("post here: %w", err)
	}
	if e.User().ID != caller {
		return p.refuse(e, core.MsgNotAllowed())
	}
	var need discord.Permissions
	if embeds > 0 {
		need |= discord.PermissionEmbedLinks
	}
	if len(e.Message.Attachments) > 0 {
		need |= discord.PermissionAttachFiles
	}
	if !mayPost(e.ComponentInteraction, need) {
		return p.refuse(e, msgDenied())
	}
	if err := p.check(e.Vars["about"]); err != nil {
		switch {
		case errors.Is(err, ErrNotAllowed):
			return p.refuse(e, core.MsgNotAllowed())
		case errors.Is(err, ErrExpired):
			return p.refuse(e, msgExpired())
		}
		return fmt.Errorf("post here: %w", err)
	}
	slot, until := p.take(e)
	if slot == nil {
		return p.refuse(e, msgCooldown(discordfmt.Relative(until)))
	}
	done := p.disabled(e, msgPosted())
	if err := e.UpdateMessage(discord.MessageUpdate{Components: &done}); err != nil {
		slot.Release()
		return fmt.Errorf("post here: disable the button: %w", err)
	}
	if err := p.post(e, data.CustomID(), embeds); err != nil {
		return p.failed(e, slot, err)
	}
	p.s.log.InfoContext(e.Ctx, "private answer posted", slog.String("module", p.module),
		slog.Uint64("channel", uint64(e.Channel().ID())), slog.Uint64("user", uint64(caller)))
	return nil
}

// check asks the feature about the answer whose button carries about.
func (p *Poster) check(about string) error {
	if p.o.Check == nil {
		return nil
	}
	id, err := strconv.ParseInt(about, 10, 64)
	if err != nil {
		return fmt.Errorf("about %q", about)
	}
	return p.o.Check(id)
}

// disabled is the controls of e's message with the pressed button disabled, reading label.
func (p *Poster) disabled(e *handler.ComponentEvent, label core.Msg) []discord.LayoutComponent {
	return replaceButton(e.Message.Components, e.Data.CustomID(), func(b discord.ButtonComponent) discord.ButtonComponent {
		return b.WithLabel(p.s.locales.ForInteraction(e.ComponentInteraction).Text(label)).WithDisabled(true)
	})
}

// parse reads a button's custom ID variables.
func parse(vars map[string]string) (caller snowflake.ID, embeds int, err error) {
	id, err := strconv.ParseUint(vars["caller"], 36, 64)
	if err != nil || id == 0 {
		return 0, 0, fmt.Errorf("caller %q", vars["caller"])
	}
	embeds, err = strconv.Atoi(vars["embeds"])
	if err != nil || embeds < 0 || embeds > maxEmbeds {
		return 0, 0, fmt.Errorf("embeds %q", vars["embeds"])
	}
	return snowflake.ID(id), embeds, nil
}

// refuse answers a refused press, the button staying as it is.
func (p *Poster) refuse(e *handler.ComponentEvent, msg core.Msg) error {
	if err := e.CreateMessage(p.private(e, msg)); err != nil {
		return fmt.Errorf("refuse post here: %w", err)
	}
	return nil
}

// private is msg for the presser alone.
func (p *Poster) private(e *handler.ComponentEvent, msg core.Msg) discord.MessageCreate {
	return discord.MessageCreate{
		Content: p.s.locales.ForInteraction(e.ComponentInteraction).Text(msg), Flags: discord.MessageFlagEphemeral,
		AllowedMentions: &discord.AllowedMentions{},
	}
}

// take starts the shared cooldown and the feature's own; nil while either runs, and when that ends.
func (p *Poster) take(e *handler.ComponentEvent) (*Slot, time.Time) {
	slot, until := p.s.take(e.ComponentInteraction)
	if slot == nil || p.o.Cooldown == nil {
		return slot, until
	}
	release, until := p.o.Cooldown.Take(e.Channel().ID(), p.s.now())
	if release == nil {
		slot.Release()
		return nil, until
	}
	return &Slot{release: func() { slot.Release(); release() }}, until
}

// notSentError is a post that failed before Discord got it.
type notSentError struct{ err error }

func (e *notSentError) Error() string { return e.err.Error() }
func (e *notSentError) Unwrap() error { return e.err }

// post sends the answer e's button is on to the channel, as the bot's message.
func (p *Poster) post(e *handler.ComponentEvent, button string, embeds int) error {
	ctx, cancel := context.WithTimeout(e.Ctx, postTimeout)
	defer cancel()
	if len(e.Message.Attachments) > 0 {
		select {
		case p.s.copies <- struct{}{}:
			defer func() { <-p.s.copies }()
		case <-ctx.Done():
			return &notSentError{fmt.Errorf("wait for a free copy: %w", ctx.Err())}
		}
	}
	mc, err := p.answer(ctx, &e.Message, button, embeds)
	if err != nil {
		return &notSentError{err}
	}
	name := reply.ShownName(e.User(), nil)
	if mem := e.Member(); mem != nil {
		name = reply.ShownName(mem.User, &mem.Member)
	}
	mc.Content = under(mc.Content, p.s.locales.ForServer().Text(msgAskedBy(discordfmt.Inline(name))))
	mc.AllowedMentions = &discord.AllowedMentions{}
	mc.Nonce, mc.EnforceNonce = nonce(&e.Message), true
	if _, err := p.s.rest.CreateMessage(e.Channel().ID(), mc, rest.WithCtx(ctx)); err != nil {
		return fmt.Errorf("post the answer: %w", err)
	}
	return nil
}

// nonce names the post of the answer m shows, so that a second press after a post with an unknown
// outcome doesn't double it. The file tells a turned page from the one before.
func nonce(m *discord.Message) string {
	id := m.ID
	if len(m.Attachments) > 0 {
		id = m.Attachments[0].ID
	}
	return "post-" + id.String()
}

// fence opens and closes a code block.
const fence = "```"

// under is text with line below it, cut so the whole fits a message; a code block left open, by the
// cut or before it, is closed, so the line stays outside.
func under(text, line string) string {
	if text == "" {
		return line
	}
	room := maxContent - discordfmt.Units(line) - 1
	keep := func(s string) string { return s }
	out := discordfmt.Cut(text, room, keep)
	if strings.Count(out, fence)%2 == 1 {
		end := "\n" + fence
		if out = discordfmt.Cut(text, room-len(end), keep); strings.Count(out, fence)%2 == 1 {
			out += end
		}
	}
	return out + "\n" + line
}

// answer is the message to post: the feature's own (Options.Answer), or the shown one's copy.
func (p *Poster) answer(ctx context.Context, m *discord.Message, button string, embeds int) (discord.MessageCreate, error) {
	if p.o.Answer != nil {
		return p.o.Answer(ctx)
	}
	if len(m.Embeds) < embeds {
		return discord.MessageCreate{}, fmt.Errorf("answer has %d embeds of %d", len(m.Embeds), embeds)
	}
	mc := discord.MessageCreate{
		Content: m.Content, Components: withoutButton(m.Components, button), Flags: m.Flags & discord.MessageFlagSuppressEmbeds,
	}
	for i := range m.Embeds[:embeds] {
		mc.Embeds = append(mc.Embeds, copyEmbed(&m.Embeds[i]))
	}
	room := int64(maxFiles)
	for i := range m.Attachments {
		a := &m.Attachments[i]
		var b buffer
		if err := p.s.files.Fetch(ctx, a.URL, room, &b); err != nil {
			return discord.MessageCreate{}, fmt.Errorf("copy %s: %w", a.Filename, err)
		}
		room -= int64(b.Len())
		alt := ""
		if a.Description != nil {
			alt = *a.Description
		}
		mc.Files = append(mc.Files, discord.NewFile(a.Filename, alt, &b.Buffer))
	}
	return mc, nil
}

// buffer is a download's sink.
type buffer struct{ bytes.Buffer }

// Reset empties the buffer for a retry.
func (b *buffer) Reset() error {
	b.Buffer.Reset()
	return nil
}

// copyEmbed is e as it was sent, without what Discord adds to a shown one.
func copyEmbed(e *discord.Embed) discord.Embed {
	out := discord.Embed{Title: e.Title, Description: e.Description, URL: e.URL, Timestamp: e.Timestamp, Color: e.Color, Fields: e.Fields}
	if e.Footer != nil {
		out.Footer = &discord.EmbedFooter{Text: e.Footer.Text, IconURL: e.Footer.IconURL}
	}
	if e.Author != nil {
		out.Author = &discord.EmbedAuthor{Name: e.Author.Name, URL: e.Author.URL, IconURL: e.Author.IconURL}
	}
	if e.Image != nil {
		out.Image = &discord.EmbedResource{URL: e.Image.URL}
	}
	if e.Thumbnail != nil {
		out.Thumbnail = &discord.EmbedResource{URL: e.Thumbnail.URL}
	}
	return out
}

// gone reports whether err is a file Discord no longer gives out: its link has expired.
func gone(err error) bool {
	se, ok := errors.AsType[*cdnfetch.StatusError](err)
	return errors.Is(err, cdnfetch.ErrGone) || ok && se.Code == http.StatusForbidden
}

// failed is what a press does after its post failed: the button comes back, or stays disabled when
// the answer's file is gone, and the cooldown is given back when nothing was posted for certain. A
// refusal for permissions and a file that is gone say so; any other failure is the host's to log and
// answer. It has time of its own: the interaction's may have ended, at a shutdown too.
func (p *Poster) failed(e *handler.ComponentEvent, slot *Slot, err error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.Ctx), failTimeout)
	defer cancel()
	f := discorderr.Classify(err)
	if _, unsent := errors.AsType[*notSentError](err); unsent || f.Definite() {
		slot.Release()
	}
	rows, expired := e.Message.Components, gone(err)
	if expired {
		rows = p.disabled(e, msgExpiredButton())
	}
	if _, uerr := e.UpdateInteractionResponse(discord.MessageUpdate{Components: &rows}, rest.WithCtx(ctx)); uerr != nil {
		err = errors.Join(err, fmt.Errorf("restore the button: %w", uerr))
	}
	var refusal core.Msg
	attrs := []any{slog.String("module", p.module), slog.Uint64("channel", uint64(e.Channel().ID())), slog.Any("err", err)}
	switch {
	case expired:
		p.s.log.InfoContext(ctx, "post here: file expired", attrs...)
		refusal = msgExpired()
	case f.Status == http.StatusForbidden:
		p.s.log.WarnContext(ctx, "post here refused", attrs...)
		refusal = msgDenied()
	default:
		return fmt.Errorf("post here: %w", err)
	}
	if _, err := e.CreateFollowupMessage(p.private(e, refusal), rest.WithCtx(ctx)); err != nil {
		return fmt.Errorf("refuse post here: %w", err)
	}
	return nil
}

// replaceButton is rows with the button whose custom ID is id replaced by with's.
func replaceButton(rows []discord.LayoutComponent, id string, with func(discord.ButtonComponent) discord.ButtonComponent,
) []discord.LayoutComponent {
	return mapButtons(rows, func(b discord.ButtonComponent) (discord.ButtonComponent, bool) {
		if b.CustomID == id {
			b = with(b)
		}
		return b, true
	})
}

// withoutButton is rows without the button whose custom ID is id, and without a row it leaves
// empty.
func withoutButton(rows []discord.LayoutComponent, id string) []discord.LayoutComponent {
	return mapButtons(rows, func(b discord.ButtonComponent) (discord.ButtonComponent, bool) { return b, b.CustomID != id })
}

// mapButtons is rows with each button as f gives it, dropped when f says false.
func mapButtons(rows []discord.LayoutComponent, f func(discord.ButtonComponent) (discord.ButtonComponent, bool)) []discord.LayoutComponent {
	out := make([]discord.LayoutComponent, 0, len(rows))
	for _, l := range rows {
		row, ok := l.(discord.ActionRowComponent)
		if !ok {
			out = append(out, l)
			continue
		}
		kept := make([]discord.ActionRowSubComponent, 0, len(row.Components))
		for _, c := range row.Components {
			if b, ok := c.(discord.ButtonComponent); ok {
				if b, ok = f(b); !ok {
					continue
				}
				c = b
			}
			kept = append(kept, c)
		}
		if len(kept) > 0 {
			row.Components = kept
			out = append(out, row)
		}
	}
	return out
}
