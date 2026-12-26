package github

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// Where someone waits for an issue (ADR 0027 §2): the messages naming one in fixed_channels.

// issueLinkPattern is a link to an issue on GitHub: its repository and number, and nothing that
// makes the number longer.
var issueLinkPattern = regexp.MustCompile(`(?i:https?://(?:www\.)?github\.com)/([A-Za-z0-9-]+/[A-Za-z0-9._-]+)/issues/([0-9]+)\b`)

// maxAsks messages with someone to ping, and as many without, are kept per issue and channel: when the
// newest is deleted, the one before it still asks.
const maxAsks = 3

// mentionJob is a message whose issues are to be stored: refs named by message in channel, for asker
// (0 nobody) at at.
type mentionJob struct {
	channel, message, asker snowflake.ID
	refs                    []refKey
	at                      time.Time
}

// fixing reports whether fixed replies run (on or trial): with a token and the extension index they
// follow (without either the job isn't registered).
func (m *Module) fixing(s *Settings) bool {
	return s.Fixed != FixedOff && len(s.FixedChannels) > 0 && len(s.Repositories) > 0 && m.fixesRun()
}

// fixesRun reports whether the module has the fixes job at all.
func (m *Module) fixesRun() bool { return m.token != "" && m.catalogSrc != nil }

// under reports whether ch is one of channels or a thread under one, with the thread. A thread the
// cache lacks counts as an unlisted channel, with no REST call.
func (m *Module) under(channels []snowflake.ID, ch snowflake.ID) (th *discord.GuildThread, ok bool) {
	if slices.Contains(channels, ch) {
		return nil, true
	}
	if m.discord.Caches == nil {
		return nil, false
	}
	t, cached := m.discord.Caches.GuildThread(ch)
	if !cached || t.ParentID() == nil || !slices.Contains(channels, *t.ParentID()) {
		return nil, false
	}
	return &t, true
}

// onMentions is the fixed replies' part of the chain step: it queues the issues a member's message
// in a fixed channel names, within the member's limit. A message another step answered counts too:
// it still asks. It reads the settings and the caches only.
func (m *Module) onMentions(ctx context.Context, s *Settings, msg *core.Message) {
	e := msg.Event
	if !m.fixing(s) || !memberText(&e.Message) {
		return
	}
	th, ok := m.under(s.FixedChannels, e.ChannelID)
	if !ok {
		return
	}
	refs := mentionedIssues(e.Message.Content, newRefRepos(s.Repositories, nil), m.formerNames())
	now := m.now()
	if refs = m.mentionLimits.admitMember(e.Message.Author.ID, refs, now); len(refs) == 0 {
		return
	}
	j := &mentionJob{channel: e.ChannelID, message: e.Message.ID, asker: m.asker(e.GuildID, &e.Message, th), refs: refs, at: now}
	m.queue.Enqueue(ctx, actionq.Item{
		Key:  j.message, // no route: a paused send doesn't hold it
		Name: "mentions",
		Run:  func(ctx context.Context) error { return m.storeMentions(ctx, j) },
		Size: m.size(j),
	})
}

// formerNames are the repositories' names on GitHub as the last run of the fixes job read them; nil
// before.
func (m *Module) formerNames() map[string]string {
	if names := m.fixNames.Load(); names != nil {
		return *names
	}
	return nil
}

// mentionedIssues are the issues content names, distinct, at most maxRefs: references as they are
// read for replies, then links outside code, quotes and spoilers to an issue of a repository of
// repos, by its key or its name on GitHub (names, lower case, to keys; nil none). Pure.
func mentionedIssues(content string, repos refRepos, names map[string]string) []refKey {
	refs := findRefs(content, repos)
	if !strings.Contains(content, "/issues/") {
		return refs
	}
	for _, l := range issueLinkPattern.FindAllStringSubmatch(extmatch.SkipLiteral(content), -1) {
		name := asciiLower(l[1])
		repo, ok := repos.byName[name]
		if !ok {
			repo, ok = names[name]
		}
		n, valid := refNumber(l[2])
		if k := (refKey{repo, n}); ok && valid && len(refs) < maxRefs && !slices.Contains(refs, k) {
			refs = append(refs, k)
		}
	}
	return refs
}

// asker is whom the reply to msg may ping, the first of these who isn't a bot or in
// github.fixed_no_ping; 0 when none is: the owner of the forum post it is in, the member someone of
// that scope answered with it, its author.
func (m *Module) asker(guild snowflake.ID, msg *discord.Message, th *discord.GuildThread) snowflake.ID {
	if th != nil && m.isForum(*th.ParentID()) && m.mayPing(guild, th.OwnerID, nil) {
		return th.OwnerID
	}
	if m.mayPing(guild, msg.Author.ID, msg.Member) {
		return msg.Author.ID
	}
	if r := msg.ReferencedMessage; r != nil && msg.Type == discord.MessageTypeReply && !r.Author.Bot && !r.Author.System &&
		r.WebhookID == nil && m.mayPing(guild, r.Author.ID, nil) {
		return r.Author.ID
	}
	return 0
}

// isForum reports whether ch is a cached forum channel.
func (m *Module) isForum(ch snowflake.ID) bool {
	c, ok := m.discord.Caches.Channel(ch)
	return ok && c.Type() == discord.ChannelTypeGuildForum
}

// mayPing reports whether user, member when the caller has them, is neither a bot nor in
// github.fixed_no_ping. Someone the caches don't hold is a member in no scope.
func (m *Module) mayPing(guild, user snowflake.ID, member *discord.Member) bool {
	if user == 0 {
		return false
	}
	if member == nil && m.discord.Caches != nil {
		if c, ok := m.discord.Caches.Member(guild, user); ok {
			if c.User.Bot {
				return false
			}
			member = &c
		}
	}
	mem, err := core.MemberFromCache(m.discord.Caches, guild, user, member)
	return err != nil || !m.discord.Access.In(mem, ScopeFixedNoPing)
}

// storeMentions resolves j's issues (the index, else the live lookup) and stores each the channel can
// wait for.
func (m *Module) storeMentions(ctx context.Context, j *mentionJob) error {
	s := m.settings.Current()
	if _, ok := m.under(s.FixedChannels, j.channel); !ok || !m.fixing(&s) {
		return nil
	}
	var errs []error
	for _, k := range j.refs {
		_, ok, err := m.resolve(ctx, k.repo, k.number)
		if ok && err == nil {
			err = storeMention(ctx, m.pool, m.guild, j, k)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// hintedMentions stores the open issues of a hint sent in a thread under fixed_channels: the thread
// waits for them, nobody is pinged. Of the others, and of removed extensions, the hint said what there is.
func (m *Module) hintedMentions(ctx context.Context, s *Settings, j *hintJob, hint snowflake.ID, issues []hintIssue) error {
	if _, ok := m.under(s.FixedChannels, j.channel); !ok || !m.fixing(s) {
		return nil
	}
	refs := make([]refKey, 0, len(issues))
	for i := range issues {
		if issues[i].open() {
			refs = append(refs, refKey{issues[i].issue.Key, issues[i].issue.Number})
		}
	}
	return storeHintMentions(ctx, m.pool, m.guild, j.channel, hint, m.now(), refs)
}
