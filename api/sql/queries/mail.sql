-- Mail (DAN-593): the log of what was sent, which is also what the limits
-- count; and what signed-in people are called.

-- LockMail makes counting and queueing mail one at a time for one key (an
-- account, a person, a recipient), so parallel calls cannot all pass a limit.
-- Released when the transaction ends.
-- name: LockMail :exec
SELECT pg_advisory_xact_lock(hashtextextended('nc:mail:' || sqlc.arg(key)::text, 0));

-- How many messages of one template were queued since a time, whatever became
-- of them: for an account, by a person or token, and to a recipient.
-- name: CountMailSince :one
SELECT (SELECT COUNT(*) FROM mail_log m WHERE m.account_id = sqlc.narg(account_id)::int
          AND m.template = sqlc.arg(template)::text AND m.created_at > sqlc.arg(since)::timestamptz)::int AS by_account,
       (SELECT COUNT(*) FROM mail_log m WHERE m.triggered_by = sqlc.arg(triggered_by)::text
          AND m.template = sqlc.arg(template)::text AND m.created_at > sqlc.arg(since)::timestamptz)::int AS by_actor,
       (SELECT COUNT(*) FROM mail_log m WHERE m.recipient_key = sqlc.arg(recipient_key)::text
          AND m.template = sqlc.arg(template)::text AND m.created_at > sqlc.arg(since)::timestamptz)::int AS by_recipient;

-- name: InsertMail :one
INSERT INTO mail_log (template, recipient, recipient_key, account_id, triggered_by, created_at, updated_at)
VALUES (sqlc.arg(template), sqlc.arg(recipient), sqlc.arg(recipient_key), sqlc.narg(account_id), sqlc.arg(triggered_by), sqlc.arg(at), sqlc.arg(at))
RETURNING mail_id;

-- What became of a message. Only a queued one can change, so an answer that
-- comes in late never rewrites how it ended. While it is queued the reason is
-- why the last attempt did not work.
-- name: UpdateMail :execrows
UPDATE mail_log
SET status = sqlc.arg(status)::text, reason = sqlc.arg(reason)::text, attempts = sqlc.arg(attempts)::int, updated_at = sqlc.arg(at)::timestamptz,
    sent_at = CASE WHEN sqlc.arg(status)::text = 'sent' THEN sqlc.arg(at)::timestamptz END
WHERE mail_id = sqlc.arg(mail_id) AND status = 'queued';

-- Messages still queued from before a time belong to a server that stopped
-- without saying so: no queue holds them any more.
-- name: FailLostMail :execrows
UPDATE mail_log SET status = 'failed', reason = sqlc.arg(reason)::text, updated_at = sqlc.arg(at)::timestamptz
WHERE status = 'queued' AND created_at < sqlc.arg(before)::timestamptz;

-- The log, newest first. before_id is the last id of the previous page (0 to
-- start).
-- name: ListMail :many
SELECT mail_id, template, recipient, account_id, triggered_by, status, reason, attempts, created_at, updated_at, sent_at
FROM mail_log
WHERE (sqlc.arg(before_id)::bigint = 0 OR mail_id < sqlc.arg(before_id)::bigint)
  AND (sqlc.narg(account_id)::int IS NULL OR account_id = sqlc.narg(account_id)::int)
  AND (sqlc.arg(status)::text = '' OR status = sqlc.arg(status)::text)
ORDER BY mail_id DESC
LIMIT sqlc.arg(row_limit)::int;

-- A value the provider did not give this time leaves the stored one.
-- name: SavePerson :exec
INSERT INTO people (user_id, name, email)
VALUES (sqlc.arg(user_id), sqlc.arg(name), sqlc.arg(email))
ON CONFLICT (user_id) DO UPDATE
SET name = COALESCE(NULLIF(EXCLUDED.name, ''), people.name),
    email = COALESCE(NULLIF(EXCLUDED.email, ''), people.email),
    updated_at = now();

-- What the members of one account are called. Reads through the membership,
-- so it can never answer for someone outside the account.
-- name: ListAccountPeople :many
SELECT p.user_id, p.name, p.email
FROM account_members m
JOIN people p ON p.user_id = m.user_id
WHERE m.account_id = $1;
