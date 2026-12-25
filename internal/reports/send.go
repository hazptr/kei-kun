package reports

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
)

const (
	// sendTimeout bounds a report or a Done, the wait for the lock included, below the host's 30 s so
	// that the answer still goes out.
	sendTimeout = 20 * time.Second
	// readPosts is how many messages of the channel are searched for a message's post.
	readPosts = 100
)

// linkable is a dashboard origin Discord takes in a button: not a local one.
func linkable(origin string) string {
	if strings.HasPrefix(origin, "https://") {
		return origin
	}
	return ""
}

// reportMessage answers Report to staff: a refusal, or the modal, with the message copied as Discord
// sent it, so what its author does meanwhile changes nothing.
func (m *Module) reportMessage(data discord.MessageCommandInteractionData, e *handler.CommandEvent) error {
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	msg := data.TargetMessage()
	about, by := subjectOf(&msg), e.User()
	refusal := msgTooMany()
	if m.limits.report(by.ID, m.now()) {
		_, refusal = m.admit(e.Ctx, &about, by.ID)
	}
	if refusal.ID != "" {
		if err := e.CreateMessage(private(p.Text(refusal))); err != nil {
			return fmt.Errorf("answer %s: %w", CmdReport, err)
		}
		return nil
	}
	token := m.copies.put(by.ID, about, m.now())
	in := discord.NewShortTextInput(inputReason).WithRequired(false).WithMaxLength(maxReason)
	modal := discord.NewModalCreate("/"+Name+"/send/"+token, p.Text(msgModalTitle()), discord.NewLabel(p.Text(msgFieldReason()), in))
	if err := e.Modal(modal); err != nil {
		return fmt.Errorf("open the modal of %s: %w", CmdReport, err)
	}
	return nil
}

// modalSend sends the report of the message copied under the modal's token.
func (m *Module) modalSend(e *handler.ModalEvent) error {
	p, by := m.locales.ForInteraction(e.ModalSubmitInteraction), e.User()
	about, ok := m.copies.take(e.Vars["token"], by.ID, m.now())
	if !ok {
		if err := e.CreateMessage(private(p.Text(msgExpired()))); err != nil {
			return fmt.Errorf("answer %s: %w", CmdReport, err)
		}
		return nil
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer %s: %w", CmdReport, err)
	}
	text := p.Text(m.send(e.Ctx, &about, by, e.Data.Text(inputReason)))
	if _, err := e.UpdateInteractionResponse(answer(text)); err != nil {
		return fmt.Errorf("answer %s: %w", CmdReport, err)
	}
	return nil
}

// slashReport answers /report: the member, also one who left, without a message.
func (m *Module) slashReport(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /report: %w", err)
	}
	user := data.User(optMember)
	about := subject{user: user.ID, name: user.Username, bot: user.Bot}
	msg := msgTooMany()
	if m.limits.report(e.User().ID, m.now()) {
		msg = m.send(e.Ctx, &about, e.User(), data.String(optReason))
	}
	text := m.locales.ForInteraction(e.ApplicationCommandInteraction).Text(msg)
	if _, err := e.UpdateInteractionResponse(answer(text)); err != nil {
		return fmt.Errorf("answer /report: %w", err)
	}
	return nil
}

// private is an answer only the member sees.
func private(text string) discord.MessageCreate {
	return discord.NewMessageCreate().WithContent(text).WithEphemeral(true).WithAllowedMentions(&discord.AllowedMentions{})
}

// answer is private for a deferred answer.
func answer(text string) discord.MessageUpdate {
	return discord.MessageUpdate{Content: &text, AllowedMentions: &discord.AllowedMentions{}}
}

// admit is the channel a report of about by the member reporting goes to, or why it can't be sent:
// it is about themself, this bot or someone who can read the channel, and so would see who reported
// them, or there is no channel to send it to.
func (m *Module) admit(ctx context.Context, about *subject, reporting snowflake.ID) (discord.GuildChannel, core.Msg) {
	switch about.user {
	case reporting:
		return nil, msgSelf()
	case m.self.ID():
		return nil, msgThisBot()
	}
	ch, _ := m.channel(m.settings.Current())
	if ch == nil {
		return nil, msgNotSent()
	}
	if about.bot {
		return ch, core.Msg{}
	}
	switch reads, err := m.reads(ctx, ch, about.user); {
	case err != nil:
		m.log.WarnContext(ctx, "report refused: no answer about the reported member", slog.Any("err", err))
		return nil, msgNotSent()
	case reads:
		return nil, msgReader()
	}
	return ch, core.Msg{}
}

// send sends by's report of about, counted already, to staff and returns their answer.
func (m *Module) send(ctx context.Context, about *subject, by discord.User, reason string) core.Msg {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	if !m.limits.enter() {
		return msgTooMany()
	}
	defer m.limits.leave()
	if err := m.lock.Acquire(ctx, 1); err != nil {
		m.log.WarnContext(ctx, "report not sent: no turn in time", slog.Any("err", err))
		return msgNotSent()
	}
	defer m.lock.Release(1)
	msg, err := m.deliver(ctx, about, &reporter{id: by.ID, name: by.Username, reason: reason, at: m.now()})
	if err != nil {
		m.failed.Store(true)
		m.log.ErrorContext(ctx, "report not sent", slog.Any("err", err))
		return msgNotSent()
	}
	return msg
}

// deliver adds the report to its message's post, or posts it; under lock. The channel and who reads it
// may have changed while the modal was open or the lock taken, so they are checked last.
func (m *Module) deliver(ctx context.Context, about *subject, by *reporter) (core.Msg, error) {
	channel := m.settings.Current().Channel
	var msgs []discord.Message
	if about.message != nil && channel != 0 {
		var err error
		if msgs, err = m.rest.GetMessages(channel, 0, 0, 0, readPosts, rest.WithCtx(ctx)); err != nil {
			return core.Msg{}, fmt.Errorf("read the reports channel: %w", err)
		}
	}
	switch ch, refusal := m.admit(ctx, about, by.id); {
	case refusal.ID != "":
		return refusal, nil
	case ch.ID() != channel: // another one was set since it was read
		return msgNotSent(), nil
	}
	if about.message != nil {
		if post, ok := findPost(m.locales.ForServer(), msgs, m.self.ID(), m.guild, about); ok {
			msg, err := m.add(ctx, channel, post, by)
			if discorderr.Classify(err).Code != rest.JSONErrorCodeUnknownMessage {
				return msg, err
			}
			// Staff deleted the post since it was read.
		}
	}
	return m.post(ctx, channel, about, by)
}

// post posts the first report of about.
func (m *Module) post(ctx context.Context, channel snowflake.ID, about *subject, by *reporter) (core.Msg, error) {
	if !m.limits.post(by.at) {
		return msgTooMany(), nil
	}
	mc := newPost(m.locales.ForServer(), m.guild, m.dashboard, about, by)
	role := m.settings.Current().Role
	ping := role != 0 && m.limits.mayPing(by.at)
	if ping {
		mc.Content = fmt.Sprintf("<@&%d>", role)
		mc.AllowedMentions.Roles = []snowflake.ID{role}
	}
	post, err := m.rest.CreateMessage(channel, mc, rest.WithCtx(ctx))
	if err != nil && discorderr.Classify(err).Definite() {
		m.limits.unpost()
		return core.Msg{}, fmt.Errorf("post a report: %w", err)
	}
	if ping {
		m.limits.ping(by.at)
	}
	if err != nil {
		return core.Msg{}, fmt.Errorf("post a report: %w", err)
	}
	m.failed.Store(false)
	m.log.InfoContext(ctx, "report posted", slog.Uint64("channel", uint64(channel)), slog.Uint64("message", uint64(post.ID)))
	return msgSent(), nil
}

// add adds the report to post, unless it is done or by has reported the message before.
func (m *Module) add(ctx context.Context, channel snowflake.ID, post *discord.Message, by *reporter) (core.Msg, error) {
	switch {
	case !isOpen(post):
		return msgAlreadyHandled(), nil
	case slices.Contains(reportersOf(post), by.id.String()):
		return msgAlreadyReported(), nil
	}
	mu, changed := withReport(m.locales.ForServer(), post, by)
	if !changed {
		return msgSent(), nil
	}
	if _, err := m.rest.UpdateMessage(channel, post.ID, mu, rest.WithCtx(ctx)); err != nil {
		return core.Msg{}, fmt.Errorf("add a report to post %d: %w", post.ID, err)
	}
	m.failed.Store(false)
	return msgSent(), nil
}

// buttonDone answers Done: the post, read again under the lock, turns grey with the name of who
// pressed first.
func (m *Module) buttonDone(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	if err := e.DeferUpdateMessage(); err != nil {
		return fmt.Errorf("defer Done: %w", err)
	}
	done, err := m.markDone(e.Ctx, e.Message.ChannelID, e.Message.ID, e.User())
	if err != nil {
		return err
	}
	if !done {
		p := m.locales.ForInteraction(e.ComponentInteraction)
		if _, err := e.CreateFollowupMessage(private(p.Text(msgAlreadyDone()))); err != nil {
			return fmt.Errorf("answer Done: %w", err)
		}
	}
	return nil
}

// markDone marks the post done by by; false when it is already.
func (m *Module) markDone(ctx context.Context, channel, id snowflake.ID, by discord.User) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	if err := m.lock.Acquire(ctx, 1); err != nil {
		return false, fmt.Errorf("wait to mark report %d done: %w", id, err)
	}
	defer m.lock.Release(1)
	post, err := m.rest.GetMessage(channel, id, rest.WithCtx(ctx))
	if err != nil {
		return false, fmt.Errorf("read report %d: %w", id, err)
	}
	if !isOpen(post) {
		return false, nil
	}
	mu := asDone(m.locales.ForServer(), post, by, m.now())
	if _, err := m.rest.UpdateMessage(channel, id, mu, rest.WithCtx(ctx)); err != nil {
		return false, fmt.Errorf("mark report %d done: %w", id, err)
	}
	return true, nil
}
