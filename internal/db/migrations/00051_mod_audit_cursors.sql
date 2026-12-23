-- owner: mod

-- +goose Up

-- How far the audit log was read for cases of what is done outside the bot (ADR 0025 §9), by the
-- type of its entries: those after last_id are still to be read.
CREATE TABLE mod_audit_cursors (
    guild_id    BIGINT  NOT NULL,
    action_type INTEGER NOT NULL, -- Discord's audit log event
    last_id     BIGINT  NOT NULL,
    PRIMARY KEY (guild_id, action_type)
);

-- +goose Down
DROP TABLE mod_audit_cursors;
