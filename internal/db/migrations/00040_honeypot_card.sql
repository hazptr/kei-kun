-- owner: antispam

-- +goose Up

-- ADR 0021 (amended 2026-12-22): which card the notice's message shows (a hash of what was sent);
-- '' is unknown, a notice of before the card included, so the next start edits it. From here on the
-- row outlives its message: message_id 0 is a server that has had a notice and has none now.
ALTER TABLE honeypot_notice ADD COLUMN card TEXT NOT NULL DEFAULT '';

-- The card's counter: the hits whose ban went through (a failed ban has an error and no case).
CREATE INDEX honeypot_hits_banned_idx ON honeypot_hits (guild_id)
    WHERE NOT shadow AND (error IS NULL OR case_id IS NOT NULL);

-- +goose Down
DELETE FROM honeypot_notice WHERE message_id = 0;
DROP INDEX honeypot_hits_banned_idx;
ALTER TABLE honeypot_notice DROP COLUMN card;
