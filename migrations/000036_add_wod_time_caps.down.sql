-- Back to the parts of 000029. Fails on the NOT NULL of score_type once a part
-- has none, deleting nothing: a WOD is never rewritten.
ALTER TABLE wod_parts
    DROP CONSTRAINT wod_parts_load_unit_by_score_type,
    ADD CONSTRAINT wod_parts_load_unit_by_score_type CHECK ((score_type = 'load') = (load_unit IS NOT NULL)),
    DROP CONSTRAINT wod_parts_time_cap_by_score_type,
    ADD CONSTRAINT wod_parts_time_cap_by_score_type CHECK (score_type = 'time' OR time_cap_seconds IS NULL),
    DROP CONSTRAINT wod_parts_target_reps_by_time_cap,
    DROP CONSTRAINT wod_parts_reps_counted_by_fixed_duration,
    DROP CONSTRAINT wod_parts_fixed_duration_by_score_type,
    DROP COLUMN target_reps,
    DROP COLUMN reps_counted,
    DROP COLUMN fixed_duration_seconds,
    ALTER COLUMN score_type SET NOT NULL;

ALTER TABLE wods DROP COLUMN time_cap_seconds;
