-- name: Claim :one
-- Starts a quote of a message; no row when it has one, or its author refuses others' quotes.
INSERT INTO quotes (guild_id, message_id, channel_id, author_id, quoted_by, state, look_at, since, created_at)
SELECT sqlc.arg(guild_id)::bigint, sqlc.arg(message_id)::bigint, sqlc.arg(channel_id)::bigint, sqlc.arg(author_id)::bigint,
       sqlc.arg(quoted_by)::bigint, 'making', sqlc.arg(until)::timestamptz, sqlc.arg(at)::timestamptz, sqlc.arg(at)::timestamptz
WHERE sqlc.arg(author_id)::bigint = sqlc.arg(quoted_by)::bigint OR NOT EXISTS (
    SELECT FROM quote_optouts o WHERE o.guild_id = sqlc.arg(guild_id)::bigint AND o.user_id = sqlc.arg(author_id)::bigint)
ON CONFLICT (message_id) WHERE state <> 'erasing' DO NOTHING
RETURNING id;

-- name: Posted :one
-- The message's quote that is up; no row without one.
SELECT coalesce(quote_id, 0)::bigint AS quote_id FROM quotes WHERE message_id = $1 AND state = 'up';

-- name: OriginalOf :one
-- The message a quote that is up is of; no row for any other message.
SELECT message_id FROM quotes WHERE quote_id = $1 AND state = 'up';

-- name: Attach :execrows
-- The answer the quote is about to be put in; 0 rows when it was called off meanwhile.
UPDATE quotes SET quote_id = sqlc.arg(quote_id)::bigint WHERE id = $1 AND state = 'making';

-- name: Confirm :execrows
-- The quote is posted; 0 rows when it was called off meanwhile, or its author refuses quotes since.
UPDATE quotes q SET state = 'up', look_at = NULL, since = $2
WHERE q.id = $1 AND q.state = 'making' AND (q.author_id = q.quoted_by OR NOT EXISTS (
    SELECT FROM quote_optouts o WHERE o.guild_id = q.guild_id AND o.user_id = q.author_id));

-- name: GiveUp :exec
-- A quote that failed, posted (quote_id) or not.
UPDATE quotes SET state = 'erasing', quote_id = coalesce(quote_id, sqlc.narg(quote_id)::bigint), look_at = sqlc.arg(at)::timestamptz,
                  since = sqlc.arg(at)::timestamptz
WHERE id = $1 AND state IN ('making', 'up');

-- name: Remove :exec
-- Has the job delete a quote. One without a row, a year old, gets one for as long as that takes.
INSERT INTO quotes AS q (guild_id, message_id, channel_id, author_id, quoted_by, quote_id, state, look_at, since, created_at)
VALUES ($1, $2, $3, $4, $5, sqlc.arg(quote_id)::bigint, 'erasing', sqlc.arg(at)::timestamptz, sqlc.arg(at)::timestamptz, sqlc.arg(at)::timestamptz)
ON CONFLICT (quote_id) DO UPDATE SET state = 'removing', look_at = EXCLUDED.look_at, since = EXCLUDED.since
WHERE q.state IN ('making', 'up');

-- name: MessagesDeleted :execrows
-- Messages were deleted: quotes go with their originals, and a quote staff deleted is gone.
UPDATE quotes
SET state = CASE WHEN message_id = ANY(sqlc.arg(ids)::bigint[]) THEN 'erasing' ELSE 'gone' END,
    quote_id = CASE WHEN message_id = ANY(sqlc.arg(ids)::bigint[]) THEN quote_id END,
    look_at = CASE WHEN message_id = ANY(sqlc.arg(ids)::bigint[]) THEN sqlc.arg(at)::timestamptz END,
    since = sqlc.arg(at)::timestamptz
WHERE message_id = ANY(sqlc.arg(ids)::bigint[]) AND state <> 'erasing' OR quote_id = ANY(sqlc.arg(ids)::bigint[]) AND state = 'up';

-- name: Newest :many
-- The originals of the newest quotes.
SELECT channel_id, message_id FROM quotes WHERE guild_id = $1 AND state IN ('making', 'up') ORDER BY id DESC LIMIT $2;

-- name: NextLook :one
-- The row the job looks at next.
SELECT id, state, channel_id, quote_id, look_at::timestamptz AS look_at FROM quotes
WHERE guild_id = $1 AND look_at IS NOT NULL ORDER BY look_at LIMIT 1;

-- name: Removed :exec
-- A quote being removed is off Discord; its message stays quoted.
UPDATE quotes SET state = 'gone', quote_id = NULL, look_at = NULL, since = sqlc.arg(at)::timestamptz WHERE id = $1 AND state = 'removing';

-- name: Erased :exec
DELETE FROM quotes WHERE id = $1 AND state IN ('making', 'erasing');

-- name: DeleteAgain :exec
-- When to try next to delete a quote.
UPDATE quotes SET state = CASE state WHEN 'making' THEN 'erasing' ELSE state END, look_at = sqlc.arg(at)::timestamptz
WHERE id = $1 AND state IN ('making', 'removing', 'erasing');

-- name: Waiting :one
-- The quotes the job has to delete, and since when the oldest waits.
SELECT count(*)::bigint AS waiting, coalesce(min(since), 'epoch')::timestamptz AS oldest FROM quotes
WHERE guild_id = $1 AND look_at IS NOT NULL AND state IN ('removing', 'erasing');

-- name: Expire :exec
-- Quotes stay up after a year, without their rows.
DELETE FROM quotes WHERE guild_id = $1 AND created_at < sqlc.arg(before)::timestamptz AND state IN ('up', 'gone');

-- name: Refuses :one
SELECT EXISTS (SELECT FROM quote_optouts WHERE guild_id = $1 AND user_id = $2);

-- name: Refuse :exec
INSERT INTO quote_optouts (guild_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: Allow :exec
DELETE FROM quote_optouts WHERE guild_id = $1 AND user_id = $2;

-- name: RemoveOthers :exec
-- Has the job delete what others quoted of a member.
UPDATE quotes SET state = 'removing', look_at = sqlc.arg(at)::timestamptz, since = sqlc.arg(at)::timestamptz
WHERE guild_id = $1 AND author_id = $2 AND quoted_by <> author_id AND state IN ('making', 'up');

-- name: DeleteGoneOf :exec
DELETE FROM quotes WHERE author_id = $1 AND state = 'gone';

-- name: EraseQuotesOf :exec
-- Has the job delete the quotes of a member; the rows no longer say whose they were.
UPDATE quotes SET state = 'erasing', author_id = 0, quoted_by = 0, look_at = now(), since = now() WHERE author_id = $1;

-- name: ForgetQuoter :exec
UPDATE quotes SET quoted_by = 0 WHERE quoted_by = $1;
