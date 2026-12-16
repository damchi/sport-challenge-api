-- Back to the mandatory description of 000048. Rather than invent a
-- description, the rollback fails, changing nothing, if a WOD has none.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wods WHERE description IS NULL) THEN
        RAISE EXCEPTION 'a WOD has no description: give it one before rolling back 000055';
    END IF;
END
$$;

ALTER TABLE wods
    DROP CONSTRAINT wods_title_or_description,
    ALTER COLUMN description SET NOT NULL;
