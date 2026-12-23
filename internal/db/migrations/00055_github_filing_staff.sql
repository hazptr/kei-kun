-- owner: github

-- +goose Up

-- ADR 0026 §9, §10: rejected is a filing whose member may no longer file; what staff did with the
-- others, when and who; comment is how far the comment on a closed issue got. retried_at restarts the
-- 14 days a filing may wait.
ALTER TABLE github_filings
    DROP CONSTRAINT github_filings_status_check,
    DROP CONSTRAINT github_filings_check1,
    ADD CONSTRAINT github_filings_status_check
        CHECK (status IN ('queued', 'sending', 'unclear', 'filed', 'failed', 'expired', 'rejected')),
    ADD CONSTRAINT github_filings_finished_check
        CHECK ((status IN ('filed', 'failed', 'expired', 'rejected')) = (finished_at IS NOT NULL)),
    ADD COLUMN retried_at TIMESTAMPTZ,
    ADD COLUMN retried_by BIGINT,
    ADD COLUMN closed_at  TIMESTAMPTZ,
    ADD COLUMN closed_by  BIGINT,
    ADD COLUMN comment    TEXT NOT NULL DEFAULT '' CHECK (comment IN ('', 'unclear', 'sent', 'failed')),
    ADD COLUMN removed_at TIMESTAMPTZ,
    ADD COLUMN removed_by BIGINT,
    ADD CONSTRAINT github_filings_staff_check CHECK (status = 'filed' OR (closed_at IS NULL AND removed_at IS NULL)),
    ADD CONSTRAINT github_filings_removed_check CHECK (removed_at IS NULL OR body IS NULL);

-- ADR 0026 §8. Who may not file, until then (NULL: for good). The reason is staff's alone.
CREATE TABLE github_filing_blocks (
    guild_id   BIGINT      NOT NULL,
    user_id    BIGINT      NOT NULL,
    until      TIMESTAMPTZ,
    reason     TEXT        NOT NULL,
    blocked_by BIGINT      NOT NULL,
    blocked_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (guild_id, user_id)
);
CREATE INDEX github_filing_blocks_at ON github_filing_blocks (guild_id, blocked_at DESC, user_id DESC);

-- +goose Down
DROP TABLE github_filing_blocks;
UPDATE github_filings SET status = 'failed' WHERE status = 'rejected';
ALTER TABLE github_filings
    DROP CONSTRAINT github_filings_removed_check,
    DROP CONSTRAINT github_filings_staff_check,
    DROP CONSTRAINT github_filings_finished_check,
    DROP CONSTRAINT github_filings_status_check,
    DROP COLUMN removed_by,
    DROP COLUMN removed_at,
    DROP COLUMN comment,
    DROP COLUMN closed_by,
    DROP COLUMN closed_at,
    DROP COLUMN retried_by,
    DROP COLUMN retried_at,
    ADD CONSTRAINT github_filings_status_check CHECK (status IN ('queued', 'sending', 'unclear', 'filed', 'failed', 'expired')),
    ADD CONSTRAINT github_filings_check1 CHECK ((status IN ('filed', 'failed', 'expired')) = (finished_at IS NOT NULL));
