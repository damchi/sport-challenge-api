-- Recreates the catalogue of exercises and the repetitions as 000024 and
-- 000025 left them, empty but for the reference data: the up refuses to drop
-- any repetition, so there is none to restore.
CREATE TABLE exercises (
    code       text    PRIMARY KEY,
    sport_code text    NOT NULL REFERENCES sports (code),
    position   integer NOT NULL,
    CONSTRAINT exercises_code_check CHECK (code ~ '^[a-z][a-z0-9_]*$'),
    CONSTRAINT exercises_position_check CHECK (position > 0),
    CONSTRAINT exercises_sport_position_key UNIQUE (sport_code, position)
);

INSERT INTO exercises (code, sport_code, position) VALUES
    ('burpee',           'crossfit', 1),
    ('wall_ball',        'crossfit', 2),
    ('air_squat',        'crossfit', 3),
    ('push_up',          'crossfit', 4),
    ('pull_up',          'crossfit', 5),
    ('box_jump',         'crossfit', 6),
    ('double_under',     'crossfit', 7),
    ('kettlebell_swing', 'crossfit', 8),
    ('thruster',         'crossfit', 9),
    ('sit_up',           'crossfit', 10)
ON CONFLICT (code) DO NOTHING;

CREATE TABLE activity_repetitions (
    activity_id   uuid    NOT NULL REFERENCES activities (id) ON DELETE CASCADE,
    exercise_code text    NOT NULL REFERENCES exercises (code),
    repetitions   integer NOT NULL,
    PRIMARY KEY (activity_id, exercise_code),
    CONSTRAINT activity_repetitions_repetitions_check CHECK (repetitions BETWEEN 0 AND 10000)
);
