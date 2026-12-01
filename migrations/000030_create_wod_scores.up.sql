-- The scores an activity carries for the parts of a WOD (SC-API-255,
-- README §2.5, §5.4). One WOD per local day and per challenge is checked by
-- the service, which knows the time zone of the challenge (SC-API-282).

-- Targets of the composite foreign keys of wod_scores: an activity is only
-- referenced together with its user, a part together with its score type.
-- Plain ADD CONSTRAINT: it locks activities (ACCESS EXCLUSIVE, reads
-- included) while the index is built, well under a second at production
-- sizes (see 000011); CONCURRENTLY is not worth two more migrations here.
ALTER TABLE activities
    ADD CONSTRAINT activities_id_user_id_key UNIQUE (id, user_id);
ALTER TABLE wod_parts
    ADD CONSTRAINT wod_parts_id_score_type_key UNIQUE (id, score_type);

CREATE TABLE wod_scores (
    activity_id        uuid    NOT NULL,
    -- The user of the activity, for one score per user and part (Q3).
    user_id            uuid    NOT NULL,
    wod_part_id        uuid    NOT NULL,
    -- The score type of the part, which says which values are set.
    score_type         text    NOT NULL,
    -- Seconds, for a part for time finished within its cap.
    time_seconds       integer,
    rounds             integer,
    -- Reps of a part for reps or rounds and reps, or done at the cap of a
    -- part for time not finished (Q2).
    reps               integer,
    calories           integer,
    -- Kept in grams whatever the unit of the part, so that a kg <-> lbs
    -- conversion changes neither the value nor its bound.
    load_grams         integer,
    height_distance_cm integer,
    -- Rx if checked, Scaled otherwise (Q5).
    rx                 boolean NOT NULL,
    -- At most one score per activity and part. Its index also serves the
    -- cascade from activities and the scores of an activity.
    PRIMARY KEY (activity_id, wod_part_id),
    -- Cascade: the scores belong to the activity. The deletion of an account
    -- deletes its activities, and their scores with them; an activity only
    -- marked deleted (deleted_at) keeps its row, so the service deletes its
    -- scores itself.
    CONSTRAINT wod_scores_activity_fkey FOREIGN KEY (activity_id, user_id)
        REFERENCES activities (id, user_id) ON DELETE CASCADE,
    -- Cascade: deleting a WOD, or one of its parts, deletes their scores
    -- (README §2.12). Changing the score type of a scored part is refused
    -- until the service has deleted its scores.
    CONSTRAINT wod_scores_wod_part_fkey FOREIGN KEY (wod_part_id, score_type)
        REFERENCES wod_parts (id, score_type) ON DELETE CASCADE,
    -- A WOD is scored once per user (Q3). Its index also serves the
    -- leaderboard of a WOD (SC-API-269) and the cascade from wod_parts.
    CONSTRAINT wod_scores_wod_part_user_key UNIQUE (wod_part_id, user_id),
    -- Technical bounds (Q6).
    CONSTRAINT wod_scores_time_seconds_check CHECK (time_seconds BETWEEN 1 AND 14400),
    CONSTRAINT wod_scores_rounds_check CHECK (rounds BETWEEN 0 AND 10000),
    CONSTRAINT wod_scores_reps_check CHECK (reps BETWEEN 0 AND 10000),
    CONSTRAINT wod_scores_calories_check CHECK (calories BETWEEN 1 AND 10000),
    CONSTRAINT wod_scores_load_grams_check CHECK (load_grams BETWEEN 1 AND 500000),
    CONSTRAINT wod_scores_height_distance_cm_check CHECK (height_distance_cm BETWEEN 1 AND 1000000),
    -- Rounds and reps may be 0 each, not both; reps alone are positive.
    CONSTRAINT wod_scores_rounds_reps_positive CHECK (rounds + reps > 0),
    CONSTRAINT wod_scores_reps_positive CHECK (score_type = 'rounds_reps' OR reps > 0),
    -- The values set by score type: a time or, at the cap, reps; rounds and
    -- reps; or the single value of the type.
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
