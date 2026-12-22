-- owner: levels

-- +goose Up

-- Every XP change staff or an import make (ADR 0015 §6): /xp, the CLI, the dashboard and the
-- Amari import write one row per member changed, with the XP before and after. Kept, like the
-- audits: a few rows a day, plus at most one per member from an import. actor_id is NULL for the
-- CLI without --by; reason NULL when none was given.
CREATE TABLE xp_changes (
    id       BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id BIGINT      NOT NULL,
    user_id  BIGINT      NOT NULL,
    actor_id BIGINT,
    via      TEXT        NOT NULL CHECK (via IN ('command', 'cli', 'dashboard', 'import')),
    old_xp   BIGINT      NOT NULL,
    new_xp   BIGINT      NOT NULL,
    reason   TEXT        CHECK (char_length(reason) <= 512),
    at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX xp_changes_member_idx ON xp_changes (guild_id, user_id, id DESC);

-- +goose Down
DROP TABLE xp_changes;
