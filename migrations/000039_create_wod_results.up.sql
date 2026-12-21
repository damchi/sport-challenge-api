-- The result an activity carries for a whole WOD session (SC-API-490, Q-A,
-- Q-B, Q-D, Q-E of SC-API-488): its total time, the reps of its parts, and
-- Rx or Scaled. It comes next to the scores by part (000030), which it
-- replaces (SC-API-494); until then the service carries a WOD by one or the
-- other, never both. One WOD per local day and per challenge, the time cap of
-- the WOD and the mode of each part are checked by the service.

-- Target of the composite foreign key of wod_result_parts: a part is only
-- referenced together with its WOD, so that the parts of a result are those
-- of its WOD. wod_parts is small, the lock while the index is built is short.
ALTER TABLE wod_parts
    ADD CONSTRAINT wod_parts_id_wod_id_key UNIQUE (id, wod_id);

CREATE TABLE wod_results (
    activity_id  uuid    NOT NULL,
    -- The user of the activity, for one result per user and WOD.
    user_id      uuid    NOT NULL,
    wod_id       uuid    NOT NULL,
    -- Total time, from the start of the first part to the end of the last
    -- one (Q-A); NULL when the WOD was not finished within its time cap
    -- (Q-D), only allowed by the service when the WOD has one.
    time_seconds integer,
    -- Rx if checked, Scaled otherwise.
    rx           boolean NOT NULL,
    -- At most one result per activity and WOD. Its index also serves the
    -- results of an activity and the cascade from activities.
    PRIMARY KEY (activity_id, wod_id),
    -- Cascade: the result belongs to the activity. The deletion of an account
    -- deletes its activities, and their results with them; an activity only
    -- marked deleted (deleted_at) keeps its row, so the service deletes its
    -- results itself.
    CONSTRAINT wod_results_activity_fkey FOREIGN KEY (activity_id, user_id)
        REFERENCES activities (id, user_id) ON DELETE CASCADE,
    -- Cascade: deleting a WOD deletes its results (README §2.12).
    CONSTRAINT wod_results_wod_id_fkey FOREIGN KEY (wod_id)
        REFERENCES wods (id) ON DELETE CASCADE,
    -- A WOD is entered once per user. Its index also serves the leaderboard
    -- of a WOD (SC-API-491) and the cascade from wods.
    CONSTRAINT wod_results_wod_user_key UNIQUE (wod_id, user_id),
    -- Technical bound: 4 h, like a time cap.
    CONSTRAINT wod_results_time_seconds_check CHECK (time_seconds BETWEEN 1 AND 14400)
);

-- The reps of the parts of a result: those of a part of fixed duration whose
-- reps count (Q-B), and those done in a capped part not finished within its
-- cap (Q-E). A capped part finished has no row.
CREATE TABLE wod_result_parts (
    activity_id uuid    NOT NULL,
    wod_id      uuid    NOT NULL,
    wod_part_id uuid    NOT NULL,
    reps        integer NOT NULL,
    -- At most one value per activity and part. Its index also serves the
    -- parts of the results of an activity and the cascade from wod_results.
    PRIMARY KEY (activity_id, wod_part_id),
    -- Cascade: the reps belong to the result.
    CONSTRAINT wod_result_parts_result_fkey FOREIGN KEY (activity_id, wod_id)
        REFERENCES wod_results (activity_id, wod_id) ON DELETE CASCADE,
    -- A part of the WOD of the result. Cascade: deleting a part deletes its
    -- reps (README §2.12).
    CONSTRAINT wod_result_parts_wod_part_fkey FOREIGN KEY (wod_part_id, wod_id)
        REFERENCES wod_parts (id, wod_id) ON DELETE CASCADE,
    -- Technical bounds; a part may be entered with 0 reps.
    CONSTRAINT wod_result_parts_reps_check CHECK (reps BETWEEN 0 AND 10000)
);

-- The cascade from wod_parts, when a part is deleted.
CREATE INDEX wod_result_parts_wod_part_id_idx ON wod_result_parts (wod_part_id);
