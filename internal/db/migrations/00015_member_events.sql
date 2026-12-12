-- owner: modlog

-- +goose Up

-- Trigram indexes need pg_trgm (ADR 0013 §5); ensured here so migrations merge in any order.
-- The opclass is schema-qualified so it resolves under any search_path. No Down drops it:
-- another owner's index may use it.
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;

-- A person's joins, leaves, kicks, bans and name changes (ADR 0013 §7), kept for
-- member_events_ttl. Written whether or not the log channels are set.
CREATE TABLE member_events (
    id          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id    BIGINT      NOT NULL,
    user_id     BIGINT      NOT NULL,
    kind        TEXT        NOT NULL CHECK (kind IN ('joined', 'left', 'kicked', 'banned', 'unbanned', 'renamed')),
    -- the names at the time: after the change for renamed
    username    TEXT        NOT NULL DEFAULT '',
    global_name TEXT,
    nick        TEXT,
    avatar      TEXT,       -- the user's avatar hash (not a server avatar)
    flags       INTEGER,    -- joined: the member's flags (DID_REJOIN, BYPASSES_VERIFICATION, ...)
    pending     BOOLEAN,    -- joined: membership screening pending
    moderator_id   BIGINT,  -- kicked, banned, unbanned: from the audit entry
    audit_entry_id BIGINT,  -- kicked, banned, unbanned
    reason      TEXT,       -- kicked, banned, unbanned: the audit entry's
    before      JSONB,      -- renamed: {"username", "global_name", "nick"} before
    -- when it happened: the audit entry ID's time for kicked, banned, unbanned; arrival otherwise
    event_at    TIMESTAMPTZ NOT NULL,
    at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX member_events_user_idx  ON member_events (guild_id, user_id, event_at DESC, id DESC);
CREATE INDEX member_events_at_idx    ON member_events (at);
CREATE UNIQUE INDEX member_events_audit_idx ON member_events (audit_entry_id) WHERE audit_entry_id IS NOT NULL;
CREATE INDEX member_events_names_idx ON member_events
    USING gin ((username || ' ' || coalesce(global_name, '') || ' ' || coalesce(nick, '')) public.gin_trgm_ops);

-- +goose Down
DROP TABLE member_events;
