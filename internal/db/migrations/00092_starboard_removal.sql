-- owner: starboard

-- +goose Up

-- A checksum of what the post shows of the original, its stars and the author's name aside: an edit changes
-- it. 0: not known.
ALTER TABLE starboard_posts ADD COLUMN shown BIGINT NOT NULL DEFAULT 0;

-- Since when the original's channel is closed to those who see the starboard, or hidden from the bot; NULL: it
-- is open. Its posts go after a while, however often the bot restarts meanwhile.
ALTER TABLE starboard_posts ADD COLUMN closed_at TIMESTAMPTZ;

-- The posts to be deleted, looked for every minute.
CREATE INDEX starboard_posts_removing ON starboard_posts (message_id) WHERE removing;

-- +goose Down
DROP INDEX starboard_posts_removing;
ALTER TABLE starboard_posts DROP COLUMN closed_at;
ALTER TABLE starboard_posts DROP COLUMN shown;
