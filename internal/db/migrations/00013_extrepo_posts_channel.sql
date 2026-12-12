-- owner: extrepos

-- +goose Up

-- The channel an outbox row's last failed attempt went to: its wait is that channel's, so a row
-- whose repository now posts elsewhere is tried again at once.
ALTER TABLE extrepo_posts ADD COLUMN wait_channel BIGINT;

-- +goose Down
ALTER TABLE extrepo_posts DROP COLUMN wait_channel;
