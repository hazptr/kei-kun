-- name: LockSuggestions :exec
-- First in the transaction of a new suggestion, and of a vote's that takes some or sends its own back, so that the
-- ones counted and compared with stay until it commits.
SELECT pg_advisory_xact_lock(hashtextextended('emoji_suggestions', sqlc.arg(guild_id)::bigint));

-- name: SuggestionWithImage :one
-- The suggestion of an image that waits, or is in a vote that isn't over.
SELECT s.user_id, s.name, (s.vote_id IS NOT NULL)::boolean AS in_vote
FROM emoji_suggestions s LEFT JOIN emoji_votes v ON v.id = s.vote_id
WHERE s.guild_id = $1 AND s.sha256 = $2 AND v.final IS NOT TRUE;

-- name: CountSuggestions :one
-- How many wait besides the member's own.
SELECT count(*) FROM emoji_suggestions WHERE guild_id = $1 AND user_id <> sqlc.arg(user_id)::bigint AND vote_id IS NULL;

-- name: DeleteOwnSuggestion :execrows
DELETE FROM emoji_suggestions WHERE guild_id = $1 AND user_id = sqlc.arg(user_id)::bigint AND vote_id IS NULL;

-- name: InsertSuggestion :exec
INSERT INTO emoji_suggestions (guild_id, user_id, name, animated, image, sha256, created_at)
VALUES ($1, sqlc.arg(user_id)::bigint, $2, $3, $4, $5, $6);

-- name: ListSuggestions :many
-- Those waiting, oldest first, without their images.
SELECT id, user_id, name, animated, sha256, created_at FROM emoji_suggestions WHERE guild_id = $1 AND vote_id IS NULL ORDER BY id;

-- name: SuggestionImage :one
-- By both, as an address with the ID alone could name another image after a restored dump.
SELECT image FROM emoji_suggestions WHERE guild_id = $1 AND id = $2 AND sha256 = $3;

-- name: DeclineSuggestion :one
DELETE FROM emoji_suggestions WHERE guild_id = $1 AND id = $2 AND vote_id IS NULL RETURNING name;

-- name: DeclineSuggestions :many
DELETE FROM emoji_suggestions WHERE guild_id = $1 AND id = ANY (sqlc.arg(ids)::bigint[]) AND vote_id IS NULL RETURNING id, name;

-- name: DeleteOldSuggestions :execrows
DELETE FROM emoji_suggestions WHERE guild_id = $1 AND created_at < $2 AND vote_id IS NULL;

-- name: DeleteMemberSuggestions :exec
-- One in a vote that isn't over stays, for ForgetMember: the poll has it as an answer.
DELETE FROM emoji_suggestions s
WHERE s.user_id = sqlc.arg(user_id)::bigint
    AND (s.vote_id IS NULL OR EXISTS (SELECT 1 FROM emoji_votes v WHERE v.id = s.vote_id AND v.final));

-- name: ForgetMember :exec
UPDATE emoji_suggestions SET user_id = NULL WHERE user_id = sqlc.arg(user_id)::bigint;

-- name: UnfinishedVote :one
SELECT * FROM emoji_votes WHERE guild_id = $1 AND NOT final;

-- name: LastVote :one
-- The newest vote that is over.
SELECT * FROM emoji_votes WHERE guild_id = $1 AND final ORDER BY id DESC LIMIT 1;

-- name: ReadVote :one
SELECT * FROM emoji_votes WHERE id = $1;

-- name: OpenVotes :many
-- Those whose poll the job still reads, adds the winners of or deletes.
SELECT id FROM emoji_votes
WHERE guild_id = $1 AND message_id IS NOT NULL AND (NOT final OR adding OR delete_poll AND NOT poll_deleted) ORDER BY id;

-- name: InsertVote :one
-- No row while another isn't over.
INSERT INTO emoji_votes (guild_id, channel_id, started_at, ends_at, winners, delete_poll) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (guild_id) WHERE NOT final DO NOTHING RETURNING id;

-- name: PutInVote :execrows
UPDATE emoji_suggestions SET vote_id = sqlc.arg(vote_id)::bigint
WHERE guild_id = $1 AND id = ANY (sqlc.arg(ids)::bigint[]) AND vote_id IS NULL;

-- name: ListCandidates :many
-- A vote's suggestions, in the order of its poll's answers.
SELECT id, user_id, name, animated, sha256, votes, added, wins, refusal FROM emoji_suggestions WHERE vote_id = sqlc.arg(vote_id)::bigint ORDER BY id;

-- name: SetVotePoll :execrows
UPDATE emoji_votes SET message_id = sqlc.arg(message_id)::bigint, ends_at = $2 WHERE id = $1 AND message_id IS NULL;

-- name: EndVote :exec
-- Its end, when that is earlier.
UPDATE emoji_votes SET ends_at = least(ends_at, sqlc.arg(ends_at)::timestamptz) WHERE id = $1 AND NOT final;

-- name: FinishVote :execrows
UPDATE emoji_votes SET final = true, adding = winners > 0, ends_at = least(ends_at, sqlc.arg(ends_at)::timestamptz) WHERE id = $1 AND NOT final;

-- name: SetVotes :exec
UPDATE emoji_suggestions s SET votes = c.votes
FROM unnest(sqlc.arg(ids)::bigint[]) WITH ORDINALITY AS i (id, n)
JOIN unnest(sqlc.arg(votes)::integer[]) WITH ORDINALITY AS c (votes, n) ON c.n = i.n
WHERE s.id = i.id AND s.vote_id = sqlc.arg(vote_id)::bigint;

-- name: EndAdding :exec
-- The vote adds no more by itself.
UPDATE emoji_votes SET adding = false WHERE id = $1;

-- name: SetPollDeleted :exec
UPDATE emoji_votes SET poll_deleted = true WHERE id = $1;

-- name: LockUnfinishedVote :one
SELECT id FROM emoji_votes WHERE id = $1 AND NOT final FOR UPDATE;

-- name: DeleteNobodys :exec
-- Those of a vote whose members' data was deleted meanwhile.
DELETE FROM emoji_suggestions WHERE vote_id = sqlc.arg(vote_id)::bigint AND user_id IS NULL;

-- name: TakeFromVote :exec
-- Its suggestions wait again, since since when that is later than they were made.
UPDATE emoji_suggestions SET vote_id = NULL, created_at = greatest(created_at, sqlc.arg(since)::timestamptz)
WHERE vote_id = sqlc.arg(vote_id)::bigint;

-- name: DeleteVote :exec
DELETE FROM emoji_votes WHERE id = $1;

-- name: DeleteOldVotes :execrows
-- With their suggestions.
DELETE FROM emoji_votes WHERE guild_id = $1 AND ends_at < $2;

-- name: WinnerImage :one
-- A suggestion of a vote that is over.
SELECT s.name, s.added, s.image FROM emoji_suggestions s JOIN emoji_votes v ON v.id = s.vote_id
WHERE s.guild_id = $1 AND s.id = $2 AND v.final;

-- name: SetAdded :exec
UPDATE emoji_suggestions SET added = true, refusal = '' WHERE id = $1;

-- name: SetWins :exec
UPDATE emoji_suggestions SET wins = true WHERE id = ANY (sqlc.arg(ids)::bigint[]);

-- name: SetRefusals :exec
-- The first one stays.
UPDATE emoji_suggestions SET refusal = $1 WHERE id = ANY (sqlc.arg(ids)::bigint[]) AND NOT added AND refusal = '';

-- name: InsertVoteImage :exec
INSERT INTO emoji_vote_images (guild_id, name, vote_id, suggestion_id, made_at) VALUES ($1, $2, $3, $4, $5);

-- name: SetVoteImageEmoji :exec
UPDATE emoji_vote_images SET emoji_id = sqlc.arg(emoji_id)::bigint WHERE guild_id = $1 AND name = $2;

-- name: ListVoteImages :many
-- The emoji of a vote's images.
SELECT emoji_id::bigint AS emoji_id FROM emoji_vote_images WHERE vote_id = $1 AND emoji_id IS NOT NULL;

-- name: ListUnusedImages :many
-- The images whose suggestion isn't in their vote, or is gone.
SELECT i.name, i.emoji_id, i.made_at FROM emoji_vote_images i
WHERE i.guild_id = $1 AND NOT EXISTS (SELECT 1 FROM emoji_suggestions s WHERE s.id = i.suggestion_id AND s.vote_id = i.vote_id);

-- name: DeleteVoteImage :exec
DELETE FROM emoji_vote_images WHERE guild_id = $1 AND name = $2;

-- name: AddUses :exec
INSERT INTO emoji_use AS u (guild_id, day, emoji_id, uses)
SELECT sqlc.arg(guild_id)::bigint, (sqlc.arg(days)::date[])[e.n], e.id, (sqlc.arg(uses)::integer[])[e.n]
FROM unnest(sqlc.arg(emoji)::bigint[]) WITH ORDINALITY AS e (id, n)
ON CONFLICT (guild_id, day, emoji_id) DO UPDATE SET uses = u.uses + EXCLUDED.uses;

-- name: UsesBetween :many
-- Each emoji's uses in these days, and its first day with any; of emoji 0, the first day that was counted. The last
-- day leaves out what a clock that was ahead has stored.
SELECT emoji_id, sum(uses)::bigint AS uses, min(day)::date AS since FROM emoji_use
WHERE guild_id = $1 AND day BETWEEN sqlc.arg(since)::date AND sqlc.arg(until)::date GROUP BY emoji_id;

-- name: DeleteOldUses :execrows
DELETE FROM emoji_use WHERE guild_id = $1 AND day < sqlc.arg(before)::date;
