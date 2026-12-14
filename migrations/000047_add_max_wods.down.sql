-- Back to the formats of 000040. Rather than give a Max WOD another format,
-- the migration fails, changing nothing, if one exists.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wods WHERE format = 'max') THEN
        RAISE EXCEPTION 'a WOD is a Max: delete it before rolling back 000047';
    END IF;
END
$$;

ALTER TABLE wods
    DROP CONSTRAINT wods_max_unit_by_format,
    DROP CONSTRAINT wods_max_unit_check,
    DROP COLUMN max_unit,
    DROP CONSTRAINT wods_format_check,
    ADD CONSTRAINT wods_format_check CHECK (format IN ('amrap', 'for_time', 'emom', 'tabata'));
