-- owner: modes

-- +goose Up

-- Each feature module's last run (ADR 0020 §4): the mode it was built in, whether it was built
-- (false: a stand-in, Off or Down) and since when it has run so. One row per module, replaced at
-- each start once the host has started; the history of the modes is the settings audit.
CREATE TABLE module_runs (
    guild_id   BIGINT      NOT NULL,
    module     TEXT        NOT NULL,
    mode       TEXT        NOT NULL CHECK (mode IN ('off', 'shadow', 'on')),
    built      BOOLEAN     NOT NULL,
    started_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (guild_id, module)
);

-- +goose Down
DROP TABLE module_runs;
