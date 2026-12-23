package mod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/mod/internal/queries"
)

// The channel actions' rows (mod_channel_actions, ADR 0025 §4).

// channelAction is a row: what a moderator did to a channel, and what came of it.
type channelAction struct {
	id         int64
	channel    snowflake.ID // 0 for a lockdown, which has none
	action     string
	moderator  snowflake.ID
	source     string
	reason     string // a lock's; "" for none
	state      string
	endsAt     *time.Time // a lock's end; nil for none
	details    actionDetails
	createdAt  time.Time
	finishedAt *time.Time
}

// actionDetails is a row's details column.
type actionDetails struct {
	Name    string       `json:"name,omitempty"`    // the channel's name then
	Parent  snowflake.ID `json:"parent,omitempty"`  // a thread's parent
	Private bool         `json:"private,omitempty"` // the thread is a private one
	Cause   string       `json:"cause,omitempty"`   // why it stopped or failed: a failCause
	Unclear bool         `json:"unclear,omitempty"` // Discord gave no clear answer: more may have happened
	Delay   *int         `json:"delay,omitempty"`   // a slowmode's delay, in seconds
	Purge   *purgeRecord `json:"purge,omitempty"`
	// Kept is how many permissions a lock or unlock left as someone else changed them.
	Kept int `json:"kept,omitempty"`
	// EndChanged: a lock that only gave the one being made another end.
	EndChanged bool `json:"endChanged,omitempty"`
	// Again: a lock of a channel that was locked already.
	Again bool `json:"again,omitempty"`
	// Lockdown is a lockdown's, or its end's.
	Lockdown *lockdownRecord `json:"lockdown,omitempty"`
	// Failing: the mod log was told that a lockdown's work, or its end's, keeps failing.
	Failing bool `json:"failing,omitempty"`
}

// lockdownRecord is what a lockdown or its end does to the server's channels.
type lockdownRecord struct {
	Channels int `json:"channels"` // that it locks or unlocks
	// Counted: Done and Failed are known. A lockdown goes on after that.
	Counted bool `json:"counted,omitempty"`
	Done    int  `json:"done,omitempty"`   // the channels locked or unlocked
	Failed  int  `json:"failed,omitempty"` // those that couldn't be locked
	// Of is the lockdown an end is of.
	Of int64 `json:"of,omitempty"`
}

// whole reports whether a is about the whole server: a lockdown, or the end of one.
func (a *channelAction) whole() bool {
	return a.action == ActionLockdown || a.action == ActionLockdownEnd
}

// purgeRecord is what a purge was asked, and what it did.
type purgeRecord struct {
	Asked   int          `json:"asked"`   // the messages it picked
	Deleted int          `json:"deleted"` // of them, those Discord confirmed as deleted
	Scanned int          `json:"scanned"`
	Kept    string       `json:"kept,omitempty"`
	Oldest  snowflake.ID `json:"oldest"` // of the messages picked
	Newest  snowflake.ID `json:"newest"` // of the messages picked
	Filters purgeQuery   `json:"filters"`
}

// insertAction records a as running and returns its ID.
func insertAction(ctx context.Context, q db.DBTX, guild snowflake.ID, a channelAction) (int64, error) {
	details, err := json.Marshal(a.details)
	if err != nil {
		return 0, fmt.Errorf("details: %w", err)
	}
	id, err := queries.New().InsertChannelAction(ctx, q, queries.InsertChannelActionParams{
		GuildID: db.ID64(guild), ChannelID: db.ID64(a.channel), Action: a.action, ModeratorID: db.ID64(a.moderator),
		Source: a.source, Reason: a.reason, EndsAt: a.endsAt, Details: details, CreatedAt: a.createdAt,
	})
	if err != nil {
		return 0, fmt.Errorf("insert channel action: %w", err)
	}
	return id, nil
}

// errNotRunning is the end of an action that had one already.
var errNotRunning = errors.New("channel action not running")

// finishAction gives a running row its state, details and end.
func finishAction(ctx context.Context, q db.DBTX, a channelAction, at time.Time) error {
	details, err := json.Marshal(a.details)
	if err != nil {
		return fmt.Errorf("details: %w", err)
	}
	n, err := queries.New().FinishChannelAction(ctx, q, queries.FinishChannelActionParams{
		ID: a.id, State: a.state, Details: details, FinishedAt: at,
	})
	if err != nil {
		return fmt.Errorf("finish channel action %d: %w", a.id, err)
	}
	if n == 0 {
		return fmt.Errorf("finish channel action %d: %w", a.id, errNotRunning)
	}
	return nil
}

// interruptActions ends the purges and slowmodes begun before started and still running.
func interruptActions(ctx context.Context, q db.DBTX, guild snowflake.ID, started, at time.Time) ([]channelAction, error) {
	rows, err := queries.New().InterruptChannelActions(ctx, q, queries.InterruptChannelActionsParams{
		GuildID: db.ID64(guild), Started: started, FinishedAt: at,
	})
	if err != nil {
		return nil, fmt.Errorf("interrupt channel actions: %w", err)
	}
	return actionsOf(rows)
}

// getAction is the row id.
func getAction(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) (a channelAction, found bool, err error) {
	row, err := queries.New().GetChannelAction(ctx, q, queries.GetChannelActionParams{GuildID: db.ID64(guild), ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return channelAction{}, false, nil
	}
	if err != nil {
		return channelAction{}, false, fmt.Errorf("get channel action %d: %w", id, err)
	}
	a, err = actionOf(row)
	return a, err == nil, err
}

// actionFilter picks rows of the history; an empty set takes all.
type actionFilter struct {
	channels, moderators []snowflake.ID
	actions              []string
	before               int64 // rows older than this one; 0 from the newest
	limit                int
}

// listActions are the rows f picks of those v shows, newest first.
func listActions(ctx context.Context, q db.DBTX, guild snowflake.ID, f actionFilter, v visibility) ([]channelAction, error) {
	if f.before == 0 {
		f.before = math.MaxInt64
	}
	rows, err := queries.New().ListChannelActions(ctx, q, queries.ListChannelActionsParams{
		GuildID: db.ID64(guild), Before: f.before, Channels: ids64(f.channels), Moderators: ids64(f.moderators),
		Actions: f.actions, SeesAll: v.all, Sees: ids64(v.sees), SeesPrivate: ids64(v.private),
		MaxRows: int32(f.limit), //nolint:gosec // a page's limit
	})
	if err != nil {
		return nil, fmt.Errorf("list channel actions: %w", err)
	}
	return actionsOf(rows)
}

// ids64 are ids for a query; nil for none.
func ids64(ids []snowflake.ID) []int64 {
	if len(ids) == 0 {
		return nil
	}
	out := make([]int64, len(ids))
	for i, id := range ids {
		out[i] = db.ID64(id)
	}
	return out
}

func actionsOf(rows []queries.ModChannelAction) ([]channelAction, error) {
	out := make([]channelAction, len(rows))
	for i := range rows {
		var err error
		if out[i], err = actionOf(rows[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func actionOf(r queries.ModChannelAction) (channelAction, error) {
	a := channelAction{
		id: r.ID, action: r.Action, moderator: db.FromDB(r.ModeratorID), source: r.Source, state: r.State,
		endsAt: r.EndsAt, createdAt: r.CreatedAt, finishedAt: r.FinishedAt,
	}
	if r.Reason != nil {
		a.reason = *r.Reason
	}
	if r.ChannelID != nil {
		a.channel = db.FromDB(*r.ChannelID)
	}
	if err := json.Unmarshal(r.Details, &a.details); err != nil {
		return channelAction{}, fmt.Errorf("details of channel action %d: %w", r.ID, err)
	}
	return a, nil
}
