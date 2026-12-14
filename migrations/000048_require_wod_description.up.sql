-- The description of a WOD is mandatory (README §2.5, §5.4, Q-N): 000046
-- copied into every WOD the description of its part, and the code writes one
-- since SC-API-699. Rather than invent a description, the migration fails,
-- changing nothing, if a WOD has none. The code of main always writes one:
-- the constraint does not hinder it while crossfit deploys.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wods WHERE description IS NULL) THEN
        RAISE EXCEPTION 'a WOD has no description: give it one before applying 000048';
    END IF;
END
$$;

ALTER TABLE wods ALTER COLUMN description SET NOT NULL;
