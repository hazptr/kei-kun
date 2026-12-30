// Package autoresp is the auto responses module (ADR 0023): rules that answer a member's message
// whose text matches an exact text, a start, a word, a part or a regular expression. The chain
// step answers at most once per message; staff manage the rules on the dashboard, where a test
// box runs the module's own matcher. The compiled rules are kept in memory, so a message costs no
// database read.
package autoresp

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extstatus"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/memsize"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/tagtext"
)

// Name is the module's name.
const Name = "autoresp"

// Permissions is what the module's own calls need: sending responses (View Channels, Send
// Messages, Send Messages in Threads; Embed Links for a tag's embed) as replies (Read Message History), and deleting the matched
// messages of rules set to (Manage Messages).
const Permissions = discord.PermissionViewChannel | discord.PermissionSendMessages |
	discord.PermissionSendMessagesInThreads | discord.PermissionEmbedLinks | discord.PermissionReadMessageHistory |
	discord.PermissionManageMessages

const (
	// reloadEvery is how often the rules job retries a failed load.
	reloadEvery = 30 * time.Second
	// maxCooldowns bounds the cooldowns held at once, each a rule in a channel.
	maxCooldowns = 10_000
)

// discordREST is what the module does on Discord (the client's REST API).
type discordREST interface {
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
	DeleteMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) error
}

// guildCache is what the module reads from the gateway caches (the client's Caches): the members
// the exemption needs, a thread's parent, a tester's avatar, and the channels and roles the dashboard offers.
type guildCache interface {
	core.MemberCache
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	Member(guildID, userID snowflake.ID) (discord.Member, bool)
	pickerCache
}

// locales picks each output's printer (i18n.Locales).
type locales interface {
	ForServer() *i18n.Printer
	ForRequest(r *http.Request) *i18n.Printer
}

// peopleResolver names the users the dashboard shows (people.Resolver); from requests only.
type peopleResolver interface {
	Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person
}

// imageService reads the text in images (imagetext.Service); a log needs none.
type imageService interface {
	State() imagetext.State
	Read(ctx context.Context, img []byte) (imagetext.Text, error)
}

// shadowLog keeps what the module would have done (shadowlog.Recorder). Record never waits.
type shadowLog interface {
	Record(ctx context.Context, e shadowlog.Entry)
}

// Deps are the module's dependencies.
type Deps struct {
	Pool    *pgxpool.Pool
	GuildID snowflake.ID // the bound server
	REST    discordREST
	Access  scopeChecker // answers autoresp.exempt
	Caches  guildCache
	Locales locales
	People  peopleResolver
	Images  imageService       // reads the text in images
	Issues  issueSource        // which extension a text names, and its open issues
	Updates *extstatus.Service // the status updates about extensions; nil: none
	Index   extensionIndex     // the extensions' versions
	Tags    tagtext.Source     // the tags a rule may answer with
	// Global pauses the response queue while a global rate-limit reset is pending (main's
	// restlimit.Limiter); nil never pauses.
	Global actionq.GlobalLimit
	Would  shadowLog // keeps what Shadow would have done
	Now    func() time.Time
	Log    *slog.Logger
}

// Module is the auto responses module.
type Module struct {
	pool    *pgxpool.Pool
	reader  func(ctx context.Context, fn func(q db.DBTX) error) error
	guild   snowflake.ID
	rest    discordREST
	access  scopeChecker
	caches  guildCache
	locales locales
	people  peopleResolver
	images  imageService
	issues  issueSource
	updates *extstatus.Service
	index   extensionIndex
	tags    tagtext.Source

	rules   atomic.Pointer[ruleset] // nil until the first load
	stale   atomic.Bool             // a write's reload failed: the job loads again
	loading sync.Mutex              // one load at a time, so an older read never replaces a newer
	writing chan struct{}           // holds one token: the write running now, with its reload

	cool    *reply.Cooldowns[coolKey]
	shadow  reply.Throttle // Shadow's "would answer" lines
	deletes reply.Throttle // the "message not deleted" warnings
	testing chan struct{}  // holds a token per file test running
	queue   *actionq.Queue // the responses, off the chain, keyed by channel
	size    func(any) int64
	would   shadowLog
	now     func() time.Time
	log     *slog.Logger
	// inShadow: the module runs in Shadow (ADR 0020 §1), set by EnterShadow before it is
	// registered and fixed for the run.
	inShadow bool
	// off: only the dashboard section is there (ADR 0032 §7), set by EnterOff: no rules are loaded.
	off bool
	// accessMisses counts the exemptions the cache couldn't resolve (read as not exempt);
	// deleteFails the matched messages a rule set to delete them left in place.
	accessMisses, deleteFails atomic.Int64
}

var (
	_ core.Shadowable   = (*Module)(nil)
	_ core.Trigger      = (*Module)(nil)
	_ core.Worker       = (*Module)(nil)
	_ core.Drainer      = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
	_ core.Capable      = (*Module)(nil)
	_ core.Scoped       = (*Module)(nil)
	_ imagetext.Taker   = (*Module)(nil)
)

// New returns the module.
func New(d Deps) *Module {
	log := d.Log.With(slog.String("module", Name))
	pool := d.Pool
	return &Module{
		pool:   pool,
		reader: func(ctx context.Context, fn func(q db.DBTX) error) error { return db.Read(ctx, pool, fn) },
		guild:  d.GuildID, rest: d.REST, access: d.Access, caches: d.Caches, locales: d.Locales, people: d.People,
		images: d.Images, issues: d.Issues, updates: d.Updates, index: d.Index, tags: d.Tags, testing: make(chan struct{}, maxImageTests),
		writing: make(chan struct{}, 1), cool: reply.NewCooldowns[coolKey](maxCooldowns),
		queue: actionq.New(queueConfig(d.Global), d.Now, log), size: memsize.New().Of, would: d.Would, now: d.Now, log: log,
	}
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// EnterShadow implements core.Shadowable: from here the step logs what it would answer and
// answers nothing. Called once, before the host starts the module.
func (m *Module) EnterShadow() { m.inShadow = true }

// EnterOff leaves the module its dashboard section alone, for a feature that is Off: nothing keeps the
// rules in memory. Called once, instead of registering the module.
func (m *Module) EnterOff(context.Context) { m.off = true }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Jobs implements core.Worker: the rules job, which loads the rules at start and retries a failed
// load, and the response queue's workers (actions, which outlive it until Drain).
func (m *Module) Jobs() []core.Job {
	return []core.Job{core.Every("rules", func() time.Duration { return reloadEvery }, m.refresh), m.queue.Job()}
}

// refresh loads the rules unless the published ones are current. A failure is logged and tried
// again at the next tick.
func (m *Module) refresh(ctx context.Context) error {
	if m.rules.Load() != nil && !m.stale.Load() {
		return nil
	}
	if err := m.load(ctx); err != nil && ctx.Err() == nil {
		m.log.WarnContext(ctx, "load auto responses", slog.Any("err", err))
	}
	return nil
}

// load reads and compiles every rule and publishes them whole.
func (m *Module) load(ctx context.Context) error {
	m.loading.Lock()
	defer m.loading.Unlock()
	// Cleared before the read: a write failing to reload meanwhile sets it again.
	m.stale.Store(false)
	var rows []stored
	if err := m.reader(ctx, func(q db.DBTX) error {
		var err error
		rows, err = allRules(ctx, q, m.guild)
		return err
	}); err != nil {
		m.stale.Store(true)
		return fmt.Errorf("load auto responses: %w", err)
	}
	set := build(rows)
	if len(set.bad) > 0 {
		m.log.WarnContext(ctx, "auto responses skipped: pattern invalid", slog.Any("rules", set.bad))
	}
	old := m.rules.Swap(set)
	m.endCooldowns(old, set)
	return nil
}

// endCooldowns ends the running cooldowns of the rules whose cooldown changed from old (nil: none
// loaded before) to set, or that are gone: a rule set from a day to none answers at once. After the
// swap, so no new message starts the old one again.
func (m *Module) endCooldowns(old, set *ruleset) {
	if old == nil {
		return
	}
	changed := map[int64]bool{}
	for id, d := range old.cooldowns {
		if now, ok := set.cooldowns[id]; !ok || now != d {
			changed[id] = true
		}
	}
	if len(changed) > 0 {
		m.cool.Forget(func(k coolKey) bool { return changed[k.rule] })
	}
}

// write runs fn in a transaction, one write at a time in the process (which holds the caps: no
// other process writes the table), and reloads the rules once it committed, before it returns, so
// the caller's answer describes what the step does. A failed reload is the job's to retry. While the
// feature is Off nothing is reloaded.
func (m *Module) write(ctx context.Context, fn func(q db.DBTX) error) error {
	select {
	case m.writing <- struct{}{}:
		defer func() { <-m.writing }()
	case <-ctx.Done():
		return fmt.Errorf("wait for another change: %w", ctx.Err())
	}
	committing := false
	if err := db.InTx(ctx, m.pool, func(tx pgx.Tx) error {
		err := fn(tx)
		committing = err == nil
		return err
	}); err != nil {
		if committing { // the commit's answer was lost: it may have happened
			m.stale.Store(true)
		}
		return err
	}
	if m.off {
		return nil
	}
	ctx, cancel := db.Bound(context.WithoutCancel(ctx))
	defer cancel()
	if err := m.load(ctx); err != nil {
		m.log.WarnContext(ctx, "reload auto responses after a change", slog.Any("err", err))
	}
	return nil
}

// Drain implements core.Drainer: it sends the queued responses within ctx and stops the queue's
// workers.
func (m *Module) Drain(ctx context.Context) error {
	return m.queue.Drain(ctx) //nolint:wrapcheck // the host names the module
}

// Health implements core.Reporter: how many of the rules run, the paused channels, the messages left
// undeleted, the exemptions the cache missed and the queue; problems before the first load (tried
// here when the job hasn't yet), after a failed reload, per enabled rule that is skipped or whose tag is gone, and while enabled rules read images no
// reader runs for.
func (m *Module) Health(ctx context.Context) core.Health {
	var h core.Health
	if m.rules.Load() == nil {
		_ = m.refresh(ctx) // logged there; it never fails
	}
	if set := m.rules.Load(); set == nil {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthNotLoaded()})
	} else {
		h.Headline(msgHealthActive(), core.Ratio{N: int64(len(set.rules)), Of: int64(set.total)})
		if m.stale.Load() {
			h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthOutdated()})
		}
		bad := make([]core.Problem, len(set.bad))
		for i, name := range set.bad {
			bad[i] = core.Problem{State: core.StateDegraded, Subject: core.Literal(name), Text: msgHealthRuleInvalid()}
		}
		h.AddAll(bad)
		h.AddAll(m.untagged(set))
		m.reportFiles(&h, set)
	}
	if n := m.deleteFails.Load(); n > 0 {
		h.Headline(msgHealthNotDeleted(), core.Count(n))
	}
	if n := m.cool.Paused(m.now()); n > 0 {
		h.Figure(msgHealthPaused(), core.Count(n))
	}
	h.Technical(msgHealthAccessMisses(), m.accessMisses.Load())
	m.queue.Report(ctx, &h, msgHealthReplies())
	return h
}

// reportFiles adds how many of set's rules read images and logs, and what keeps images from being read.
func (m *Module) reportFiles(h *core.Health, set *ruleset) {
	if set.images > 0 {
		h.Figure(msgHealthImages(), core.Count(set.images))
		switch m.images.State() {
		case imagetext.StateRunning:
		case imagetext.StateNoAVX2:
			h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthImagesNoAvx2()})
		default:
			h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthImagesNotRead()})
		}
	}
	if set.logs > 0 {
		h.Figure(msgHealthLogs(), core.Count(set.logs))
	}
}

// untagged is a problem for each rule of set whose tag can't answer.
func (m *Module) untagged(set *ruleset) []core.Problem {
	var out []core.Problem
	for _, r := range set.rules {
		if msg, ok := m.tagProblem(r.answer.tag); ok {
			out = append(out, core.Problem{State: core.StateDegraded, Subject: core.Literal(r.name), Text: msg})
		}
	}
	return out
}
