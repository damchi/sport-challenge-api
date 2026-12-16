-- Back to the check of 000040, where a Max has no duration. Rather than drop
-- the time given of a Max, the rollback fails, changing nothing, if one has
-- one.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wods WHERE format = 'max' AND duration_seconds IS NOT NULL) THEN
        RAISE EXCEPTION 'a Max WOD has a duration: remove it before rolling back 000054';
    END IF;
END
$$;

ALTER TABLE wods
    DROP CONSTRAINT wods_duration_by_format,
    ADD CONSTRAINT wods_duration_by_format CHECK (CASE format
        WHEN 'amrap' THEN duration_seconds IS NOT NULL
        WHEN 'emom' THEN duration_seconds IS NOT NULL AND duration_seconds % 60 = 0
        ELSE duration_seconds IS NULL END);
