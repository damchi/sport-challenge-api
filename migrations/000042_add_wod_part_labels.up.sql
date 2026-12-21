-- A part of a WOD gets a name, a kind and a coach note, as on a gym's
-- board (README §2.5): displayed only, each optional (NULL, never empty).
ALTER TABLE wod_parts
    ADD COLUMN name text,
    ADD COLUMN kind text,
    ADD COLUMN coach_note text,
    ADD CONSTRAINT wod_parts_name_check CHECK (char_length(name) BETWEEN 1 AND 60),
    ADD CONSTRAINT wod_parts_kind_check CHECK (kind IN ('strength_skill', 'metcon', 'other')),
    ADD CONSTRAINT wod_parts_coach_note_check CHECK (char_length(coach_note) BETWEEN 1 AND 500);
