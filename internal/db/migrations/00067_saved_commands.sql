-- owner: settings

-- +goose Up

-- The saved timeouts become saved commands (ADR 0035 §8): mod.saved_timeouts moves to
-- mod.saved_commands, each item a timeout. An item or a value of another shape, which only a hand edit
-- leaves, moves as it is: Moderation is down with it before and after. The group gets a new version
-- by 'upgrade'; the versions before it stay as written.
-- Each section does nothing where the key it moves is gone, so a rollback done by hand can be
-- repeated (docs/operations.md).
WITH changed AS (
    SELECT guild_id, value - 'saved_timeouts' || jsonb_build_object('saved_commands',
        CASE jsonb_typeof(value -> 'saved_timeouts') WHEN 'array' THEN (
            SELECT coalesce(jsonb_agg(
                CASE jsonb_typeof(item) WHEN 'object' THEN item || '{"command": "timeout"}' ELSE item END ORDER BY n), '[]')
            FROM jsonb_array_elements(value -> 'saved_timeouts') WITH ORDINALITY AS list (item, n)
        ) ELSE value -> 'saved_timeouts' END) AS value
    FROM guild_settings
    WHERE grp = 'mod' AND value ? 'saved_timeouts' AND NOT value ? 'saved_commands'
), written AS (
    UPDATE guild_settings AS cur
    SET value = changed.value, version = cur.version + 1, updated_at = now(), updated_by = NULL
    FROM changed
    WHERE cur.guild_id = changed.guild_id AND cur.grp = 'mod'
    RETURNING cur.guild_id, cur.grp, cur.version, cur.value, cur.updated_at
)
INSERT INTO guild_settings_audit (guild_id, grp, version, value, via, at)
SELECT guild_id, grp, version, value, 'upgrade', updated_at FROM written;

-- +goose Down

-- The timeouts move back; the version before knows no saved warning or kick, so those go.
WITH changed AS (
    SELECT guild_id, value - 'saved_commands' || jsonb_build_object('saved_timeouts',
        CASE jsonb_typeof(value -> 'saved_commands') WHEN 'array' THEN (
            SELECT coalesce(jsonb_agg(item - 'command' ORDER BY n), '[]')
            FROM jsonb_array_elements(value -> 'saved_commands') WITH ORDINALITY AS list (item, n)
            WHERE item @> '{"command": "timeout"}'
        ) ELSE value -> 'saved_commands' END) AS value
    FROM guild_settings
    WHERE grp = 'mod' AND value ? 'saved_commands'
), written AS (
    UPDATE guild_settings AS cur
    SET value = changed.value, version = cur.version + 1, updated_at = now(), updated_by = NULL
    FROM changed
    WHERE cur.guild_id = changed.guild_id AND cur.grp = 'mod'
    RETURNING cur.guild_id, cur.grp, cur.version, cur.value, cur.updated_at
)
INSERT INTO guild_settings_audit (guild_id, grp, version, value, via, at)
SELECT guild_id, grp, version, value, 'upgrade', updated_at FROM written;
