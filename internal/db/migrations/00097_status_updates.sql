-- owner: updates

-- +goose Up

-- What staff keep in the status channel (ADR 0044). The texts are what the post should say, the last block what it is.
CREATE TABLE status_updates (
    id         UUID        PRIMARY KEY, -- made by the form: the same press twice is one row
    guild_id   BIGINT      NOT NULL,
    state      TEXT        NOT NULL CHECK (state IN ('draft', 'up', 'ended')),
    title      TEXT        NOT NULL,
    content    TEXT        NOT NULL,
    short      TEXT        NOT NULL DEFAULT '', -- the short answer; '': none
    publish    BOOLEAN     NOT NULL,            -- to following servers, where the channel has them
    created_by BIGINT      NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    edited_by  BIGINT,                          -- who changed the texts last; NULL: nobody
    edited_at  TIMESTAMPTZ,
    posted_at  TIMESTAMPTZ,                     -- of the last Post
    ended_by   BIGINT,
    ended_at   TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL,            -- of the last change by staff: the editor's version

    channel_id BIGINT,                          -- NULL: no post; of one that is up, it is gone
    message_id BIGINT      UNIQUE,              -- NULL with a channel: not confirmed
    sent       TEXT        NOT NULL DEFAULT '', -- the post as last sent
    attempt    UUID,                            -- what the post's nonce is made of
    tried_at   TIMESTAMPTZ,                     -- where a look for a post that isn't confirmed starts
    published  BOOLEAN,                         -- NULL: not to be published
    CHECK (state <> 'draft' OR channel_id IS NULL),
    CHECK (message_id IS NULL OR channel_id IS NOT NULL),
    CHECK (channel_id IS NULL OR (attempt IS NOT NULL AND tried_at IS NOT NULL))
);
CREATE INDEX status_updates_list ON status_updates (guild_id, state, updated_at DESC, id DESC);
CREATE INDEX status_updates_posts ON status_updates (channel_id) WHERE channel_id IS NOT NULL;

-- What an update is about: extensions, and names of what isn't listed.
CREATE TABLE status_update_names (
    update_id UUID    NOT NULL REFERENCES status_updates (id) ON DELETE CASCADE,
    position  INTEGER NOT NULL, -- as staff ordered them
    pkg       TEXT    CHECK (pkg <> ''), -- NULL: a typed name
    name      TEXT    NOT NULL CHECK (name <> ''),
    version   TEXT    NOT NULL DEFAULT '', -- the last one every repository listed; '': none yet
    PRIMARY KEY (update_id, position),
    UNIQUE (update_id, pkg)
);

-- +goose Down
DROP TABLE status_update_names;
DROP TABLE status_updates;
