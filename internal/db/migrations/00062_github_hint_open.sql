-- owner: github

-- +goose Up

-- Whether the hint showed an open issue for the extension. One with only fixed issues doesn't hold back a
-- later one about an open issue (ADR 0011, amendment `fixed-hints`), so a thread can have one row of each.
ALTER TABLE github_hint_threads ADD COLUMN open BOOLEAN NOT NULL DEFAULT true;
ALTER TABLE github_hint_threads DROP CONSTRAINT github_hint_threads_pkey;
ALTER TABLE github_hint_threads ADD PRIMARY KEY (guild_id, thread_id, pkg, open);

-- +goose Down
DELETE FROM github_hint_threads WHERE NOT open;
ALTER TABLE github_hint_threads DROP CONSTRAINT github_hint_threads_pkey;
ALTER TABLE github_hint_threads DROP COLUMN open;
ALTER TABLE github_hint_threads ADD PRIMARY KEY (guild_id, thread_id, pkg);
