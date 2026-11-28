-- name: CreateAccountShare :one
INSERT INTO account_shares (
    id, account_id, token_hash, label, ciphertext, passcode_hash,
    has_password, has_totp, has_recovery_codes,
    max_views, view_count, expires_at, revoked_at, last_accessed_at, created_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, '', '', ?)
RETURNING *;

-- name: ListAccountSharesByAccount :many
SELECT * FROM account_shares
WHERE account_id = ?
ORDER BY created_at DESC;

-- name: GetAccountShareByID :one
SELECT * FROM account_shares
WHERE id = ?;

-- name: GetAccountShareByTokenHash :one
SELECT * FROM account_shares
WHERE token_hash = ?;

-- name: ConsumeAccountShare :one
UPDATE account_shares
SET view_count = view_count + 1,
    last_accessed_at = ?
WHERE token_hash = ?
  AND revoked_at = ''
  AND expires_at > ?
  AND (max_views = 0 OR view_count < max_views)
RETURNING *;

-- name: RevokeAccountShare :one
UPDATE account_shares
SET revoked_at = CASE WHEN revoked_at = '' THEN ? ELSE revoked_at END
WHERE id = ?
RETURNING *;

-- name: DeleteAccountShare :execrows
DELETE FROM account_shares
WHERE id = ?;
