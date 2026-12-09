-- The time cap of a WOD, and its parts for time or of a fixed duration
-- (SC-API-489, decisions Q-B, Q-D and Q-E). They come beside the score types
-- of the parts, kept until those go (WOD-API-07): a part has a score type or
-- the fields of a fixed duration, never both. The tables are small.

-- Optional time cap of the WOD, up to 4 h (Q-D).
ALTER TABLE wods
    ADD COLUMN time_cap_seconds integer,
    ADD CONSTRAINT wods_time_cap_seconds_check CHECK (time_cap_seconds BETWEEN 1 AND 14400);

ALTER TABLE wod_parts
    ALTER COLUMN score_type DROP NOT NULL,
    -- The duration of a part, the same for everyone, up to 4 h (Q-B);
    -- without one, a part for time.
    ADD COLUMN fixed_duration_seconds integer,
    -- Whether the reps of a part of a fixed duration are entered (Q-B).
    ADD COLUMN reps_counted boolean NOT NULL DEFAULT false,
    -- The reps to do before the cap of a part for time (Q-E).
    ADD COLUMN target_reps integer,
    ADD CONSTRAINT wod_parts_fixed_duration_seconds_check CHECK (fixed_duration_seconds BETWEEN 1 AND 14400),
    ADD CONSTRAINT wod_parts_target_reps_check CHECK (target_reps BETWEEN 1 AND 10000),
    ADD CONSTRAINT wod_parts_fixed_duration_by_score_type CHECK (score_type IS NULL OR fixed_duration_seconds IS NULL),
    ADD CONSTRAINT wod_parts_reps_counted_by_fixed_duration CHECK (NOT reps_counted OR fixed_duration_seconds IS NOT NULL),
    -- The reps to do come with the cap of a part for time without a score
    -- type, and only with it.
    ADD CONSTRAINT wod_parts_target_reps_by_time_cap
        CHECK ((target_reps IS NOT NULL) = (score_type IS NULL AND time_cap_seconds IS NOT NULL)),
    -- The cap (Q6, Q-E): of a part for time, with the score type time or
    -- without a score type, never of a fixed duration. IS NOT DISTINCT FROM:
    -- a NULL score type must not let the check pass.
    DROP CONSTRAINT wod_parts_time_cap_by_score_type,
    ADD CONSTRAINT wod_parts_time_cap_by_score_type
        CHECK (time_cap_seconds IS NULL OR score_type IS NOT DISTINCT FROM 'time'
            OR (score_type IS NULL AND fixed_duration_seconds IS NULL)),
    -- The unit stays that of a part for load, never of one without a type.
    DROP CONSTRAINT wod_parts_load_unit_by_score_type,
    ADD CONSTRAINT wod_parts_load_unit_by_score_type
        CHECK ((score_type IS NOT DISTINCT FROM 'load') = (load_unit IS NOT NULL));
