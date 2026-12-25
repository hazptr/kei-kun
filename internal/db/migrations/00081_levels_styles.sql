-- owner: levels

-- +goose Up

-- The background and the color a member picked for their own rank card (ADR 0015 §19), by name; NULL is
-- the server's look. A name the bot doesn't know, or of a level above the member's, is kept and drawn as
-- the server's, so there is no CHECK. Neither column rewrites the table.
ALTER TABLE xp ADD COLUMN background TEXT, ADD COLUMN color TEXT;

-- +goose Down
ALTER TABLE xp DROP COLUMN color, DROP COLUMN background;
