-- Stops if a participant was eliminated in week 1 since: the former rule
-- cannot hold that judgement.
ALTER TABLE elimination
    DROP CONSTRAINT elimination_week_number_check,
    ADD CONSTRAINT elimination_week_number_check CHECK (week_number >= 2);

ALTER TABLE challenges DROP COLUMN elimination_first_week_min_meters;
