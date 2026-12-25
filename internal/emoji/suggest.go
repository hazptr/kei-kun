package emoji

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/answer"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// Members' suggestions (ADR 0022 §13): /suggest-emoji keeps an image that passed an add's checks, but
// for the free slots, until staff decide on the dashboard (suggestsection.go) or keepSuggestions is over.

// cmdSuggest is the command's name, one of its own as Discord shows /emoji to staff only.
const cmdSuggest = "suggest-emoji"

const (
	// maxSuggestions is how many suggestions wait at most.
	maxSuggestions = 100
	// keepSuggestions is how long one waits.
	keepSuggestions = 30 * 24 * time.Hour
	// sweepEvery is how often older ones are deleted.
	sweepEvery = time.Hour
	// suggestEvery is the least time between two tries of a member, from the first download or read on.
	suggestEvery = time.Minute
	// maxTries is how many members' tries are remembered; past it none is taken.
	maxTries = 1000
	// suggestTimeout bounds the command: the image, and the database.
	suggestTimeout = prepareBudget + 15*time.Second
)

// tries is when each member last tried, within suggestEvery.
type tries struct {
	mu   sync.Mutex
	last map[snowflake.ID]time.Time
}

// take counts a try of member's, or says why it isn't one.
func (t *tries) take(member snowflake.ID, now time.Time) Refusal {
	t.mu.Lock()
	defer t.mu.Unlock()
	maps.DeleteFunc(t.last, func(_ snowflake.ID, at time.Time) bool { return now.Sub(at) >= suggestEvery })
	if _, ok := t.last[member]; ok {
		return refused(msgSuggestWait())
	}
	if len(t.last) >= maxTries {
		return Refusal{Kind: Busy, Msg: msgBusy()}
	}
	t.last[member] = now
	return Refusal{}
}

// suggestCommand is /suggest-emoji, for everyone.
func (m *Module) suggestCommand() core.Command {
	desc := func(msg core.Msg) (string, map[discord.Locale]string) {
		return msg.English(), m.locales.Descriptions(msg)
	}
	cd, cdl := desc(msgCmdSuggest())
	ed, edl := desc(msgOptSuggestEmoji())
	fd, fdl := desc(msgOptSuggestFile(maxSide))
	nd, ndl := desc(msgOptUploadName())
	maxText, maxNameLen := MaxText, maxName
	path := "/" + cmdSuggest
	return core.Command{
		Create: discord.SlashCommandCreate{
			Name: cmdSuggest, Description: cd, DescriptionLocalizations: cdl,
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
			Options: []discord.ApplicationCommandOption{
				discord.ApplicationCommandOptionString{Name: optEmoji, Description: ed, DescriptionLocalizations: edl, MaxLength: &maxText},
				discord.ApplicationCommandOptionAttachment{Name: optFile, Description: fd, DescriptionLocalizations: fdl},
				discord.ApplicationCommandOptionString{Name: optName, Description: nd, DescriptionLocalizations: ndl, MaxLength: &maxNameLen},
			},
		},
		Timeout: suggestTimeout,
		Caps:    map[string]core.CapID{path: core.Public},
		Mount:   func(r handler.Router) { r.SlashCommand(path, m.slashSuggest) },
	}
}

// slashSuggest answers /suggest-emoji: what needs no look at anything at once, else deferred.
func (m *Module) slashSuggest(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	if err := m.guildOf(e.GuildID()); err != nil {
		return err
	}
	const what = "answer /suggest-emoji"
	p := m.locales.ForInteraction(e.ApplicationCommandInteraction)
	in, name, refusal := m.suggested(data)
	if refusal.ID != "" {
		return answer.Text(e.CreateMessage, p.Text(refusal), what)
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return fmt.Errorf("defer /suggest-emoji: %w", err)
	}
	return m.suggest(e.Ctx, e.User().ID, in, name, p, func(mu discord.MessageUpdate) error {
		return answer.Edit(e.UpdateInteractionResponse, mu, what, rest.WithCtx(e.Ctx))
	})
}

// suggested reads the command's options: the one emoji and its name as checkInput returns it.
func (m *Module) suggested(data discord.SlashCommandInteractionData) (Input, string, core.Msg) {
	if m.set.Current().VoteChannel == 0 {
		return Input{}, "", msgOff()
	}
	text, typed := data.OptString(optEmoji)
	att, uploaded := data.OptAttachment(optFile)
	if typed == uploaded {
		return Input{}, "", msgSuggestOneOf()
	}
	in := Input{
		Candidate: Candidate{Kind: KindAttachment},
		Upload:    Upload{URL: att.URL, Size: att.Size, Filename: att.Filename},
	}
	if typed {
		cands, refusal := Parse(text)
		switch {
		case refusal.ID != "":
			return Input{}, "", refusal
		case len(cands) > 1:
			return Input{}, "", msgSuggestOne()
		}
		in = Input{Candidate: cands[0]}
	} else if att.Size > maxImage {
		return Input{}, "", msgTooLarge()
	}
	name, ref := m.checkInput(in, strings.TrimSpace(data.String(optName)))
	return in, name, ref.Msg
}

// suggest suggests in for user and sends the answer. It holds the one place suggestions have, never one of
// the adds', until the answer is sent: the answer has the image too.
func (m *Module) suggest(
	ctx context.Context, user snowflake.ID, in Input, name string, p *i18n.Printer, send func(discord.MessageUpdate) error,
) error {
	if !m.suggesting.TryAcquire(1) {
		return send(answer.Edited(p.Text(msgBusy())))
	}
	defer m.suggesting.Release(1)
	mu, err := m.keep(ctx, user, in, name, p)
	if err != nil {
		return err
	}
	return send(mu)
}

// keep downloads in's image and stores it as user's suggestion, and returns the answer.
func (m *Module) keep(ctx context.Context, user snowflake.ID, in Input, name string, p *i18n.Printer) (discord.MessageUpdate, error) {
	text := func(msg core.Msg) discord.MessageUpdate { return answer.Edited(p.Text(msg)) }
	if ref := m.tries.take(user, m.now()); ref.Kind != 0 {
		return text(ref.Msg), nil
	}
	if full, err := m.suggestions.full(ctx, user); err != nil {
		return discord.MessageUpdate{}, err
	} else if full { // before the download; add decides
		return text(msgSuggestFull()), nil
	}
	l, ref, err := m.load(ctx, in, name, m.nameFree)
	if err != nil {
		return discord.MessageUpdate{}, err
	}
	if ref.Kind != 0 {
		return text(ref.Msg), nil
	}
	if px, ok := side(l.image, l.sniff.Format); !ok {
		return text(msgNotImage()), nil
	} else if px > maxSide {
		return text(msgSuggestSide(maxSide)), nil
	}
	res, err := m.suggestions.add(ctx, &suggestion{user: user, name: l.name, animated: l.sniff.Animated, image: l.image, at: m.now()})
	if err != nil {
		return discord.MessageUpdate{}, err
	}
	shown := discordfmt.EscapeInline(l.name)
	var mu discord.MessageUpdate
	switch res {
	case storedKnown:
		return text(msgSuggestKnown()), nil
	case storedFull:
		return text(msgSuggestFull()), nil
	case storedReplaced:
		mu = text(msgSuggestReplaced(shown))
	case storedNew:
		mu = text(msgSuggestDone(shown))
	}
	m.log.InfoContext(ctx, "emoji suggested", slog.Uint64("by", uint64(user)), slog.String("source", string(in.Kind)))
	mu.Files = []*discord.File{discord.NewFile(l.name+"."+string(l.sniff.Format), l.name, bytes.NewReader(l.image))}
	return mu, nil
}

// nameFree refuses a name the server's emoji have.
func (m *Module) nameFree(ctx context.Context, _ Input, name string) Refusal {
	list, ref := m.serverEmoji(ctx)
	if ref.Kind != 0 {
		return ref
	}
	if e, taken := nameInUse(list, name); taken {
		return refused(msgNameInUse(mention(e)))
	}
	return Refusal{}
}

// Jobs implements core.Worker: the one that deletes suggestions nobody decided on.
func (m *Module) Jobs() []core.Job {
	return []core.Job{core.Every("suggestions", func() time.Duration { return sweepEvery }, func(ctx context.Context) error {
		n, err := m.suggestions.deleteOld(ctx, m.now().Add(-keepSuggestions))
		if n > 0 {
			m.log.InfoContext(ctx, "old emoji suggestions deleted", slog.Int64("suggestions", n))
		}
		return err
	})}
}
