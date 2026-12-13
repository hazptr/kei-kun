-- owner: modlog

-- +goose Up

-- Trigram indexes need pg_trgm (ADR 0013 §5); ensured here so migrations merge in any order.
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;

-- The search over people who left (ADR 0013 §7, slice 13) matches the names as the member search
-- folds them (extmatch.Normalize, computed in Go when the row is written), so both tiers find
-- alike. NULL until written: the purge job fills rows recorded before this migration in batches.
-- The old index goes first, so filling the column never updates it.
DROP INDEX member_events_names_idx;
ALTER TABLE member_events ADD COLUMN names_folded TEXT;
CREATE INDEX member_events_names_idx ON member_events USING gin (names_folded public.gin_trgm_ops);
-- Rows the purge job still has to fill; empty once it has.
CREATE INDEX member_events_unfolded_idx ON member_events (id) WHERE names_folded IS NULL;

-- +goose Down
DROP INDEX member_events_unfolded_idx;
DROP INDEX member_events_names_idx;
ALTER TABLE member_events DROP COLUMN names_folded;
CREATE INDEX member_events_names_idx ON member_events
    USING gin ((username || ' ' || coalesce(global_name, '') || ' ' || coalesce(nick, '')) public.gin_trgm_ops);
