-- name: CreateDesign :one
INSERT INTO designs (user_id, photo_id, name, submission_key)
SELECT p.user_id, p.id, sqlc.arg(name), sqlc.arg(submission_key)
FROM photos AS p
WHERE p.user_id = sqlc.arg(user_id) AND p.id = sqlc.arg(photo_id)
-- Return the original row even when a concurrent submission won the insert.
ON CONFLICT ON CONSTRAINT designs_submission_key_unique
DO UPDATE SET submission_key = EXCLUDED.submission_key
RETURNING *;

-- name: GetDesignForUser :one
SELECT * FROM designs WHERE id = $1 AND user_id = $2;

-- name: ListDesignsByPhoto :many
SELECT * FROM designs WHERE user_id = $1 AND photo_id = $2
ORDER BY created_at DESC, id DESC;

-- name: UpdateDesignPlacementsForUser :execrows
UPDATE designs
SET placements = sqlc.arg(placements),
    updated_at = CASE WHEN placements IS DISTINCT FROM sqlc.arg(placements) THEN now() ELSE updated_at END
WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id);
