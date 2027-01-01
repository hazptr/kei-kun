// Package filing files GitHub issues from Discord as the project's own GitHub account (ADR 0026):
// connecting the account and its repositories, keeping them checked, reading their issue forms,
// asking a member a form's questions in Discord, and sending the issue. It is part of the github
// module, which gives it its commands, jobs, health and dashboard routes.
package filing

import (
	"context"
	"errors"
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

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/secrets"
)

// The secrets' names: the token in use, and one being revoked.
const (
	secretToken = "github.filing"     //nolint:gosec // a name, not a credential
	secretOld   = "github.filing_old" //nolint:gosec // a name, not a credential
)

const (
	// checkEvery is how often the account and its targets are read, formsEvery how often the forms.
	checkEvery = time.Hour
	formsEvery = 10 * time.Minute
	// retryEvery is when a read GitHub didn't answer is tried again.
	retryEvery = 5 * time.Minute
	// callTimeout bounds one step of the job.
	callTimeout = 5 * time.Minute
)

// The capabilities of ADR 0026 §12.
const (
	// CapConnect connects the account and chooses its repositories: Administrators, until granted.
	CapConnect core.CapID = "github.connect"
	// CapFiling reads what members filed, acts on it and blocks members.
	CapFiling core.CapID = "github.filing"
)

// Capabilities are filing's capabilities, declared by the github module.
func Capabilities() []core.Capability {
	return []core.Capability{
		{ID: CapConnect, Label: msgCapConnect(), Help: msgCapConnectHelp(), Dangerous: true},
		{ID: CapFiling, Label: msgCapFiling(), Help: msgCapFilingHelp(), Default: core.Grant{Groups: []core.GroupID{core.GroupStaff}}, Sensitive: true},
	}
}

// The scopes of who may file (ADR 0026 §8), edited with the filing group.
const (
	// ScopeTrusted files past the limits of one member. It doesn't decide who may file.
	ScopeTrusted core.ScopeID = "github.filing_trusted"
	// ScopeOnly is who may file in the mode trusted; nobody by default.
	ScopeOnly core.ScopeID = "github.filing_only"
)

// Scopes are filing's scopes, declared by the github module.
func Scopes() []core.Scope {
	return []core.Scope{
		{
			ID: ScopeTrusted, Label: msgScopeTrusted(), Help: msgScopeTrustedHelp(), Search: msgScopeTrustedSearch(), Default: []core.GroupID{core.GroupStaff},
			Editor: capForms,
		},
		{ID: ScopeOnly, Label: msgScopeOnly(), Help: msgScopeOnlyHelp(), Search: msgScopeOnlySearch(), Editor: capForms},
	}
}

// poster queues the mod-log notices (logpost.Poster).
type poster interface {
	Enqueue(ctx context.Context, channelID snowflake.ID, post logpost.Post)
}

// locales picks each output's printer (i18n.Locales).
type locales interface {
	ForServer() *i18n.Printer
	ForRequest(r *http.Request) *i18n.Printer
	ForInteraction(i discord.Interaction) *i18n.Printer
	Descriptions(m core.Msg) map[discord.Locale]string
}

// accessChecker says who is in a scope (access.Service).
type accessChecker interface {
	In(m core.Member, s core.ScopeID) bool
}

// caches are the gateway caches (the client's).
type caches interface {
	core.MemberCache
	pickers.ChannelCache
}

// dmSender sends members their DMs (cases.Service).
type dmSender interface {
	TryDM(ctx context.Context, userID snowflake.ID, class cases.DMClass, embed discord.Embed, nonce string) (dm cases.DM, refused bool)
}

// discordREST edits the answer to an interaction, reads a member and posts the button (the client's
// Rest).
type discordREST interface {
	GetMember(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error)
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
	UpdateInteractionResponse(applicationID snowflake.ID, token string, mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error)
}

// Duplicate is an issue that may be about the same.
type Duplicate struct {
	Number int
	Title  string
	Closed bool
	Reason string // GitHub's state_reason of a closed one; "" unknown
}

// Look is what likely duplicates are looked for by.
type Look struct {
	Repo  int64
	Title string
	Body  string // as it would be filed; "" when it can't be written
	Pkg   string // the extension it is about, whatever Title and Body name; "" unknown
	// ClosedAfter is since when closed ones count; nil for open ones only.
	ClosedAfter *time.Time
	Limit       int
}

// Index finds likely duplicates among the issues the bot indexes (the github module's).
type Index interface {
	// Similar are the repository's issues that l may repeat, the best first: those whose title shares words
	// with l's and open ones about the same extension, closed ones last. searched is false when the repository
	// can't be searched.
	Similar(ctx context.Context, q db.DBTX, l *Look) (found []Duplicate, searched bool, err error)
	// Extension is the name of the one extension the repository's form fields name in l's body, when l's title
	// doesn't name it; "" otherwise, and where the repository can't be searched or its issues aren't tied to
	// extensions.
	Extension(ctx context.Context, q db.DBTX, l *Look) (string, error)
	// Fields are which of a form's headings the repository's settings name for the extension and for its
	// language; -1 for none, and where its issues aren't tied to extensions.
	Fields(ctx context.Context, q db.DBTX, repo int64, headings []string) (extension, language int, err error)
	// Unsearched is why repository repo can't be searched; the zero Msg when it can.
	Unsearched(ctx context.Context, q db.DBTX, repo int64) (core.Msg, error)
}

// extensions is the extension index (extindex.Service).
type extensions interface {
	Configured() (n int, valid bool)
	Filter() extindex.Filter
	Search(ctx context.Context, q db.DBTX, in extindex.SearchQuery) ([]extindex.Found, error)
	Exact(ctx context.Context, q db.DBTX, in extindex.ExactQuery) ([]extindex.Found, error)
	Row(ctx context.Context, q db.DBTX, id int64, f extindex.Filter) (extindex.Found, bool, error)
}

// peopleResolver names people for the dashboard (people.Resolver).
type peopleResolver interface {
	Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person
}

// Deps are what the service is built over.
type Deps struct {
	Pool    *pgxpool.Pool
	GuildID snowflake.ID
	// Settings is the filing group; nil while the stored one is invalid (Problems), which leaves
	// only the forms' switches out of use.
	Settings core.Source[Settings]
	Problems []core.Problem
	Shared   core.Source[core.Shared]
	Secrets  *secrets.Store
	Client   *Client
	Avatars  ghhttp.Doer // NewAvatarClient's
	// IndexToken is GITHUB_TOKEN, refused as the account's token; "" none.
	IndexToken string
	Posts      poster
	Locales    locales
	People     peopleResolver
	Access     accessChecker
	Caches     caches
	DMs        dmSender
	REST       discordREST
	Index      Index
	Extensions extensions
	Now        func() time.Time
	Log        *slog.Logger
}

// Service is filing's half of the github module.
type Service struct {
	Deps
	indexToken secrets.Value

	// changing holds one token while a request changes the connection or a check of it runs;
	// reading one while the forms are read.
	changing chan struct{}
	reading  chan struct{}
	wake     core.Wake                                                   // the job's
	bound    func(context.Context) (context.Context, context.CancelFunc) // db.Bound; tests of a queue on the lock have none
	// submitted wakes the send job.
	submitted core.Wake
	// readForms asks the job for the forms now, whenever they were read last.
	readForms atomic.Bool

	mu    sync.Mutex
	forms []parsed // the stored forms, read; by target and file
	// failing is why GitHub hasn't been read for failures checks in a row.
	failing  error
	failures int
	// reads are the targets whose forms couldn't be read last time, by repository ID.
	reads failures
	// silent are the targets GitHub doesn't answer for, by repository ID, while it answers otherwise.
	silent failures
	// held is what kept the whole queue waiting last, until then.
	held heldError
	// cards are the messages that show what becomes of a filing, by its number.
	cards map[int64]*card

	// inShadow: the module runs in Shadow, set before it starts: nothing is written to Discord, nor to an
	// issue on GitHub.
	inShadow bool
}

// New returns the service.
func New(d Deps) *Service {
	s := &Service{
		Deps: d, bound: db.Bound, changing: make(chan struct{}, 1), reading: make(chan struct{}, 1), wake: core.NewWake(),
		submitted: core.NewWake(), cards: map[int64]*card{},
	}
	s.indexToken, s.IndexToken = secrets.NewValue(d.IndexToken), ""
	return s
}

// EnterShadow has the service change nothing on Discord and no issue. Called once, before it runs.
func (s *Service) EnterShadow() { s.inShadow = true }

// Job is filing's background job: the account and target checks, the forms, the expiry notices and
// a token's revocation, and dropping what isn't kept. It needs no GITHUB_TOKEN and runs in Shadow too.
func (s *Service) Job() core.Job { return core.Job{Name: "filing", Run: s.run} }

// kick wakes the job.
func (s *Service) kick() { s.wake.Signal() }

// hold takes turn, one of the service's one-token channels, and returns what gives it back.
func hold(ctx context.Context, turn chan struct{}) (release func(), err error) {
	select {
	case turn <- struct{}{}:
		return func() { <-turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err() //nolint:wrapcheck // the caller's own
	}
}

// schedule is when the job's work is due; the job's only.
type schedule struct {
	connection time.Time // the connectedAt it is for
	drop       time.Time
	check      time.Time
	forms      time.Time
	revoke     time.Time
	revoking   time.Time // the start of the revocation revoke is for
	revokeWait time.Duration
}

func (s *Service) run(ctx context.Context) error {
	if err := s.parseForms(ctx); err != nil {
		return err
	}
	var due schedule
	return core.Loop(ctx, s.wake, func(ctx context.Context) (time.Duration, error) {
		next, err := s.step(ctx, &due)
		return max(next.Sub(s.Now()), time.Second), err
	})
}

// step does what is due and returns when to come back. An error is the database's.
func (s *Service) step(ctx context.Context, due *schedule) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	next := s.Now().Add(checkEvery)
	if err := s.dropOld(ctx, due); err != nil {
		return time.Time{}, err
	}
	running, err := s.revokeStep(ctx, due)
	if err != nil {
		return time.Time{}, err
	}
	if running {
		next = earlier(next, due.revoke)
	}
	a, ok, err := readAccount(ctx, s.Pool, s.GuildID)
	if err != nil || !ok {
		return next, err
	}
	if err := s.checkStep(ctx, &a, due); err != nil {
		return time.Time{}, err
	}
	if a.state != StateOK {
		return earlier(next, due.check), nil
	}
	if err := s.noticeExpiry(ctx, &a); err != nil {
		return time.Time{}, err
	}
	if err := s.formsStep(ctx, &a, due); err != nil {
		return time.Time{}, err
	}
	return earlier(next, earlier(due.forms, due.check)), nil
}

// dropOld drops the texts, drafts and blocks that aren't kept longer. It is here and not in the send job, as
// that one doesn't run in Shadow.
func (s *Service) dropOld(ctx context.Context, due *schedule) error {
	now := s.stamp()
	if now.Before(due.drop) {
		return nil
	}
	if err := dropBodies(ctx, s.Pool, s.GuildID, now.Add(-bodyFor)); err != nil {
		return err
	}
	if err := purgeDrafts(ctx, s.Pool, s.GuildID, now.Add(-draftFor)); err != nil {
		return err
	}
	if err := purgeBlocks(ctx, s.Pool, s.GuildID, now); err != nil {
		return err
	}
	due.drop = now.Add(checkEvery)
	return nil
}

// checkStep reads the account and its targets when that is due.
func (s *Service) checkStep(ctx context.Context, a *account, due *schedule) error {
	if !a.connectedAt.Equal(due.connection) {
		due.connection, due.check, due.forms = a.connectedAt, a.checkedAt.Add(checkEvery), time.Time{}
		// After a start with another Discord token the stored one no longer opens.
		if _, err := s.token(ctx, a); err != nil && !isUnreadable(err) {
			return err
		}
	}
	if s.Now().Before(due.check) {
		return nil
	}
	next, err := s.recheck(ctx, a)
	due.check = next
	return err
}

// formsStep reads the forms when that is due. A refused token has the account checked at once.
func (s *Service) formsStep(ctx context.Context, a *account, due *schedule) error {
	if s.readForms.Swap(false) {
		due.forms = time.Time{}
	}
	if s.Now().Before(due.forms) {
		return nil
	}
	err := s.syncForms(ctx, a)
	due.forms = s.Now().Add(formsEvery)
	switch {
	case err == nil:
	case errors.Is(err, errRejected):
		due.check = s.Now()
	case isGitHub(err):
		s.Log.WarnContext(ctx, "read issue forms", slog.Any("err", err))
		if le, ok := errors.AsType[*limitError](err); ok {
			due.forms = le.until
		}
	case isUnreadable(err): // the check says so
		due.check = s.Now()
	default:
		return err
	}
	return nil
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// isGitHub reports whether err is GitHub's answer or its absence, rather than the database's.
func isGitHub(err error) bool {
	_, limited := errors.AsType[*limitError](err)
	return limited || isUnexpected(err) || errors.Is(err, errConnect) || errors.Is(err, errTimeout) ||
		errors.Is(err, errResponse) || errors.Is(err, context.DeadlineExceeded)
}

// isRepository reports whether err, of a read of one repository, is that one's alone: GitHub answered,
// so the connection, the token and the limits are fine.
func isRepository(err error) bool { return isUnexpected(err) || errors.Is(err, errResponse) }

// isUnreadable reports whether err is a stored token that no longer opens.
func isUnreadable(err error) bool {
	return errors.Is(err, secrets.ErrOtherKey) || errors.Is(err, secrets.ErrDamaged) || errors.Is(err, secrets.ErrNotFound)
}

// token is the stored token of connection a. One that no longer opens puts the account in state
// unreadable, once with a mod-log post.
func (s *Service) token(ctx context.Context, a *account) (secrets.Value, error) {
	v, err := s.Secrets.Get(ctx, s.Pool, secretToken)
	if err == nil || !isUnreadable(err) {
		return v, err
	}
	changed, serr := setAccountState(ctx, s.Pool, s.GuildID, a.connectedAt, StateUnreadable, s.stamp())
	if serr != nil {
		return secrets.Value{}, serr
	}
	a.state = StateUnreadable
	if changed {
		s.Log.ErrorContext(ctx, "stored github token unreadable", slog.String("login", a.login), slog.Any("err", err))
		s.post(ctx, msgPostUnreadable(discordfmt.Escape(a.login)))
	}
	return secrets.Value{}, err
}

// stamp is now as the database keeps it.
func (s *Service) stamp() time.Time { return s.Now().UTC().Truncate(time.Microsecond) }

// inTx runs fn in a transaction on the service's pool.
func (s *Service) inTx(ctx context.Context, fn func(q db.DBTX) error) error {
	return db.InTx(ctx, s.Pool, func(tx pgx.Tx) error { return fn(tx) })
}
