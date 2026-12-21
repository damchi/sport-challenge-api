-- Back to the schema of 000039. A typed WOD or a result is never rewritten:
-- rather than erase a format, rounds or reps silently, the migration fails,
-- changing nothing, once a WOD or a result has one.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wods WHERE format IS NOT NULL) THEN
        RAISE EXCEPTION 'a WOD has a format: remove it before rolling 000040 back';
    END IF;
    IF EXISTS (SELECT 1 FROM wod_results WHERE rounds IS NOT NULL OR reps IS NOT NULL) THEN
        RAISE EXCEPTION 'a WOD result has rounds or reps: remove them before rolling 000040 back';
    END IF;
END
$$;

ALTER TABLE wod_parts ADD CONSTRAINT wod_parts_id_wod_id_key UNIQUE (id, wod_id);

CREATE TABLE wod_result_parts (
    activity_id uuid    NOT NULL,
    wod_id      uuid    NOT NULL,
    wod_part_id uuid    NOT NULL,
    reps        integer NOT NULL,
    PRIMARY KEY (activity_id, wod_part_id),
    CONSTRAINT wod_result_parts_result_fkey FOREIGN KEY (activity_id, wod_id)
        REFERENCES wod_results (activity_id, wod_id) ON DELETE CASCADE,
    CONSTRAINT wod_result_parts_wod_part_fkey FOREIGN KEY (wod_part_id, wod_id)
        REFERENCES wod_parts (id, wod_id) ON DELETE CASCADE,
    CONSTRAINT wod_result_parts_reps_check CHECK (reps BETWEEN 0 AND 10000)
);
CREATE INDEX wod_result_parts_wod_part_id_idx ON wod_result_parts (wod_part_id);

ALTER TABLE wod_results
    DROP COLUMN reps,
    DROP COLUMN rounds;

-- The mode of a part of 000038, empty.
ALTER TABLE wod_parts
    DROP CONSTRAINT wod_parts_time_cap_by_score_type,
    ADD COLUMN fixed_duration_seconds integer,
    ADD COLUMN reps_counted boolean NOT NULL DEFAULT false,
    ADD COLUMN target_reps integer,
    ADD CONSTRAINT wod_parts_fixed_duration_seconds_check CHECK (fixed_duration_seconds BETWEEN 1 AND 14400),
    ADD CONSTRAINT wod_parts_target_reps_check CHECK (target_reps BETWEEN 1 AND 10000),
    ADD CONSTRAINT wod_parts_fixed_duration_by_score_type CHECK (score_type IS NULL OR fixed_duration_seconds IS NULL),
    ADD CONSTRAINT wod_parts_reps_counted_by_fixed_duration CHECK (NOT reps_counted OR fixed_duration_seconds IS NOT NULL),
    ADD CONSTRAINT wod_parts_target_reps_by_time_cap
        CHECK ((target_reps IS NOT NULL) = (score_type IS NULL AND time_cap_seconds IS NOT NULL)),
    ADD CONSTRAINT wod_parts_time_cap_by_score_type
        CHECK (time_cap_seconds IS NULL OR score_type IS NOT DISTINCT FROM 'time'
            OR (score_type IS NULL AND fixed_duration_seconds IS NULL));

ALTER TABLE wods
    DROP CONSTRAINT wods_time_cap_by_format,
    DROP COLUMN duration_seconds,
    DROP COLUMN variant,
    DROP COLUMN format;
