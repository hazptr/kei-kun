-- owner: settings

-- +goose Up

-- levels.shadow held back both the reward roles and the announcements of a module On. In its place
-- reward_roles governs the roles and announce, which was there already, the announcements. Whatever
-- was silent stays so: only a stored shadow of false gives roles, and any other (true, or none, which
-- read as true) turns the announcements off too. The latest audit row changes with its group, so the
-- next change's history starts from the new shape (ADR 0004).
UPDATE guild_settings
SET value = (value - 'shadow') || CASE WHEN value -> 'shadow' = 'false'::jsonb
    THEN '{"reward_roles": true}'::jsonb ELSE '{"reward_roles": false, "announce": "off"}'::jsonb END
WHERE grp = 'levels';

UPDATE guild_settings_audit a
SET value = (a.value - 'shadow') || CASE WHEN a.value -> 'shadow' = 'false'::jsonb
    THEN '{"reward_roles": true}'::jsonb ELSE '{"reward_roles": false, "announce": "off"}'::jsonb END
FROM guild_settings s
WHERE a.grp = 'levels' AND s.guild_id = a.guild_id AND s.grp = a.grp AND s.version = a.version;

-- +goose Down

-- Announcements without reward roles have no old shape: they go silent.
UPDATE guild_settings
SET value = (value - 'reward_roles') || jsonb_build_object('shadow', value -> 'reward_roles' IS DISTINCT FROM 'true'::jsonb)
WHERE grp = 'levels';

UPDATE guild_settings_audit a
SET value = (a.value - 'reward_roles') || jsonb_build_object('shadow', a.value -> 'reward_roles' IS DISTINCT FROM 'true'::jsonb)
FROM guild_settings s
WHERE a.grp = 'levels' AND s.guild_id = a.guild_id AND s.grp = a.grp AND s.version = a.version;
