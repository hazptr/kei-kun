package github

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/github/internal/queries"
)

// What fixed replies store (ADR 0027 §5): github_mentions and github_fixes.

// fixState is how far a closing's row is.
type fixState string

const (
	fixWaiting   fixState = "waiting"
	fixPublished fixState = "published"
	fixClosed    fixState = "closed" // nothing is said about it
)

// fixReason is what a row says; "" while it waits, but for one withdrawn or several, which wait on.
type fixReason string

const (
	reasonOut        fixReason = "out"
	reasonRemoved    fixReason = "removed"
	reasonByHand     fixReason = "by_hand"
	reasonNotPlanned fixReason = "not_planned"
	reasonDuplicate  fixReason = "duplicate"
	reasonNoVersion  fixReason = "no_version"
	reasonWithdrawn  fixReason = "withdrawn"
	reasonSeveral    fixReason = "several" // more than one repository lists the package
)

// tellResult is what came of telling a channel.
type tellResult string

const (
	toldSent         tellResult = "sent"
	toldTrial        tellResult = "trial"
	toldGone         tellResult = "gone"
	toldLocked       tellResult = "locked"
	toldNoPermission tellResult = "no_permission"
	toldFailed       tellResult = "failed"
)

// fixPackage is a package that decided a fix, as github_fixes.packages holds it.
type fixPackage struct {
	URL     string              `json:"url"`
	Pkg     string              `json:"pkg"`
	Name    string              `json:"name"`
	Version string              `json:"version"`
	Code    int64               `json:"code"`
	Kind    extindex.ChangeKind `json:"kind"`
}

// fix is a closing some channel waits for.
type fix struct {
	refKey
	closed    time.Time
	state     fixState
	reason    fixReason
	packages  []fixPackage
	after     int64     // the last change set checked
	passed    []string  // extension repositories with a publish after the closing
	published time.Time // when the deciding set was logged; zero while waiting
	decided   time.Time // zero while waiting
	// title, form and labels are the issue's.
	title, form string
	labels      []string
}

// dueMention is a mention to tell: channel waits to hear about its fix.
type dueMention struct {
	fix
	repoName string // as shown and linked
	channel  snowflake.ID
	pinged   []snowflake.ID // whom messages in other channels pinged about this closing
	nonce    string         // the message it is being sent in; "" none
	// message is the newest one naming the issue that still does, asker whom the newest of them with
	// one still in the server says to ping (0 none), at askedAt: read before a send (stillAsked).
	message snowflake.ID
	asker   snowflake.ID
	askedAt time.Time
}

// ask is a message naming an issue in a channel that waits for it.
type ask struct {
	ref     refKey
	message snowflake.ID
	hint    bool         // the bot's own hint
	asker   snowflake.ID // whom it says to ping; 0 nobody
	at      time.Time
}

func decodePackages(raw []byte) ([]fixPackage, error) {
	var out []fixPackage
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode packages: %w", err)
	}
	return out, nil
}

// storeMention stores j's mention of ref; false when the item isn't one to wait for.
func storeMention(ctx context.Context, q queries.DBTX, guild snowflake.ID, j *mentionJob, ref refKey) (bool, error) {
	var asker *int64
	if j.asker != 0 {
		id := db.ID64(j.asker)
		asker = &id
	}
	n, err := queries.New().AddMention(ctx, q, queries.AddMentionParams{
		GuildID: db.ID64(guild), Repo: ref.repo, Number: clamp32(ref.number), ChannelID: db.ID64(j.channel),
		MessageID: db.ID64(j.message), AskerID: asker, At: j.at, Cutoff: j.at.Add(-fixWindow),
	})
	if err != nil {
		return false, fmt.Errorf("store mention of %s#%d: %w", ref.repo, ref.number, err)
	}
	if n == 0 {
		return false, nil
	}
	if err := queries.New().TrimAsks(ctx, q, queries.TrimAsksParams{
		GuildID: db.ID64(guild), Repo: ref.repo, Number: clamp32(ref.number), ChannelID: db.ID64(j.channel), Keep: maxAsks,
	}); err != nil {
		return false, fmt.Errorf("trim mentions of %s#%d: %w", ref.repo, ref.number, err)
	}
	return true, nil
}

// listAsks are the messages naming refs in ch, the newest first.
func listAsks(ctx context.Context, q queries.DBTX, guild, ch snowflake.ID, refs []refKey) ([]ask, error) {
	repos, numbers := refArrays(refs)
	rows, err := queries.New().ListAsks(ctx, q, queries.ListAsksParams{
		GuildID: db.ID64(guild), ChannelID: db.ID64(ch), Repos: repos, Numbers: numbers,
	})
	if err != nil {
		return nil, fmt.Errorf("list who asked in %d: %w", ch, err)
	}
	out := make([]ask, len(rows))
	for i := range rows {
		r := &rows[i]
		out[i] = ask{ref: refKey{r.Repo, int(r.Number)}, message: db.FromDB(r.MessageID), hint: r.Hint, at: r.AskedAt}
		if r.AskerID != nil {
			out[i].asker = db.FromDB(*r.AskerID)
		}
	}
	return out, nil
}

// deleteAsks forgets asks of ch.
func deleteAsks(ctx context.Context, q queries.DBTX, guild, ch snowflake.ID, asks []ask) error {
	if len(asks) == 0 {
		return nil
	}
	refs, messages := make([]refKey, len(asks)), make([]int64, len(asks))
	for i := range asks {
		refs[i], messages[i] = asks[i].ref, db.ID64(asks[i].message)
	}
	repos, numbers := refArrays(refs)
	if err := queries.New().DeleteAsks(ctx, q, queries.DeleteAsksParams{
		GuildID: db.ID64(guild), ChannelID: db.ID64(ch), Repos: repos, Numbers: numbers, Messages: messages,
	}); err != nil {
		return fmt.Errorf("forget deleted messages in %d: %w", ch, err)
	}
	return nil
}

// refArrays are refs as queries take them.
func refArrays(refs []refKey) (repos []string, numbers []int32) {
	repos, numbers = make([]string, len(refs)), make([]int32, len(refs))
	for i, r := range refs {
		repos[i], numbers[i] = r.repo, clamp32(r.number)
	}
	return repos, numbers
}

// storeHintMentions stores the issues hint shows in thread, where the thread doesn't wait for them
// yet.
func storeHintMentions(ctx context.Context, q queries.DBTX, guild, thread, hint snowflake.ID, at time.Time, refs []refKey) error {
	repos, numbers := refArrays(refs)
	if err := queries.New().AddHintMentions(ctx, q, queries.AddHintMentionsParams{
		GuildID: db.ID64(guild), ChannelID: db.ID64(thread), HintID: db.ID64(hint), At: at, Repos: repos, Numbers: numbers,
	}); err != nil {
		return fmt.Errorf("store hint mentions: %w", err)
	}
	return nil
}

// deleteHintMentions deletes the mentions hint made, but where someone named the issue too.
func deleteHintMentions(ctx context.Context, q queries.DBTX, guild, hint snowflake.ID) error {
	if err := queries.New().DeleteHintMentions(ctx, q, queries.DeleteHintMentionsParams{GuildID: db.ID64(guild), HintID: db.ID64(hint)}); err != nil {
		return fmt.Errorf("delete hint mentions: %w", err)
	}
	return nil
}

// dropFixes deletes every mention and fix, of repo alone when it is set.
func dropFixes(ctx context.Context, q queries.DBTX, guild snowflake.ID, repo string) (int64, error) {
	var only *string
	if repo != "" {
		only = &repo
	}
	n, err := queries.New().DeleteMentions(ctx, q, queries.DeleteMentionsParams{GuildID: db.ID64(guild), Repo: only})
	if err != nil {
		return 0, fmt.Errorf("delete mentions: %w", err)
	}
	if _, err = queries.New().DeleteFixes(ctx, q, queries.DeleteFixesParams{GuildID: db.ID64(guild), Repo: only}); err != nil {
		return 0, fmt.Errorf("delete fixes: %w", err)
	}
	return n, nil
}

// dropStaleFixes deletes the rows whose issue isn't closed as they say any more.
func dropStaleFixes(ctx context.Context, q queries.DBTX, guild snowflake.ID) error {
	if _, err := queries.New().DropStaleFixes(ctx, q, db.ID64(guild)); err != nil {
		return fmt.Errorf("drop stale fixes: %w", err)
	}
	return nil
}

func deleteFix(ctx context.Context, q queries.DBTX, guild snowflake.ID, ref refKey) error {
	if err := queries.New().DeleteFix(ctx, q, queries.DeleteFixParams{GuildID: db.ID64(guild), Repo: ref.repo, Number: clamp32(ref.number)}); err != nil {
		return fmt.Errorf("delete fix %s#%d: %w", ref.repo, ref.number, err)
	}
	return nil
}

// liveFixes are the rows still to be decided, or decided after cutoff and maybe still to be told.
func liveFixes(ctx context.Context, q queries.DBTX, guild snowflake.ID, cutoff time.Time) ([]fix, error) {
	rows, err := queries.New().LiveFixes(ctx, q, queries.LiveFixesParams{GuildID: db.ID64(guild), Cutoff: cutoff})
	if err != nil {
		return nil, fmt.Errorf("list fixes: %w", err)
	}
	out := make([]fix, len(rows))
	for i := range rows {
		r := &rows[i]
		pkgs, err := decodePackages(r.Packages)
		if err != nil {
			return nil, fmt.Errorf("fix %s#%d: %w", r.Repo, r.Number, err)
		}
		out[i] = fix{
			refKey: refKey{r.Repo, int(r.Number)}, closed: r.ClosedAt, state: fixState(r.State), reason: fixReason(r.Reason),
			packages: pkgs, after: r.AfterChange, passed: r.Passed, published: orZero(r.PublishedAt), decided: orZero(r.DecidedAt),
			title: r.Title, form: r.FormValue, labels: r.Labels,
		}
	}
	return out, nil
}

// closing is a closed issue without a row that some channel waits for.
type closing struct {
	refKey
	reason string // GitHub's state_reason
	labels []string
	closed time.Time
}

func newClosings(ctx context.Context, q queries.DBTX, guild snowflake.ID, repos []string, cutoff time.Time) ([]closing, error) {
	rows, err := queries.New().NewClosings(ctx, q, queries.NewClosingsParams{GuildID: db.ID64(guild), Repos: repos, Cutoff: cutoff})
	if err != nil {
		return nil, fmt.Errorf("list closed issues: %w", err)
	}
	out := make([]closing, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		out = append(out, closing{refKey{r.Repo, int(r.Number)}, r.StateReason, r.Labels, orZero(r.ClosedAt)})
	}
	return out, nil
}

// addFix stores f, a closing's new row.
func addFix(ctx context.Context, q queries.DBTX, guild snowflake.ID, f *fix) error {
	if err := queries.New().AddFix(ctx, q, queries.AddFixParams{
		GuildID: db.ID64(guild), Repo: f.repo, Number: clamp32(f.number), ClosedAt: f.closed, State: string(f.state),
		Reason: string(f.reason), AfterChange: f.after, DecidedAt: orNil(f.decided),
	}); err != nil {
		return fmt.Errorf("store fix %s#%d: %w", f.repo, f.number, err)
	}
	return nil
}

// updateFix writes f while its row is about the same closing.
func updateFix(ctx context.Context, q queries.DBTX, guild snowflake.ID, f *fix) error {
	raw, err := json.Marshal(append([]fixPackage{}, f.packages...)) // [] for none, as below
	if err != nil {
		return fmt.Errorf("encode packages: %w", err)
	}
	if err := queries.New().UpdateFix(ctx, q, queries.UpdateFixParams{
		GuildID: db.ID64(guild), Repo: f.repo, Number: clamp32(f.number), ClosedAt: f.closed, State: string(f.state),
		Reason: string(f.reason), Packages: raw, AfterChange: f.after, Passed: append([]string{}, f.passed...),
		PublishedAt: orNil(f.published), DecidedAt: orNil(f.decided),
	}); err != nil {
		return fmt.Errorf("update fix %s#%d: %w", f.repo, f.number, err)
	}
	return nil
}

// tidyFixes settles and forgets what its time is over for: rows waiting since cutoffs of fixWindow,
// mentions due for longer than tellWindow, and rows and mentions past what is kept.
func tidyFixes(ctx context.Context, q queries.DBTX, guild snowflake.ID, now time.Time) error {
	id := db.ID64(guild)
	if _, err := queries.New().GiveUpFixes(ctx, q, queries.GiveUpFixesParams{GuildID: id, Now: now, Cutoff: now.Add(-fixWindow)}); err != nil {
		return fmt.Errorf("give up fixes: %w", err)
	}
	if _, err := queries.New().ExpireMentions(ctx, q, queries.ExpireMentionsParams{GuildID: id, Now: now, Cutoff: now.Add(-tellWindow)}); err != nil {
		return fmt.Errorf("expire mentions: %w", err)
	}
	if _, err := queries.New().PurgeFixes(ctx, q, queries.PurgeFixesParams{GuildID: id, Cutoff: now.Add(-fixKeep)}); err != nil {
		return fmt.Errorf("purge fixes: %w", err)
	}
	if err := queries.New().PurgeAskers(ctx, q, queries.PurgeAskersParams{GuildID: id, Cutoff: now.Add(-fixKeep)}); err != nil {
		return fmt.Errorf("purge askers: %w", err)
	}
	if _, err := queries.New().PurgeMentions(ctx, q, queries.PurgeMentionsParams{GuildID: id, Cutoff: now.Add(-fixKeep), Keep: maxMentions}); err != nil {
		return fmt.Errorf("purge mentions: %w", err)
	}
	return nil
}

// dueMentions are the mentions of repos to tell, decided after cutoff, the longest waiting first.
func dueMentions(ctx context.Context, q queries.DBTX, guild snowflake.ID, repos []string, cutoff time.Time) ([]dueMention, error) {
	rows, err := queries.New().DueMentions(ctx, q, queries.DueMentionsParams{GuildID: db.ID64(guild), Repos: repos, Cutoff: cutoff})
	if err != nil {
		return nil, fmt.Errorf("list due mentions: %w", err)
	}
	out := make([]dueMention, len(rows))
	for i := range rows {
		r := &rows[i]
		pkgs, err := decodePackages(r.Packages)
		if err != nil {
			return nil, fmt.Errorf("fix %s#%d: %w", r.Repo, r.Number, err)
		}
		out[i] = dueMention{
			fix: fix{
				refKey: refKey{r.Repo, int(r.Number)}, closed: r.ClosedAt, state: fixPublished, reason: fixReason(r.Reason),
				packages: pkgs, after: r.AfterChange, passed: r.Passed, published: orZero(r.PublishedAt), decided: orZero(r.DecidedAt),
				title: r.Title, labels: r.Labels,
			},
			repoName: displayName(r.Repo, r.FullName), channel: db.FromDB(r.ChannelID),
		}
		for _, id := range r.Pinged {
			out[i].pinged = append(out[i].pinged, db.FromDB(id))
		}
		if r.Nonce != nil {
			out[i].nonce = *r.Nonce
		}
	}
	return out, nil
}

// recentlyTold are the channels sent a fixed reply after cutoff.
func recentlyTold(ctx context.Context, q queries.DBTX, guild snowflake.ID, cutoff time.Time) (map[snowflake.ID]bool, error) {
	ids, err := queries.New().RecentlyTold(ctx, q, queries.RecentlyToldParams{GuildID: db.ID64(guild), Cutoff: cutoff})
	if err != nil {
		return nil, fmt.Errorf("list channels told: %w", err)
	}
	out := make(map[snowflake.ID]bool, len(ids))
	for _, id := range ids {
		out[db.FromDB(id)] = true
	}
	return out, nil
}

// refsOf are the issues of ms.
func refsOf(ms []dueMention) []refKey {
	out := make([]refKey, len(ms))
	for i := range ms {
		out[i] = ms[i].refKey
	}
	return out
}

// markSending stores that the message with nonce is about to be sent in ch for ms.
func markSending(ctx context.Context, q queries.DBTX, guild, ch snowflake.ID, nonce string, ms []dueMention) error {
	repos, numbers := refArrays(refsOf(ms))
	if err := queries.New().MarkSending(ctx, q, queries.MarkSendingParams{
		GuildID: db.ID64(guild), ChannelID: db.ID64(ch), Repos: repos, Numbers: numbers, Nonce: nonce,
	}); err != nil {
		return fmt.Errorf("store nonce: %w", err)
	}
	return nil
}

// tellMentions records what came of telling ch about ms, and who of pinged it pinged.
func tellMentions(ctx context.Context, q queries.DBTX, guild, ch snowflake.ID, ms []dueMention, result tellResult,
	pinged []snowflake.ID, now time.Time,
) error {
	repos, numbers := refArrays(refsOf(ms))
	closings, pings := make([]time.Time, len(ms)), make([]int64, len(ms))
	for i := range ms {
		closings[i] = ms[i].closed
		if slices.Contains(pinged, ms[i].asker) {
			pings[i] = db.ID64(ms[i].asker)
		}
	}
	if err := queries.New().TellMentions(ctx, q, queries.TellMentionsParams{
		GuildID: db.ID64(guild), ChannelID: db.ID64(ch), Repos: repos, Numbers: numbers, Closings: closings, Pinged: pings,
		Now: now, Result: string(result),
	}); err != nil {
		return fmt.Errorf("record fixed reply in %d: %w", ch, err)
	}
	return nil
}

func countWaitingFixes(ctx context.Context, q queries.DBTX, guild snowflake.ID) (int, error) {
	n, err := queries.New().CountWaitingFixes(ctx, q, db.ID64(guild))
	if err != nil {
		return 0, fmt.Errorf("count waiting fixes: %w", err)
	}
	return int(n), nil
}

// closedFix is a row of the Fixes page.
type closedFix struct {
	id        int64
	ref       refKey
	repoName  string
	title     string
	reason    fixReason
	packages  []fixPackage
	closed    time.Time
	published time.Time // zero while it waits
}

// fixCursor is a position in the Fixes page's order.
type fixCursor struct {
	At time.Time `json:"at"`
	ID int64     `json:"id"`
}

// fixPage are at most limit rows after before (nil: from the start) with the reason status ("" those that
// wait, nil any), the newest closing first.
func fixPage(ctx context.Context, q queries.DBTX, guild snowflake.ID, status *string, before *fixCursor, limit int) ([]closedFix, error) {
	arg := queries.FixPageParams{GuildID: db.ID64(guild), Status: status, MaxRows: clamp32(limit)}
	if before != nil {
		arg.BeforeAt, arg.BeforeID = &before.At, before.ID
	}
	rows, err := queries.New().FixPage(ctx, q, arg)
	if err != nil {
		return nil, fmt.Errorf("list fixes: %w", err)
	}
	out := make([]closedFix, len(rows))
	for i := range rows {
		r := &rows[i]
		pkgs, err := decodePackages(r.Packages)
		if err != nil {
			return nil, fmt.Errorf("fix %s#%d: %w", r.Repo, r.Number, err)
		}
		out[i] = closedFix{
			id: r.ID, ref: refKey{r.Repo, int(r.Number)}, repoName: displayName(r.Repo, r.FullName), title: r.Title,
			reason: fixReason(r.Reason), packages: pkgs, closed: r.ClosedAt, published: orZero(r.PublishedAt),
		}
	}
	return out, nil
}

// fixMentions are the channels of each of the fixes ids, at most most each.
func fixMentions(ctx context.Context, q queries.DBTX, guild snowflake.ID, ids []int64, most int) ([]queries.FixMentionsRow, error) {
	rows, err := queries.New().FixMentions(ctx, q, queries.FixMentionsParams{GuildID: db.ID64(guild), Ids: ids, MaxChannels: clamp32(most)})
	if err != nil {
		return nil, fmt.Errorf("list fix mentions: %w", err)
	}
	return rows, nil
}

// orZero is *t, the zero time for nil; orNil the reverse.
func orZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func orNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
