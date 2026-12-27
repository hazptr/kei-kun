-- owner: emoji

-- +goose Up

-- What a vote on emoji does by itself once it is over (ADR 0022 §14). winners: how many of the first it adds;
-- adding: some of them may still have to be. delete_poll: its poll is deleted after that; poll_deleted: it is gone.
-- The votes from before do nothing.
ALTER TABLE emoji_votes
    ADD COLUMN winners      INTEGER NOT NULL DEFAULT 0 CHECK (winners BETWEEN 0 AND 10),
    ADD COLUMN adding       BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN delete_poll  BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN poll_deleted BOOLEAN NOT NULL DEFAULT false;

-- wins: the vote adds it by itself, set with the final count, so that nothing moves up when a row above it goes.
-- refusal: why the vote didn't add it; '' when it did or didn't try.
ALTER TABLE emoji_suggestions
    ADD COLUMN wins    BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN refusal TEXT    NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE emoji_suggestions
    DROP COLUMN wins,
    DROP COLUMN refusal;
ALTER TABLE emoji_votes
    DROP COLUMN winners,
    DROP COLUMN adding,
    DROP COLUMN delete_poll,
    DROP COLUMN poll_deleted;
