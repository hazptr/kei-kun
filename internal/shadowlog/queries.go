package shadowlog

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/shadowlog/internal/queries"
)

// insertRows stores rows in their order.
func insertRows(ctx context.Context, q db.DBTX, guild snowflake.ID, rows []row) error {
	for i := range rows {
		rows[i].N = i
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return fmt.Errorf("encode shadow log entries: %w", err)
	}
	if err := queries.New().InsertEntries(ctx, q, queries.InsertEntriesParams{GuildID: db.ID64(guild), Entries: raw}); err != nil {
		return fmt.Errorf("store %d shadow log entries: %w", len(rows), err)
	}
	return nil
}

// blankRows takes the texts out of the entries of messages, and out of those a message in one of channels
// led to: a statement for each that isn't empty.
func blankRows(ctx context.Context, q db.DBTX, messages, channels []int64) error {
	if len(messages) > 0 {
		if err := queries.New().BlankMessages(ctx, q, messages); err != nil {
			return fmt.Errorf("blank shadow log entries of %d deleted messages: %w", len(messages), err)
		}
	}
	if len(channels) > 0 {
		if err := queries.New().BlankChannels(ctx, q, channels); err != nil {
			return fmt.Errorf("blank shadow log entries of %d deleted channels: %w", len(channels), err)
		}
	}
	return nil
}

// trimRows deletes every server's entries from before cutoff and, of guild, each module's past its newest keep.
func trimRows(ctx context.Context, q db.DBTX, guild snowflake.ID, cutoff time.Time, keep int32) (int64, error) {
	qs, id := queries.New(), db.ID64(guild)
	n, err := qs.DeleteOlder(ctx, q, cutoff)
	if err != nil {
		return 0, fmt.Errorf("delete old shadow log entries: %w", err)
	}
	modules, err := qs.Modules(ctx, q, id)
	if err != nil {
		return 0, fmt.Errorf("shadow log modules: %w", err)
	}
	for _, m := range modules {
		more, err := qs.DeleteBeyond(ctx, q, queries.DeleteBeyondParams{GuildID: id, Module: m, Keep: keep})
		if err != nil {
			return 0, fmt.Errorf("delete shadow log entries of %s: %w", m, err)
		}
		n += more
	}
	return n, nil
}

// DeleteMember deletes the stored entries that name member. A running Service writes the waiting ones
// first (Settle).
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID) error {
	qs, id := queries.New(), db.ID64(member)
	if err := qs.DeleteMember(ctx, q, id); err != nil {
		return fmt.Errorf("delete a member's shadow log entries: %w", err)
	}
	return nil
}
