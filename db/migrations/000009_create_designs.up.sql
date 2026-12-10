CREATE UNIQUE INDEX IF NOT EXISTS idx_photos_user_id_id ON photos (user_id, id);

CREATE TABLE IF NOT EXISTS designs (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id        UUID NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    photo_id       UUID NOT NULL,
    name           TEXT NOT NULL,
    submission_key UUID NOT NULL,
    placements     JSONB NOT NULL DEFAULT '[]',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT designs_photo_owner_fkey FOREIGN KEY (user_id, photo_id)
        REFERENCES photos (user_id, id) ON DELETE CASCADE,
    CONSTRAINT designs_submission_key_unique UNIQUE (user_id, photo_id, submission_key)
);
