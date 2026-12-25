-- owner: emoji

-- +goose Up

-- The votes on suggested emoji (ADR 0022 §14). Each is a Discord poll: message_id, NULL while it is being
-- started. final: its votes are in emoji_suggestions, as Discord counted them for good.
CREATE TABLE emoji_votes (
    id         BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id   BIGINT      NOT NULL,
    channel_id BIGINT      NOT NULL,
    message_id BIGINT,
    started_at TIMESTAMPTZ NOT NULL,
    ends_at    TIMESTAMPTZ NOT NULL,
    final      BOOLEAN     NOT NULL DEFAULT false,
    CHECK (NOT final OR message_id IS NOT NULL)
);
CREATE UNIQUE INDEX emoji_votes_unfinished_idx ON emoji_votes (guild_id) WHERE NOT final;

-- vote_id: the vote a suggestion is in; NULL: it waits. Only one in a vote may be nobody's, its member's data
-- having been deleted. A waiting image is there once; a member may have a second one, back from a vote whose
-- poll was deleted.
DROP INDEX emoji_suggestions_user_idx;
DROP INDEX emoji_suggestions_image_idx;
ALTER TABLE emoji_suggestions
    ALTER COLUMN user_id DROP NOT NULL,
    ADD COLUMN vote_id BIGINT  REFERENCES emoji_votes (id) ON DELETE CASCADE,
    ADD COLUMN votes   INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN added   BOOLEAN NOT NULL DEFAULT false,
    ADD CONSTRAINT emoji_suggestions_member_check CHECK (user_id IS NOT NULL OR vote_id IS NOT NULL);
CREATE UNIQUE INDEX emoji_suggestions_image_idx ON emoji_suggestions (guild_id, sha256) WHERE vote_id IS NULL;

-- The images of the votes as emoji of the bot's application, each from before its upload until its deletion there.
-- emoji_id is NULL while the upload has no answer: only then the emoji is looked for by its name. Without foreign
-- keys, as a row outlives its vote and suggestion.
CREATE TABLE emoji_vote_images (
    guild_id      BIGINT      NOT NULL,
    name          TEXT        NOT NULL,
    vote_id       BIGINT      NOT NULL,
    suggestion_id BIGINT      NOT NULL,
    emoji_id      BIGINT,
    made_at       TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (guild_id, name)
);

-- +goose Down
DROP TABLE emoji_vote_images;
DELETE FROM emoji_suggestions WHERE vote_id IS NOT NULL;
DELETE FROM emoji_suggestions s USING emoji_suggestions newer
    WHERE newer.guild_id = s.guild_id AND newer.user_id = s.user_id AND newer.id > s.id;
DROP INDEX emoji_suggestions_image_idx;
ALTER TABLE emoji_suggestions
    DROP CONSTRAINT emoji_suggestions_member_check,
    DROP COLUMN vote_id,
    DROP COLUMN votes,
    DROP COLUMN added,
    ALTER COLUMN user_id SET NOT NULL;
CREATE UNIQUE INDEX emoji_suggestions_user_idx ON emoji_suggestions (guild_id, user_id);
CREATE UNIQUE INDEX emoji_suggestions_image_idx ON emoji_suggestions (guild_id, sha256);
DROP TABLE emoji_votes;
