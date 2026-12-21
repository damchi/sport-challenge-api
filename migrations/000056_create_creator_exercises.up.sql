-- The exercises a user adds to their list, next to the base catalogue held by
-- the code (README §2.5, Q-AC, SC-API-759). A WOD keeps a copy of each of its
-- exercises, never a reference to this table: it stays readable and editable
-- whatever happens to its author's list.
CREATE TABLE creator_exercises (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    -- No cascade: the deletion of an account erases its rows in the code
    -- (README §6, SC-API-761).
    user_id      uuid        NOT NULL REFERENCES users (id),
    name         text        NOT NULL,
    -- The unit of its quantity in a WOD.
    unit         text        NOT NULL,
    takes_load   boolean     NOT NULL DEFAULT false,
    takes_height boolean     NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT creator_exercises_name_check CHECK (char_length(name) BETWEEN 2 AND 60),
    CONSTRAINT creator_exercises_unit_check CHECK (unit IN ('reps', 'meters', 'calories')),
    -- A load or a height, like the base exercises, never both.
    CONSTRAINT creator_exercises_load_or_height CHECK (NOT (takes_load AND takes_height))
);

-- A name once per user, whatever the case. Its index also serves the list of
-- a user and the erasure of a deleted account. The bound of 200 exercises per
-- user is the service's.
CREATE UNIQUE INDEX creator_exercises_user_name_key ON creator_exercises (user_id, lower(name));
