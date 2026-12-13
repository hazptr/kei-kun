-- owner: extrepos

-- +goose Up

-- Trigram indexes need pg_trgm; ensured here so migrations merge in any order. No Down drops it:
-- another owner's index may use it.
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;

-- /ext (ADR 0010, amendment for extrepos-lookup): each package's names as extmatch normalises
-- them, written by the module with the package. NULL until written: the poll job fills rows
-- stored before this migration a batch per run.
--   name_key  the shown name (the name, else the pkg), normalised: the sort key
--   keys      the forms a free-text answer matches exactly: the name and its "App: Name" part,
--             normalised, each also with its words joined, then the pkg lower-cased (always last)
--   search    the words autocomplete matches by prefix: " <name words> | <pkg's last segment and
--             source words>"
ALTER TABLE extrepo_packages
    ADD COLUMN name_key TEXT,
    ADD COLUMN keys     TEXT[],
    ADD COLUMN search   TEXT;

-- A free-text answer's exact match, tombstones included.
CREATE INDEX extrepo_packages_keys ON extrepo_packages USING gin (keys);
-- Autocomplete's word of 3 letters or more; shorter ones scan the listed rows (about 0.6 s at
-- 10 × 20 000 packages, the most a repository list holds).
CREATE INDEX extrepo_packages_search ON extrepo_packages USING gin (search public.gin_trgm_ops) WHERE removed_at IS NULL;
-- Autocomplete's pkg prefix (lower(pkg) LIKE 'eu.kanade.%').
CREATE INDEX extrepo_packages_pkg_prefix ON extrepo_packages (lower(pkg) text_pattern_ops) WHERE removed_at IS NULL;
-- Rows the poll job still has to fill; empty once it has.
CREATE INDEX extrepo_packages_unsearched ON extrepo_packages (guild_id) WHERE search IS NULL;

-- +goose Down
DROP INDEX extrepo_packages_unsearched;
DROP INDEX extrepo_packages_pkg_prefix;
DROP INDEX extrepo_packages_search;
DROP INDEX extrepo_packages_keys;
ALTER TABLE extrepo_packages DROP COLUMN search, DROP COLUMN keys, DROP COLUMN name_key;
