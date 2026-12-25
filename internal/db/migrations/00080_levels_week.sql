-- owner: levels

-- +goose Up

-- This week's XP (ADR 0015 §18): week_start is the Monday, in UTC, of the week the member last earned
-- XP in, NULL before their first, and week_xp what they earned in it. A row of an earlier week isn't
-- listed and starts over with the next award, so nothing resets. The index is xp_rank_idx with the week
-- in front. Neither rewrites the table: the default is a constant, and the index holds no row yet.
ALTER TABLE xp ADD COLUMN week_start DATE, ADD COLUMN week_xp BIGINT NOT NULL DEFAULT 0;
CREATE INDEX xp_week_idx ON xp (guild_id, week_start, week_xp DESC, user_id) WHERE left_at IS NULL AND week_xp > 0;

-- +goose Down
DROP INDEX xp_week_idx;
ALTER TABLE xp DROP COLUMN week_xp, DROP COLUMN week_start;
