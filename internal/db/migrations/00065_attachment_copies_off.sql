-- owner: settings

-- +goose Up

-- modlog.attachment_copies was stored as true, its old default, while nothing copied anything. It is
-- off by default now, and off here, so that members' files are kept only once someone turns it on.
WITH written AS (
    UPDATE guild_settings
    SET value = value || jsonb_build_object('attachment_copies', false), version = version + 1, updated_at = now(), updated_by = NULL
    WHERE grp = 'modlog' AND value -> 'attachment_copies' = 'true'::jsonb
    RETURNING guild_id, grp, version, value, updated_at
)
INSERT INTO guild_settings_audit (guild_id, grp, version, value, via, at)
SELECT guild_id, grp, version, value, 'upgrade', updated_at FROM written;

-- +goose Down

-- Nothing to undo: false is valid in every version.
SELECT 1;
