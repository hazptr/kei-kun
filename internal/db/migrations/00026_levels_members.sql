-- owner: levels

-- +goose Up

-- Members who left (ADR 0015 §6): left_at is NULL while the member is in the server, set by their
-- leave and cleared by their rejoin; the rows stay, so XP comes back on rejoin. The rank index
-- holds the rows any list shows (in the server, XP above 0), in the leaderboard's keyset order.
ALTER TABLE xp ADD COLUMN left_at TIMESTAMPTZ;
DROP INDEX xp_leaderboard_idx;
CREATE INDEX xp_rank_idx ON xp (guild_id, xp DESC, user_id) WHERE left_at IS NULL AND xp > 0;

-- +goose Down
DROP INDEX xp_rank_idx;
CREATE INDEX xp_leaderboard_idx ON xp (guild_id, xp DESC);
ALTER TABLE xp DROP COLUMN left_at;
