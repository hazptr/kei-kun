-- owner: github

-- +goose Up

-- ADR 0015 §20. closing_asked is the closing (the index's closed_at) GitHub was last asked about, NULL while
-- the issue isn't closed as completed; fixed_at that closing when a merged change closed the issue.
ALTER TABLE github_filings
    ADD COLUMN fixed_at      TIMESTAMPTZ,
    ADD COLUMN closing_asked TIMESTAMPTZ;

-- +goose Down
ALTER TABLE github_filings
    DROP COLUMN closing_asked,
    DROP COLUMN fixed_at;
