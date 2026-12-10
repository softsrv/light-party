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
    ref_x1 = CASE WHEN sqlc.arg(replace_reference)::boolean THEN sqlc.narg(ref_x1) ELSE ref_x1 END,
    ref_y1 = CASE WHEN sqlc.arg(replace_reference)::boolean THEN sqlc.narg(ref_y1) ELSE ref_y1 END,
    ref_x2 = CASE WHEN sqlc.arg(replace_reference)::boolean THEN sqlc.narg(ref_x2) ELSE ref_x2 END,
    ref_y2 = CASE WHEN sqlc.arg(replace_reference)::boolean THEN sqlc.narg(ref_y2) ELSE ref_y2 END,
    ref_length = CASE WHEN sqlc.arg(replace_reference)::boolean THEN sqlc.narg(ref_length) ELSE ref_length END,
    ref_unit = CASE WHEN sqlc.arg(replace_reference)::boolean THEN sqlc.narg(ref_unit) ELSE ref_unit END,
    photo_w = CASE WHEN sqlc.arg(replace_reference)::boolean THEN sqlc.narg(photo_w) ELSE photo_w END,
    photo_h = CASE WHEN sqlc.arg(replace_reference)::boolean THEN sqlc.narg(photo_h) ELSE photo_h END,
    updated_at = CASE WHEN placements IS DISTINCT FROM sqlc.arg(placements)
      OR (sqlc.arg(replace_reference)::boolean AND
        ROW(ref_x1, ref_y1, ref_x2, ref_y2, ref_length, ref_unit, photo_w, photo_h) IS DISTINCT FROM
        ROW(sqlc.narg(ref_x1)::float8, sqlc.narg(ref_y1)::float8, sqlc.narg(ref_x2)::float8, sqlc.narg(ref_y2)::float8,
            sqlc.narg(ref_length)::float8, sqlc.narg(ref_unit)::text, sqlc.narg(photo_w)::int, sqlc.narg(photo_h)::int))
      THEN now() ELSE updated_at END
WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id);
