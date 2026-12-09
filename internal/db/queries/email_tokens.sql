-- name: CreateEmailToken :exec
INSERT INTO email_tokens (token_hash, user_id, purpose, expires_at)
VALUES (?, ?, ?, ?);

-- name: GetEmailToken :one
SELECT * FROM email_tokens
WHERE token_hash = ? AND purpose = ? AND expires_at > unixepoch();

-- name: DeleteEmailToken :exec
DELETE FROM email_tokens WHERE token_hash = ?;

-- name: DeleteEmailTokensForUser :exec
DELETE FROM email_tokens WHERE user_id = ?;

-- name: DeleteEmailTokensByPurpose :exec
DELETE FROM email_tokens WHERE user_id = ? AND purpose = ?;
