-- Back to the title or description of 000055. Rather than invent either, the
-- rollback fails, changing nothing, if a WOD has neither.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wods WHERE title IS NULL AND description IS NULL) THEN
        RAISE EXCEPTION 'a WOD has no title nor description: give it one before rolling back 000060';
    END IF;
END
$$;

ALTER TABLE wods
    ADD CONSTRAINT wods_title_or_description CHECK (title IS NOT NULL OR description IS NOT NULL);
