-- name: Runs :many
-- Every module's last run for the guild, by module.
SELECT module, mode, built, started_at FROM module_runs WHERE guild_id = $1 ORDER BY module;

-- name: UpsertRun :exec
-- A module's run now: started_at is kept while the module runs as it did (same mode, built
-- the same), so it says since when it has run so.
INSERT INTO module_runs (guild_id, module, mode, built, started_at)
VALUES ($1, $2, $3, $4, sqlc.arg(started_at))
ON CONFLICT (guild_id, module) DO UPDATE SET
    mode = EXCLUDED.mode,
    built = EXCLUDED.built,
    started_at = CASE
        WHEN module_runs.mode = EXCLUDED.mode AND module_runs.built = EXCLUDED.built THEN module_runs.started_at
        ELSE EXCLUDED.started_at
    END;
