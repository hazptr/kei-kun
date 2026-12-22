-- owner: sticky

-- +goose Up

-- ADR 0024. A sticky is an embed or a text, never both. Its copy in the channel is last_message_id,
-- showing the body whose hash is shown. old_message_id is the copy it replaced, until that is
-- deleted. posting_after and posting_match are an open post: written before the bot posts and
-- cleared with the new message's ID, so a post cut by a crash is found among the messages after
-- posting_after by its text's hash. deleted: removed on the dashboard, the row kept until its
-- copies are gone.
ALTER TABLE stickies
    DROP CONSTRAINT stickies_check,
    ADD CONSTRAINT stickies_body CHECK ((content IS NULL) <> (embed IS NULL)),
    ADD CONSTRAINT stickies_embed_object CHECK (embed IS NULL OR jsonb_typeof(embed) = 'object'),
    ADD CONSTRAINT stickies_quiet CHECK (quiet_seconds BETWEEN 5 AND 600),
    ADD CONSTRAINT stickies_every CHECK (every_messages BETWEEN 1 AND 100),
    ADD COLUMN shown          TEXT        NOT NULL DEFAULT '',
    ADD COLUMN posted_at      TIMESTAMPTZ,
    ADD COLUMN old_message_id BIGINT,
    ADD COLUMN posting_after  BIGINT,
    ADD COLUMN posting_match  TEXT        NOT NULL DEFAULT '',
    ADD COLUMN deleted        BOOLEAN     NOT NULL DEFAULT false,
    ADD COLUMN updated_by     BIGINT;

-- +goose Down
ALTER TABLE stickies
    DROP COLUMN updated_by,
    DROP COLUMN deleted,
    DROP COLUMN posting_match,
    DROP COLUMN posting_after,
    DROP COLUMN old_message_id,
    DROP COLUMN posted_at,
    DROP COLUMN shown,
    DROP CONSTRAINT stickies_every,
    DROP CONSTRAINT stickies_quiet,
    DROP CONSTRAINT stickies_embed_object,
    DROP CONSTRAINT stickies_body,
    ADD CONSTRAINT stickies_check CHECK (content IS NOT NULL OR embed IS NOT NULL);
