-- name: CreatePhoto :one
INSERT INTO photos (id, user_id, storage_key, content_type, size_bytes, created_at)
VALUES ($1, $2, $3, $4, $5, NOW())
RETURNING *;

-- name: ListPhotosByUserID :many
SELECT * FROM photos WHERE user_id = $1 ORDER BY created_at DESC;

-- name: CountPhotosByUserID :one
SELECT COUNT(*) FROM photos WHERE user_id = $1;

-- name: GetPhotoForUser :one
SELECT * FROM photos WHERE id = $1 AND user_id = $2 LIMIT 1;

-- name: DeletePhotoForUser :one
DELETE FROM photos WHERE id = $1 AND user_id = $2 RETURNING *;
