-- owner: starboard

-- +goose Up

-- With any emoji counting: how many members had to react when the post was made; NULL: ⭐ alone counts. needed is 0
-- then: a version that knows only ⭐ would else delete the post for want of them.
ALTER TABLE starboard_posts ADD COLUMN needed_any SMALLINT;

-- With any emoji a checksum of how many reactions of each kind the original had when its stars were last counted, and
-- of those stars: the same needs no new count. 0: not known.
ALTER TABLE starboard_posts ADD COLUMN counted BIGINT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE starboard_posts DROP COLUMN counted;
ALTER TABLE starboard_posts DROP COLUMN needed_any;
