-- owner: starboard

-- +goose Up

-- Of a quote on the starboard: the message it is of; NULL: the message is no quote. Kept here, since a post outlives
-- the row of its quote.
ALTER TABLE starboard_posts ADD COLUMN original_id BIGINT;

-- A message or a quote of it, never both.
CREATE UNIQUE INDEX starboard_posts_one ON starboard_posts ((coalesce(original_id, message_id)));

-- +goose Down
DROP INDEX starboard_posts_one;
ALTER TABLE starboard_posts DROP COLUMN original_id;
