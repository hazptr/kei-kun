-- name: Look :one
-- The cards' look, without the image.
SELECT accent, background, (image IS NOT NULL)::boolean AS has_image, image_rev, version
FROM level_cards WHERE guild_id = $1;

-- name: Image :one
-- The cards' uploaded background; no row without one.
SELECT image FROM level_cards WHERE guild_id = $1 AND image IS NOT NULL;

-- name: SaveLook :execrows
-- The cards' accent and a built-in background; an uploaded image stays. 0 rows when the look isn't
-- at version base any more.
INSERT INTO level_cards AS c (guild_id, accent, background, version)
VALUES (sqlc.arg(guild_id), sqlc.arg(accent), sqlc.arg(background), 1)
ON CONFLICT (guild_id) DO UPDATE
SET accent = EXCLUDED.accent, background = EXCLUDED.background, version = c.version + 1
WHERE c.version = sqlc.arg(base)::bigint;

-- name: SaveCustomLook :execrows
-- The cards' accent on the uploaded image: 0 rows without one, or when the look isn't at version
-- base any more.
UPDATE level_cards SET accent = sqlc.arg(accent), background = 'custom', version = version + 1
WHERE guild_id = sqlc.arg(guild_id) AND image IS NOT NULL AND version = sqlc.arg(base)::bigint;

-- name: SaveImage :exec
-- The uploaded background, in place of an earlier one; accent and background are a new row's.
INSERT INTO level_cards AS c (guild_id, accent, background, image, image_rev) VALUES ($1, $2, $3, $4, 1)
ON CONFLICT (guild_id) DO UPDATE
SET image = EXCLUDED.image, image_rev = c.image_rev + 1;

-- name: RemoveImage :execrows
-- Drops the uploaded background, cards using it going to builtin; 0 rows without one.
UPDATE level_cards
SET image = NULL, image_rev = image_rev + 1,
    background = CASE WHEN background = 'custom' THEN sqlc.arg(builtin)::text ELSE background END
WHERE guild_id = $1 AND image IS NOT NULL;
