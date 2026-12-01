-- The CrossFit challenge (SC-API-254, README §2.1, §2.3, §2.5, §5.4).

-- Its two fixed categories, Attendance and WOD, in positions 6 and 7 (time 1,
-- distance 2, elimination 3, points 4, elevation 5), added at the end so that
-- no position stored, nor any frozen result, changes. Neither has settings.
ALTER TABLE categories DROP CONSTRAINT categories_type_check;
ALTER TABLE categories
    ADD CONSTRAINT categories_type_check CHECK (type IN ('cumulative_time', 'cumulative_distance', 'elimination', 'points', 'cumulative_elevation', 'attendance', 'wod'));
ALTER TABLE categories DROP CONSTRAINT categories_position_check;
ALTER TABLE categories
    ADD CONSTRAINT categories_position_check CHECK (position BETWEEN 1 AND 7);

-- The WODs its creators publish, at most one per local day of the challenge.
-- The day is in the window of the challenge: checked by the service, which
-- knows its time zone.
CREATE TABLE wods (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    -- No cascade: a challenge is only soft-deleted.
    challenge_id uuid        NOT NULL REFERENCES challenges (id),
    -- Local day of the challenge (its time zone), not an instant.
    day          date        NOT NULL,
    -- An absent title is NULL, never empty.
    title        text,
    description  text        NOT NULL,
    -- No cascade: a deleted account is anonymized, its WODs stay in their
    -- challenge, like the challenges it created.
    created_by   uuid        NOT NULL REFERENCES users (id),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT wods_title_check CHECK (char_length(title) BETWEEN 1 AND 80),
    CONSTRAINT wods_description_check CHECK (char_length(description) BETWEEN 1 AND 2000),
    -- One WOD per challenge and day (Q3). Its index also serves the list of
    -- the WODs of a challenge, by day.
    CONSTRAINT wods_challenge_day_key UNIQUE (challenge_id, day)
);

CREATE TRIGGER wods_set_updated_at
    BEFORE UPDATE ON wods
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- The 1 to 10 parts of a WOD, each with its score type (Q4). Whether a WOD
-- has at least one part is checked by the service, which writes them with it.
CREATE TABLE wod_parts (
    id               uuid     PRIMARY KEY DEFAULT gen_random_uuid(),
    -- Cascade: the parts belong to the WOD, deleted with it.
    wod_id           uuid     NOT NULL REFERENCES wods (id) ON DELETE CASCADE,
    position         smallint NOT NULL,
    description      text     NOT NULL,
    score_type       text     NOT NULL,
    -- Optional time cap of a part for time, up to 4 h (Q6).
    time_cap_seconds integer,
    -- Unit of a load, chosen by the creator (Q4); the score is kept in grams.
    load_unit        text,
    CONSTRAINT wod_parts_position_check CHECK (position BETWEEN 1 AND 10),
    CONSTRAINT wod_parts_description_check CHECK (char_length(description) BETWEEN 1 AND 2000),
    CONSTRAINT wod_parts_score_type_check
        CHECK (score_type IN ('time', 'rounds_reps', 'reps', 'calories', 'load', 'height_distance')),
    CONSTRAINT wod_parts_time_cap_seconds_check CHECK (time_cap_seconds BETWEEN 1 AND 14400),
    CONSTRAINT wod_parts_time_cap_by_score_type CHECK (score_type = 'time' OR time_cap_seconds IS NULL),
    CONSTRAINT wod_parts_load_unit_check CHECK (load_unit IN ('kg', 'lbs')),
    CONSTRAINT wod_parts_load_unit_by_score_type CHECK ((score_type = 'load') = (load_unit IS NOT NULL)),
    -- Its index also serves the parts of a WOD, in order, and the cascade.
    CONSTRAINT wod_parts_wod_position_key UNIQUE (wod_id, position)
);
