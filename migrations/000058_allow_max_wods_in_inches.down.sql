-- Back to the units of 000047. Rather than give a Max another unit, the
-- rollback fails, changing nothing, if one is in inches.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wods WHERE max_unit = 'in') THEN
        RAISE EXCEPTION 'a Max is in inches: delete it before rolling back 000058';
    END IF;
END
$$;

ALTER TABLE wods
    DROP CONSTRAINT wods_max_unit_check,
    ADD CONSTRAINT wods_max_unit_check CHECK (max_unit IN ('kg', 'lbs', 'cm'));
