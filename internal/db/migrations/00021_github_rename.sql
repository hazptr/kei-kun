-- owner: github

-- +goose Up

-- A repository's key can change in place (ADR 0011 slice 4c: a removed renamed repository re-added
-- under its full_name), so its items and hint rows follow the key instead of blocking the update.
ALTER TABLE github_items
    DROP CONSTRAINT github_items_guild_id_repo_fkey,
    ADD CONSTRAINT github_items_guild_id_repo_fkey FOREIGN KEY (guild_id, repo) REFERENCES github_repos
        ON DELETE CASCADE ON UPDATE CASCADE;
ALTER TABLE github_hint_threads
    DROP CONSTRAINT github_hint_threads_guild_id_repo_fkey,
    ADD CONSTRAINT github_hint_threads_guild_id_repo_fkey FOREIGN KEY (guild_id, repo) REFERENCES github_repos
        ON DELETE CASCADE ON UPDATE CASCADE;

-- +goose Down
ALTER TABLE github_hint_threads
    DROP CONSTRAINT github_hint_threads_guild_id_repo_fkey,
    ADD CONSTRAINT github_hint_threads_guild_id_repo_fkey FOREIGN KEY (guild_id, repo) REFERENCES github_repos
        ON DELETE CASCADE;
ALTER TABLE github_items
    DROP CONSTRAINT github_items_guild_id_repo_fkey,
    ADD CONSTRAINT github_items_guild_id_repo_fkey FOREIGN KEY (guild_id, repo) REFERENCES github_repos
        ON DELETE CASCADE;
