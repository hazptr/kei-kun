-- owner: antispam

-- +goose Up

-- ADR 0013 §12: the dashboard's Hits page. A message a user-installed app posted for the member: the
-- app, and why its message couldn't be deleted. NULL in hits of before this, and for none.
ALTER TABLE honeypot_hits ADD COLUMN app_id BIGINT;
ALTER TABLE honeypot_hits ADD COLUMN delete_error TEXT;
-- A member's hits newest first, in place of the index on the member alone, and the hit that opened a case.
CREATE INDEX honeypot_hits_member_idx ON honeypot_hits (guild_id, user_id, id DESC);
DROP INDEX honeypot_hits_user_idx;
CREATE INDEX honeypot_hits_case_idx ON honeypot_hits (case_id) WHERE case_id IS NOT NULL;

-- +goose Down
DROP INDEX honeypot_hits_case_idx;
CREATE INDEX honeypot_hits_user_idx ON honeypot_hits (guild_id, user_id);
DROP INDEX honeypot_hits_member_idx;
ALTER TABLE honeypot_hits DROP COLUMN delete_error;
ALTER TABLE honeypot_hits DROP COLUMN app_id;
