-- owner: cases

-- +goose Up

-- Trigram indexes need pg_trgm (ADR 0013 §5); ensured here so migrations merge in any order.
-- The opclass is schema-qualified so it resolves under any search_path. No Down drops it:
-- another owner's index may use it.
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;

-- The dashboard's case list (ADR 0013 §5): each filter that may come alone walks its own index
-- in number order; a date range finds its number bounds through created_at; a reason search of
-- three or more characters goes through the trigram index. With the unique (guild_id, number)
-- and cases_target_idx.
CREATE INDEX cases_moderator_idx ON cases (guild_id, moderator_id, number DESC);
CREATE INDEX cases_action_idx ON cases (guild_id, action, number DESC);
CREATE INDEX cases_created_idx ON cases (guild_id, created_at);
CREATE INDEX cases_reason_idx ON cases USING gin (reason public.gin_trgm_ops);

-- dashboard: an action taken from the dashboard (ADR 0013 §11).
ALTER TABLE cases DROP CONSTRAINT cases_source_check,
    ADD CONSTRAINT cases_source_check CHECK (source IN ('bot', 'audit', 'antispam', 'dashboard'));

-- +goose Down
-- Fails while a dashboard case exists: its source has no older meaning.
ALTER TABLE cases DROP CONSTRAINT cases_source_check,
    ADD CONSTRAINT cases_source_check CHECK (source IN ('bot', 'audit', 'antispam'));
DROP INDEX cases_reason_idx;
DROP INDEX cases_created_idx;
DROP INDEX cases_action_idx;
DROP INDEX cases_moderator_idx;
