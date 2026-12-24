-- owner: settings

-- +goose Up

-- Who can file moves into the list "Can file" (ADR 0032 §8). Before, the mode trusted let the members of
-- github.filing_trusted file, and github.filing_only with a group in it narrowed that and the mode on
-- too. Now trusted lets the members of filing_only file, on everyone, and filing_trusted only lifts the
-- limits. So that nobody starts to file by it:
--   on, with a group in filing_only: trusted, the list as it is.
--   trusted, without one: filing_only takes the groups of filing_trusted.
--   trusted, with one: filing_only becomes what both lists name: groups, and else roles. Nothing in both: off.
-- A list naming @everyone's role through a group was ignored for its default (Staff for filing_trusted,
-- nobody for filing_only), and counts as that. A document of another shape stays as it is, and so does
-- a server without the access group, which every start stores. Each group changed gets a new version by
-- 'upgrade'.
-- Both sections do nothing when they already ran, which the column's comment says, so a rollback done by hand can
-- be repeated (docs/operations.md).
-- +goose StatementBegin
DO $$
DECLARE
    doc record;
    lists jsonb; -- the records of access.scopes
    members jsonb; -- each group's role IDs
    trusted jsonb;
    only_in jsonb;
    named jsonb;
    single jsonb;
    new_mode jsonb;
    new_scopes jsonb;
BEGIN
    IF col_description('guild_settings'::regclass, (SELECT attnum FROM pg_attribute
        WHERE attrelid = 'guild_settings'::regclass AND attname = 'value')) LIKE '%github.filing_only%' THEN
        RETURN;
    END IF;
    COMMENT ON COLUMN guild_settings.value IS 'The group''s document. In the mode trusted, github.filing_only is who can file (00068).';

    FOR doc IN
        SELECT f.guild_id, f.value ->> 'mode' AS mode, a.value AS access
        FROM guild_settings f JOIN guild_settings a ON a.guild_id = f.guild_id AND a.grp = 'access'
        WHERE f.grp = 'filing' AND f.value ->> 'mode' IN ('trusted', 'on')
            AND jsonb_typeof(coalesce(a.value -> 'scopes', '[]')) = 'array'
            AND jsonb_typeof(coalesce(a.value -> 'groups', '[]')) = 'array'
            AND jsonb_typeof(coalesce(a.value -> 'staff_roles', '[]')) = 'array'
            AND jsonb_typeof(coalesce(a.value -> 'moderator_roles', '[]')) = 'array'
    LOOP
        lists := coalesce(doc.access -> 'scopes', '[]');
        SELECT coalesce(jsonb_object_agg(g ->> 'id', g -> 'roles'), '{}') || jsonb_build_object(
            'staff', coalesce(doc.access -> 'staff_roles', '[]') || coalesce(doc.access -> 'moderator_roles', '[]'),
            'moderators', coalesce(doc.access -> 'moderator_roles', '[]'))
        INTO members
        FROM jsonb_array_elements(coalesce(doc.access -> 'groups', '[]')) g
        WHERE g ->> 'id' IS NOT NULL AND jsonb_typeof(g -> 'roles') = 'array';

        -- What each list held in force: its record's groups, unless one of them has @everyone.
        SELECT coalesce(min(r -> 'groups' #>> '{}') FILTER (WHERE r ->> 'scope' = 'github.filing_trusted'), '["staff"]')::jsonb,
            coalesce(min(r -> 'groups' #>> '{}') FILTER (WHERE r ->> 'scope' = 'github.filing_only'), '[]')::jsonb
        INTO trusted, only_in
        FROM jsonb_array_elements(lists) r
        WHERE jsonb_typeof(r -> 'groups') = 'array' AND NOT EXISTS (
            SELECT FROM jsonb_each(members) m WHERE r -> 'groups' ? m.key AND m.value ? doc.guild_id::text);

        new_mode := '{}';
        new_scopes := '{}';
        IF doc.mode = 'on' THEN
            IF only_in <> '[]' THEN
                new_mode := '{"mode": "trusted"}';
            END IF;
        ELSE
            named := trusted;
            single := '[]';
            IF only_in <> '[]' THEN
                -- A group in both; Moderators, who are staff, also where the other list has Staff.
                SELECT coalesce(jsonb_agg(g ORDER BY g), '[]') INTO named
                FROM jsonb_object_keys(members) g
                WHERE (trusted ? g OR g = 'moderators' AND trusted ? 'staff') AND (only_in ? g OR g = 'moderators' AND only_in ? 'staff')
                    AND NOT (g = 'moderators' AND trusted ? 'staff' AND only_in ? 'staff');
                -- The roles in both that those groups don't have, as many as a list takes.
                SELECT coalesce(jsonb_agg(role), '[]') INTO single FROM (
                    SELECT role FROM jsonb_each(members) m, jsonb_array_elements_text(m.value) role
                    GROUP BY role
                    HAVING bool_or(trusted ? m.key) AND bool_or(only_in ? m.key) AND NOT bool_or(named ? m.key)
                    ORDER BY role LIMIT 25
                ) roles;
            END IF;
            IF only_in <> '[]' AND named = '[]' AND single = '[]' THEN
                new_mode := '{"mode": "off"}';
            ELSE
                SELECT jsonb_build_object('scopes', coalesce(jsonb_agg(r ORDER BY n), '[]') || jsonb_build_array(
                    jsonb_build_object('scope', 'github.filing_only', 'groups', named, 'roles', single)))
                INTO new_scopes
                FROM jsonb_array_elements(lists) WITH ORDINALITY AS list (r, n)
                WHERE r ->> 'scope' IS DISTINCT FROM 'github.filing_only';
            END IF;
        END IF;

        WITH written AS (
            UPDATE guild_settings AS cur
            SET value = cur.value || next.change, version = cur.version + 1, updated_at = now(), updated_by = NULL
            FROM (VALUES ('filing', new_mode), ('access', new_scopes)) next (grp, change)
            WHERE cur.guild_id = doc.guild_id AND cur.grp = next.grp AND cur.value || next.change <> cur.value
            RETURNING cur.guild_id, cur.grp, cur.version, cur.value, cur.updated_at
        )
        INSERT INTO guild_settings_audit (guild_id, grp, version, value, via, at)
        SELECT guild_id, grp, version, value, 'upgrade', updated_at FROM written;
    END LOOP;
END $$;
-- +goose StatementEnd

-- +goose Down

-- The version before knows no role of a list's own, and reads filing_only in the mode on too, where one without
-- a group is everyone. It ignores a document it finds a mistake in, and that makes on everyone as well. So trusted
-- never becomes on: it stays, with the groups of filing_only in filing_trusted too, which are the same members, and with
-- a document ignored only the owner and administrators, who are staff. The price is that they file past the limits. It becomes off where the document or a list
-- can't be read here, or filing_only names no group. on loses the list, everyone filed already. Nobody else files who
-- didn't; a member there by a role alone doesn't any more.
-- +goose StatementBegin
DO $$
DECLARE
    doc record;
    names jsonb; -- the groups there are
    only_in jsonb; -- filing_only's groups; [] none, or not in force
    new_mode jsonb;
    new_scopes jsonb;
BEGIN
    IF col_description('guild_settings'::regclass, (SELECT attnum FROM pg_attribute
        WHERE attrelid = 'guild_settings'::regclass AND attname = 'value')) IS NULL THEN
        RETURN;
    END IF;
    COMMENT ON COLUMN guild_settings.value IS NULL;

    FOR doc IN
        SELECT f.guild_id, f.value ->> 'mode' AS mode, a.value AS access,
            CASE jsonb_typeof(a.value -> 'scopes') WHEN 'array' THEN a.value -> 'scopes' ELSE '[]' END AS lists
        FROM guild_settings f LEFT JOIN guild_settings a ON a.guild_id = f.guild_id AND a.grp = 'access'
        WHERE f.grp = 'filing' AND f.value ->> 'mode' IN ('trusted', 'on')
    LOOP
        new_mode := '{}';
        new_scopes := '{}';
        IF doc.mode = 'on' THEN
            SELECT jsonb_build_object('scopes', coalesce(jsonb_agg(r ORDER BY n), '[]')) INTO new_scopes
            FROM jsonb_array_elements(doc.lists) WITH ORDINALITY AS list (r, n)
            WHERE r ->> 'scope' IS DISTINCT FROM 'github.filing_only' OR r -> 'groups' = '[]';
            IF doc.lists = '[]' THEN
                new_scopes := '{}';
            END IF;
        ELSE
            SELECT '["staff", "moderators"]' || coalesce(jsonb_agg(g -> 'id') FILTER (WHERE jsonb_typeof(g -> 'id') = 'string'), '[]') INTO names
            FROM jsonb_array_elements(CASE jsonb_typeof(doc.access -> 'groups') WHEN 'array' THEN doc.access -> 'groups' ELSE '[]' END) g;
            SELECT coalesce(min(r -> 'groups' #>> '{}'), '[]')::jsonb INTO only_in
            FROM jsonb_array_elements(doc.lists) r
            WHERE r ->> 'scope' = 'github.filing_only' AND NOT coalesce(r -> 'roles' ? doc.guild_id::text, false)
                AND NOT EXISTS (
                    SELECT FROM jsonb_array_elements(CASE jsonb_typeof(doc.access -> 'groups') WHEN 'array' THEN doc.access -> 'groups' ELSE '[]' END) g
                    WHERE r -> 'groups' ? (g ->> 'id') AND g -> 'roles' ? doc.guild_id::text);
            IF only_in = '[]' OR EXISTS ( -- a part that is no list
                SELECT FROM unnest(ARRAY['staff_roles', 'moderator_roles', 'groups', 'grants', 'scopes']) k
                WHERE jsonb_typeof(coalesce(doc.access -> k, '[]')) <> 'array'
            ) OR EXISTS ( -- a group without an ID or roles
                SELECT FROM jsonb_array_elements(CASE jsonb_typeof(doc.access -> 'groups') WHEN 'array' THEN doc.access -> 'groups' ELSE '[]' END) g
                WHERE jsonb_typeof(g -> 'id') IS DISTINCT FROM 'string' OR jsonb_typeof(g -> 'roles') IS DISTINCT FROM 'array'
            ) OR EXISTS ( -- a record whose groups are no list, or with one that isn't there
                SELECT FROM jsonb_array_elements(doc.lists
                    || CASE jsonb_typeof(doc.access -> 'grants') WHEN 'array' THEN doc.access -> 'grants' ELSE '[]' END) r
                WHERE jsonb_typeof(coalesce(r -> 'groups', '[]')) <> 'array' OR NOT names @> (r -> 'groups')
            ) THEN
                new_mode := '{"mode": "off"}';
            ELSE
                SELECT jsonb_build_object('scopes',
                    coalesce(jsonb_agg(r ORDER BY n) FILTER (WHERE r ->> 'scope' IS DISTINCT FROM 'github.filing_only'), '[]')
                    || jsonb_build_array(jsonb_build_object('scope', 'github.filing_trusted', 'groups', only_in))
                    || jsonb_agg(r ORDER BY n) FILTER (WHERE r ->> 'scope' = 'github.filing_only'))
                INTO new_scopes
                FROM jsonb_array_elements(doc.lists) WITH ORDINALITY AS list (r, n)
                WHERE r ->> 'scope' IS DISTINCT FROM 'github.filing_trusted';
            END IF;
        END IF;

        WITH written AS (
            UPDATE guild_settings AS cur
            SET value = cur.value || next.change, version = cur.version + 1, updated_at = now(), updated_by = NULL
            FROM (VALUES ('filing', new_mode), ('access', new_scopes)) next (grp, change)
            WHERE cur.guild_id = doc.guild_id AND cur.grp = next.grp AND cur.value || next.change <> cur.value
            RETURNING cur.guild_id, cur.grp, cur.version, cur.value, cur.updated_at
        )
        INSERT INTO guild_settings_audit (guild_id, grp, version, value, via, at)
        SELECT guild_id, grp, version, value, 'upgrade', updated_at FROM written;
    END LOOP;
END $$;
-- +goose StatementEnd
