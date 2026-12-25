-- owner: github

-- +goose Up

-- What still waits as "untrusted", a reason only versions before 00068 stored, waits as not_allowed.
UPDATE github_filings SET reason = 'not_allowed' WHERE reason = 'untrusted';

-- +goose Down

-- Nothing to undo: every version knows not_allowed.
SELECT 1;
