-- Back to the schema of 000041: the format nullable again, the columns of a
-- part and the scores by part, empty, with the constraints they had.
ALTER TABLE wods ALTER COLUMN format DROP NOT NULL;

ALTER TABLE wod_parts
    ADD COLUMN score_type text,
    ADD COLUMN time_cap_seconds integer,
    ADD COLUMN load_unit text,
    ADD CONSTRAINT wod_parts_score_type_check
        CHECK (score_type IN ('time', 'rounds_reps', 'reps', 'calories', 'load', 'height_distance')),
    ADD CONSTRAINT wod_parts_time_cap_seconds_check CHECK (time_cap_seconds BETWEEN 1 AND 14400),
    ADD CONSTRAINT wod_parts_time_cap_by_score_type
        CHECK (score_type IS NOT DISTINCT FROM 'time' OR time_cap_seconds IS NULL),
    ADD CONSTRAINT wod_parts_load_unit_check CHECK (load_unit IN ('kg', 'lbs')),
    ADD CONSTRAINT wod_parts_load_unit_by_score_type
        CHECK ((score_type IS NOT DISTINCT FROM 'load') = (load_unit IS NOT NULL)),
    ADD CONSTRAINT wod_parts_id_score_type_key UNIQUE (id, score_type);

CREATE TABLE wod_scores (
    activity_id        uuid    NOT NULL,
    user_id            uuid    NOT NULL,
    wod_part_id        uuid    NOT NULL,
    score_type         text    NOT NULL,
    time_seconds       integer,
    rounds             integer,
    reps               integer,
    calories           integer,
    load_grams         integer,
    height_distance_cm integer,
    rx                 boolean NOT NULL,
    PRIMARY KEY (activity_id, wod_part_id),
    CONSTRAINT wod_scores_activity_fkey FOREIGN KEY (activity_id, user_id)
        REFERENCES activities (id, user_id) ON DELETE CASCADE,
    CONSTRAINT wod_scores_wod_part_fkey FOREIGN KEY (wod_part_id, score_type)
        REFERENCES wod_parts (id, score_type) ON DELETE CASCADE,
    CONSTRAINT wod_scores_wod_part_user_key UNIQUE (wod_part_id, user_id),
    CONSTRAINT wod_scores_time_seconds_check CHECK (time_seconds BETWEEN 1 AND 14400),
    CONSTRAINT wod_scores_rounds_check CHECK (rounds BETWEEN 0 AND 10000),
    CONSTRAINT wod_scores_reps_check CHECK (reps BETWEEN 0 AND 10000),
    CONSTRAINT wod_scores_calories_check CHECK (calories BETWEEN 1 AND 10000),
    CONSTRAINT wod_scores_load_grams_check CHECK (load_grams BETWEEN 1 AND 500000),
    CONSTRAINT wod_scores_height_distance_cm_check CHECK (height_distance_cm BETWEEN 1 AND 1000000),
    CONSTRAINT wod_scores_rounds_reps_positive CHECK (rounds + reps > 0),
    CONSTRAINT wod_scores_reps_positive CHECK (score_type = 'rounds_reps' OR reps > 0),
    CONSTRAINT wod_scores_values_by_score_type CHECK (CASE score_type
        WHEN 'time' THEN num_nonnulls(time_seconds, reps) = 1
            AND num_nonnulls(rounds, calories, load_grams, height_distance_cm) = 0
        WHEN 'rounds_reps' THEN num_nonnulls(rounds, reps) = 2
            AND num_nonnulls(time_seconds, calories, load_grams, height_distance_cm) = 0
        WHEN 'reps' THEN num_nonnulls(time_seconds, rounds, reps, calories, load_grams, height_distance_cm) = 1
            AND reps IS NOT NULL
        WHEN 'calories' THEN num_nonnulls(time_seconds, rounds, reps, calories, load_grams, height_distance_cm) = 1
            AND calories IS NOT NULL
        WHEN 'load' THEN num_nonnulls(time_seconds, rounds, reps, calories, load_grams, height_distance_cm) = 1
            AND load_grams IS NOT NULL
        WHEN 'height_distance' THEN num_nonnulls(time_seconds, rounds, reps, calories, load_grams, height_distance_cm) = 1
            AND height_distance_cm IS NOT NULL
        ELSE false
    END)
);
