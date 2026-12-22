-- name: CreateEmailToken :exec
INSERT INTO email_tokens (token_hash, user_id, purpose, expires_at)
VALUES (?, ?, ?, ?);

-- name: GetEmailToken :one
SELECT * FROM email_tokens
WHERE token_hash = ? AND purpose = ? AND expires_at > unixepoch();

-- name: ClaimEmailToken :one
-- Claims a live token for one call: the row is gone by the time the caller acts
-- on it, so a token can only ever be used once. Returns the owner, or no rows
-- when the token is unknown, expired or of the wrong purpose.
DELETE FROM email_tokens
WHERE token_hash = ? AND purpose = ? AND expires_at > unixepoch()
RETURNING user_id;

-- name: DeleteEmailToken :exec
DELETE FROM email_tokens WHERE token_hash = ?;

-- name: DeleteEmailTokensForUser :exec
DELETE FROM email_tokens WHERE user_id = ?;

-- name: DeleteEmailTokensByPurpose :exec
DELETE FROM email_tokens WHERE user_id = ? AND purpose = ?;
