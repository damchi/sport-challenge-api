-- Back to the WODs without exercises. Rather than lose them, the rollback
-- fails, changing nothing, if a WOD has parts or a start interval.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wods WHERE parts IS NOT NULL OR start_interval_seconds IS NOT NULL) THEN
        RAISE EXCEPTION 'a WOD has exercises or a start interval: delete them before rolling back 000057';
    END IF;
END
$$;

ALTER TABLE wods
    DROP CONSTRAINT wods_start_interval_by_format,
    DROP CONSTRAINT wods_start_interval_seconds_check,
    DROP COLUMN start_interval_seconds,
    DROP CONSTRAINT wods_parts_check,
    DROP COLUMN parts;
