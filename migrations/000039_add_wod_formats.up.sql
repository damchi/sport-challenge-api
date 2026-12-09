-- Typed WODs (README §2.3, §2.5, decisions Q-A to Q-I of 2026-12-09,
-- SC-API-517): the creator picks the format of a WOD, which decides what a
-- participant enters. They replace the mode of a part of 000037 (fixed
-- duration, reps counted, reps to do) and the reps by part of 000038, which
-- nothing reads since SC-API-518. The crossfit branch is not in production:
-- no data to convert.

-- The format of a WOD, its variant and its duration. A WOD without a format
-- is of the model before typed WODs (parts with a score type), until
-- SC-API-494 makes the format required.
ALTER TABLE wods
    ADD COLUMN format text,
    ADD COLUMN variant text,
    ADD COLUMN duration_seconds integer,
    ADD CONSTRAINT wods_format_check CHECK (format IN ('amrap', 'for_time', 'emom', 'tabata')),
    -- An EMOM and a Tabata have a variant of their own (Q-B), the others
    -- none. "IS NOT NULL AND": a NULL variant must not let the check pass.
    ADD CONSTRAINT wods_variant_by_format CHECK (CASE format
        WHEN 'emom' THEN variant IS NOT NULL AND variant IN ('max_reps', 'death_by', 'cumulative_time')
        WHEN 'tabata' THEN variant IS NOT NULL AND variant IN ('total', 'lowest_interval')
        ELSE variant IS NULL END),
    -- 1 min to 4 h (Q-I).
    ADD CONSTRAINT wods_duration_seconds_check CHECK (duration_seconds BETWEEN 60 AND 14400),
    -- The time given of an AMRAP, to the second, and of an EMOM, in whole
    -- minutes (Q-I); none for the others (a Tabata is always 8 x (20 s of
    -- work, 10 s of rest)).
    ADD CONSTRAINT wods_duration_by_format CHECK (CASE format
        WHEN 'amrap' THEN duration_seconds IS NOT NULL
        WHEN 'emom' THEN duration_seconds IS NOT NULL AND duration_seconds % 60 = 0
        ELSE duration_seconds IS NULL END),
    -- The time cap of 000037 is that of a For Time only (README §5.4), never
    -- of a WOD without a format, which nothing gave one. IS NOT DISTINCT
    -- FROM: a NULL format must not let the check pass.
    ADD CONSTRAINT wods_time_cap_by_format CHECK (format IS NOT DISTINCT FROM 'for_time' OR time_cap_seconds IS NULL);

-- A part only describes the exercises of a typed WOD: the mode of 000037
-- goes, with its constraints, and the cap of a part is again that of a part
-- scored for time. IS NOT DISTINCT FROM: a NULL score type must not let the
-- check pass.
ALTER TABLE wod_parts
    DROP CONSTRAINT wod_parts_target_reps_by_time_cap,
    DROP CONSTRAINT wod_parts_reps_counted_by_fixed_duration,
    DROP CONSTRAINT wod_parts_fixed_duration_by_score_type,
    DROP CONSTRAINT wod_parts_time_cap_by_score_type,
    DROP COLUMN target_reps,
    DROP COLUMN reps_counted,
    DROP COLUMN fixed_duration_seconds,
    ADD CONSTRAINT wod_parts_time_cap_by_score_type
        CHECK (score_type IS NOT DISTINCT FROM 'time' OR time_cap_seconds IS NULL);

-- The result of a WOD: a time, rounds and reps, or reps, by the way its
-- format counts (Q-C), checked by the service; 0 to 10 000 (Q-I).
ALTER TABLE wod_results
    ADD COLUMN rounds integer,
    ADD COLUMN reps integer,
    ADD CONSTRAINT wod_results_rounds_check CHECK (rounds BETWEEN 0 AND 10000),
    ADD CONSTRAINT wod_results_reps_check CHECK (reps BETWEEN 0 AND 10000);

-- No reps by part any more; the key (id, wod_id) of wod_parts was only the
-- target of its foreign key.
DROP TABLE wod_result_parts;
ALTER TABLE wod_parts DROP CONSTRAINT wod_parts_id_wod_id_key;
