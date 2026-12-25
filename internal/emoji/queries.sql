-- name: LockSuggestions :exec
-- First in the transaction of a new suggestion, so that the ones it counts and compares with stay
-- until it commits.
SELECT pg_advisory_xact_lock(hashtextextended('emoji_suggestions', sqlc.arg(guild_id)::bigint));

-- name: SuggestionWithImage :one
-- The waiting suggestion of an image.
SELECT user_id, name FROM emoji_suggestions WHERE guild_id = $1 AND sha256 = $2;

-- name: CountSuggestions :one
-- How many wait besides the member's own.
SELECT count(*) FROM emoji_suggestions WHERE guild_id = $1 AND user_id <> $2;

-- name: DeleteOwnSuggestion :execrows
DELETE FROM emoji_suggestions WHERE guild_id = $1 AND user_id = $2;

-- name: InsertSuggestion :exec
INSERT INTO emoji_suggestions (guild_id, user_id, name, animated, image, sha256, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: ListSuggestions :many
-- Those waiting, oldest first, without their images.
SELECT id, user_id, name, animated, sha256, created_at FROM emoji_suggestions WHERE guild_id = $1 ORDER BY id;

-- name: SuggestionImage :one
-- By both, as an address with the ID alone could name another image after a restored dump.
SELECT image FROM emoji_suggestions WHERE guild_id = $1 AND id = $2 AND sha256 = $3;

-- name: DeclineSuggestion :one
DELETE FROM emoji_suggestions WHERE guild_id = $1 AND id = $2 RETURNING name;

-- name: DeleteOldSuggestions :execrows
DELETE FROM emoji_suggestions WHERE guild_id = $1 AND created_at < $2;

-- name: DeleteMemberSuggestions :exec
DELETE FROM emoji_suggestions WHERE user_id = $1;
