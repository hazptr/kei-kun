-- owner: botmsg

-- +goose Up

-- The role a bot message pings when it is sent (ADR 0041); NULL: none.
ALTER TABLE bot_messages ADD COLUMN ping_role_id BIGINT;

-- +goose Down
ALTER TABLE bot_messages DROP COLUMN ping_role_id;
