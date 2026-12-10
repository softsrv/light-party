-- Keep the columns and CHECK in one atomic statement: neither can be installed alone.
ALTER TABLE designs
    ADD COLUMN ref_x1 DOUBLE PRECISION,
    ADD COLUMN ref_y1 DOUBLE PRECISION,
    ADD COLUMN ref_x2 DOUBLE PRECISION,
    ADD COLUMN ref_y2 DOUBLE PRECISION,
    ADD COLUMN ref_length DOUBLE PRECISION,
    ADD COLUMN ref_unit TEXT,
    ADD COLUMN photo_w INTEGER,
    ADD COLUMN photo_h INTEGER,
    ADD CONSTRAINT designs_reference_check CHECK (
        num_nonnulls(ref_x1, ref_y1, ref_x2, ref_y2, ref_length, ref_unit, photo_w, photo_h) = 0
        OR (
            ref_x1 BETWEEN 0 AND 1 AND ref_y1 BETWEEN 0 AND 1
            AND ref_x2 BETWEEN 0 AND 1 AND ref_y2 BETWEEN 0 AND 1
            AND ref_length BETWEEN 0.000001 AND 1e9
            AND ref_unit IN ('ft', 'm')
            AND photo_w BETWEEN 1 AND 1000000 AND photo_h BETWEEN 1 AND 1000000
        ) IS TRUE
    );
