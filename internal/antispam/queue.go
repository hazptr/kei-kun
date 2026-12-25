package antispam

import (
	"context"
	"log/slog"
	"time"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/discorderr"
)

// The action queue's sizes and budgets (docs/antispam.md#action-queue).
const (
	// actionWorkers is how many actions run at once.
	actionWorkers = 4
	// maxBanActions is how many of them may be bans. All bans of a server share one rate-limit
	// bucket, so in a raid every ban waits on it; one worker always stays free for timeouts,
	// deletes and the database work of members who aren't being banned.
	maxBanActions = actionWorkers - 1
	// actionQueueSize is how many actions wait, over all members. A ban or timeout holds a
	// claim (one per member and burst) and deletes come in batches, so at Discord's ban rate a
	// full queue is minutes of work; beyond it an action is dropped and its claim released.
	actionQueueSize = 1000
	// actionQueueBytes bounds the estimated bytes the waiting and running actions hold (ADR 0014
	// G9c): each closes over a whole message, so the count alone bounds no memory. Delete batches
	// are low priority: admitted only within half of the slots and of the bytes.
	actionQueueBytes = 512 << 20
	// actionTimeout bounds each action's Discord calls, from when a worker picks it up (time
	// spent queued costs none).
	actionTimeout = time.Minute
	// memberFetchTimeout bounds an action's fetch of an app owner the member cache lacks, cut from
	// its actionTimeout: a hung member route holds a worker this long, not the minute (ADR 0014 G2).
	memberFetchTimeout = 5 * time.Second
	// noticeCallTimeout bounds each Discord call of a honeypot notice item, like
	// memberFetchTimeout: in a raid the notice holds the worker the bans leave free for seconds,
	// not the action's minute (ADR 0021 §3).
	noticeCallTimeout = 5 * time.Second
	// bookkeepingTimeout bounds an action's database writes and alert, which run on their own
	// context: a ban that used up the action's time, or shutdown cancelling it, still gets its hit
	// row, case and alert.
	bookkeepingTimeout = 5 * time.Second
	// backlogDepth and backlogAge make health Degraded: this many actions queued, or the oldest
	// queued this long.
	backlogDepth = 500
	backlogAge   = 2 * time.Minute
)

// classBan is the class of actions that wait on the server's ban bucket.
const classBan actionq.Class = "ban"

// The action queue's routes (ADR 0014 G3): each groups the Discord calls that fail together, and
// every call is observed under its route (actionq.Observe).
const (
	routeBan      actionq.Route = "ban"      // AddBan, DeleteBan, a GetBan that failed (readBan)
	routeTimeout  actionq.Route = "timeout"  // UpdateMember
	routeMessages actionq.Route = "messages" // DeleteMessage, BulkDeleteMessages
	routeMember   actionq.Route = "member"   // GetMember
	routeNotice   actionq.Route = "notice"   // the honeypot notice's GetMessage(s), CreateMessage, UpdateMessage, DeleteMessage
)

// The actions' Item.Routes, one slice per combination, never written: what each action's outcome
// depends on, with member first when it has an app owner to fetch. A secondary call (a honeypot
// action's delete of an app's message, a duplicate run's deletes) is observed but not listed, so a
// failing delete route holds no ban or timeout.
//
//nolint:gochecknoglobals // shared by every item, never written
var (
	honeypotRoutes      = []actionq.Route{routeBan}
	honeypotFetchRoutes = []actionq.Route{routeMember, routeBan}
	dupRoutes           = []actionq.Route{routeTimeout}
	dupFetchRoutes      = []actionq.Route{routeMember, routeTimeout}
	deleteRoutes        = []actionq.Route{routeMessages}
	deleteFetchRoutes   = []actionq.Route{routeMember, routeMessages}
)

// routesFor is plain, or fetch when who is an app owner the action fetches (Unresolved).
func routesFor(who *sender, plain, fetch []actionq.Route) []actionq.Route {
	if who.Unresolved {
		return fetch
	}
	return plain
}

// actionPause pauses a route after 5 transient failures in a row within a minute of each other,
// for 5 s, doubling after each failed probe up to a minute (ADR 0014 G3).
func actionPause() actionq.PauseConfig {
	return actionq.PauseConfig{After: 5, Window: time.Minute, First: 5 * time.Second, Max: time.Minute}
}

// actionConfig is anti-spam's action queue, bounded at maxBytes estimated bytes, paused by
// global and per route on transient failures, and reporting the members of protected actions it
// dropped to report (nil: none). Its actions never expire (MaxAge 0, ADR 0014 G3 decision 5): a
// ban held while Discord fails is as right when it returns, and the bound already bounds memory.
func actionConfig(maxBytes int64, global actionq.GlobalLimit, report func(context.Context, actionq.DropReport)) actionq.Config {
	return actionq.Config{
		Workers: actionWorkers, MaxItems: actionQueueSize, Caps: map[actionq.Class]int{classBan: maxBanActions},
		Timeout: actionTimeout, Bookkeeping: bookkeepingTimeout, BacklogDepth: backlogDepth, BacklogAge: backlogAge,
		MaxBytes: maxBytes, Global: global, Report: report, Pause: actionPause(), MaxAge: 0,
	}
}

// newActionQueue returns anti-spam's action queue, bounded at maxBytes estimated bytes, paused
// by global and reporting dropped members to report (the module's reportDropped; nil: none).
func newActionQueue(now func() time.Time, maxBytes int64, global actionq.GlobalLimit,
	report func(context.Context, actionq.DropReport), log *slog.Logger,
) *actionq.Queue {
	return actionq.New(actionConfig(maxBytes, global, report), now, log)
}

// refused reports whether Discord definitely refused the call: a 4xx other than 429. Only then
// does an action keep its burst claim; anything else (rate limited, timed out, cancelled, a
// reset connection, a 5xx) may go through next time, so the claim is given back.
func refused(err error) bool {
	return discorderr.Classify(err).Kind == discorderr.Refused
}
