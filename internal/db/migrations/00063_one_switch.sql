-- owner: settings

-- +goose Up

-- A feature's mode is its only switch (ADR 0032 §5, §8): tags.shadow and extannounce.enabled go,
-- and what they kept silent in a module On stays so by the mode, Shadow; Off and Shadow stay. A
-- group or key that isn't stored counts as its default (tags.shadow true, extannounce.enabled
-- false, a mode Off). Logging's three channels move from shared to modlog, one that isn't stored
-- as null, so modlog's document always says what it has. Each group changed gets a new version by
-- 'upgrade'; the versions before it stay as they were written.
-- Both sections do nothing when they already ran: the check on via knows 'upgrade' exactly while
-- this one is applied, so a rollback done by hand can be repeated (docs/operations.md).
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'guild_settings_audit'::regclass
        AND conname = 'guild_settings_audit_via_check' AND pg_get_constraintdef(oid) LIKE '%upgrade%') THEN
        RETURN;
    END IF;

    ALTER TABLE guild_settings_audit
        DROP CONSTRAINT guild_settings_audit_via_check,
        ADD CONSTRAINT guild_settings_audit_via_check CHECK (via IN ('seed', 'cli', 'dashboard', 'upgrade'));

    WITH docs AS (
        SELECT g.guild_id, m.value AS modes, t.value AS tag, e.value AS announce, s.value AS shared, l.value AS log
        FROM (SELECT DISTINCT guild_id FROM guild_settings) g
        LEFT JOIN guild_settings m ON m.guild_id = g.guild_id AND m.grp = 'modules'
        LEFT JOIN guild_settings t ON t.guild_id = g.guild_id AND t.grp = 'tags'
        LEFT JOIN guild_settings e ON e.guild_id = g.guild_id AND e.grp = 'extannounce'
        LEFT JOIN guild_settings s ON s.guild_id = g.guild_id AND s.grp = 'shared'
        LEFT JOIN guild_settings l ON l.guild_id = g.guild_id AND l.grp = 'modlog'
    ), changed (guild_id, grp, value) AS (
        SELECT guild_id, 'modules', modes
            || CASE WHEN modes -> 'tags' = '"on"' AND tag -> 'shadow' IS DISTINCT FROM 'false'
                THEN jsonb_build_object('tags', 'shadow') ELSE '{}' END
            || CASE WHEN modes -> 'extannounce' = '"on"' AND announce -> 'enabled' IS DISTINCT FROM 'true'
                THEN jsonb_build_object('extannounce', 'shadow') ELSE '{}' END
        FROM docs
        UNION ALL
        SELECT guild_id, 'tags', tag - 'shadow' FROM docs
        UNION ALL
        SELECT guild_id, 'extannounce', announce - 'enabled' FROM docs
        UNION ALL
        SELECT guild_id, 'shared', shared - '{log_messages,log_members,log_member_updates}'::text[] FROM docs
        UNION ALL
        SELECT guild_id, 'modlog', coalesce(log, '{}') || jsonb_build_object('log_messages', shared -> 'log_messages',
            'log_members', shared -> 'log_members', 'log_member_updates', shared -> 'log_member_updates')
        FROM docs WHERE shared IS NOT NULL
    ), written AS (
        INSERT INTO guild_settings AS cur (guild_id, grp, value, version)
        SELECT c.guild_id, c.grp, c.value, 1
        FROM changed c LEFT JOIN guild_settings old USING (guild_id, grp)
        WHERE c.value IS DISTINCT FROM old.value
        ON CONFLICT (guild_id, grp) DO UPDATE
            SET value = EXCLUDED.value, version = cur.version + 1, updated_at = now(), updated_by = NULL
        RETURNING guild_id, grp, version, value, updated_at
    )
    INSERT INTO guild_settings_audit (guild_id, grp, version, value, via, at)
    SELECT guild_id, grp, version, value, 'upgrade', updated_at FROM written;
END $$;
-- +goose StatementEnd

-- +goose Down

-- The channels move back, and a module On gets its old switch on, or it would fall silent: an
-- extannounce without a channel stays off, which that version requires. The versions the upgrade
-- wrote stay in the history as the command line's, the nearest that version knows.
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'guild_settings_audit'::regclass
        AND conname = 'guild_settings_audit_via_check' AND pg_get_constraintdef(oid) LIKE '%upgrade%') THEN
        RETURN;
    END IF;

    WITH docs AS (
        SELECT g.guild_id, m.value AS modes, t.value AS tag, e.value AS announce, s.value AS shared, l.value AS log
        FROM (SELECT DISTINCT guild_id FROM guild_settings) g
        LEFT JOIN guild_settings m ON m.guild_id = g.guild_id AND m.grp = 'modules'
        LEFT JOIN guild_settings t ON t.guild_id = g.guild_id AND t.grp = 'tags'
        LEFT JOIN guild_settings e ON e.guild_id = g.guild_id AND e.grp = 'extannounce'
        LEFT JOIN guild_settings s ON s.guild_id = g.guild_id AND s.grp = 'shared'
        LEFT JOIN guild_settings l ON l.guild_id = g.guild_id AND l.grp = 'modlog'
    ), changed (guild_id, grp, value) AS (
        SELECT guild_id, 'tags', coalesce(tag, '{}') || '{"shadow": false}' FROM docs WHERE modes -> 'tags' = '"on"'
        UNION ALL
        SELECT guild_id, 'extannounce', announce || '{"enabled": true}' FROM docs
        WHERE modes -> 'extannounce' = '"on"'
            AND (coalesce(announce -> 'channel', 'null') <> 'null' OR coalesce(announce -> 'routes', '[]') NOT IN ('[]', 'null'))
        UNION ALL
        SELECT guild_id, 'modlog', log - '{log_messages,log_members,log_member_updates}'::text[] FROM docs
        UNION ALL
        SELECT guild_id, 'shared', coalesce(shared, '{}') || jsonb_build_object('log_messages', log -> 'log_messages',
            'log_members', log -> 'log_members', 'log_member_updates', log -> 'log_member_updates')
        FROM docs WHERE log IS NOT NULL
    ), written AS (
        INSERT INTO guild_settings AS cur (guild_id, grp, value, version)
        SELECT c.guild_id, c.grp, c.value, 1
        FROM changed c LEFT JOIN guild_settings old USING (guild_id, grp)
        WHERE c.value IS DISTINCT FROM old.value
        ON CONFLICT (guild_id, grp) DO UPDATE
            SET value = EXCLUDED.value, version = cur.version + 1, updated_at = now(), updated_by = NULL
        RETURNING guild_id, grp, version, value, updated_at
    )
    INSERT INTO guild_settings_audit (guild_id, grp, version, value, via, at)
    SELECT guild_id, grp, version, value, 'cli', updated_at FROM written;

    UPDATE guild_settings_audit SET via = 'cli' WHERE via = 'upgrade';
    ALTER TABLE guild_settings_audit
        DROP CONSTRAINT guild_settings_audit_via_check,
        ADD CONSTRAINT guild_settings_audit_via_check CHECK (via IN ('seed', 'cli', 'dashboard'));
END $$;
-- +goose StatementEnd
