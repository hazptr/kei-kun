-- owner: settings

-- +goose Up

-- Keys no version has read since access control (ADR 0018) and the module modes (ADR 0020) replaced
-- them. Each group changed gets a revision by upgrade; the revisions before stay as written.
WITH retired (grp, keys) AS (VALUES
    ('shared', '{staff_roles}'::text[]),
    ('antispam', '{exempt_roles,shadow}'),
    ('levels', '{enabled,exempt_roles}'),
    ('github', '{hint_exempt_roles}'),
    ('tags', '{manager_roles}')
), written AS (
    UPDATE guild_settings AS s
    SET value = s.value - r.keys, version = s.version + 1, updated_at = now(), updated_by = NULL
    FROM retired AS r
    WHERE r.grp = s.grp AND s.value ?| r.keys
    RETURNING s.guild_id, s.grp, s.version, s.value, s.updated_at
)
INSERT INTO guild_settings_audit (guild_id, grp, version, value, via, at)
SELECT guild_id, grp, version, value, 'upgrade', updated_at FROM written;

-- +goose Down

-- Nothing to undo: the version before doesn't read them either.
SELECT 1;
