-- Week 1 of the elimination is judged with a minimum of 1 km (SC-API-447,
-- README §2.3), in the challenges that start after this migration only: the
-- minimum is frozen on the challenge, 0 when its week 1 is not judged. A
-- challenge already started, deleted or not, keeps the former rule. The
-- default serves the version of the code still running during the
-- deployment, which does not write the column.
ALTER TABLE challenges
    ADD COLUMN elimination_first_week_min_meters integer NOT NULL DEFAULT 1000
    CONSTRAINT challenges_elimination_first_week_min_meters_check CHECK (elimination_first_week_min_meters >= 0);

UPDATE challenges SET elimination_first_week_min_meters = 0 WHERE starts_at <= now();

-- A participant may now be eliminated in week 1.
ALTER TABLE elimination
    DROP CONSTRAINT elimination_week_number_check,
    ADD CONSTRAINT elimination_week_number_check CHECK (week_number >= 1);
