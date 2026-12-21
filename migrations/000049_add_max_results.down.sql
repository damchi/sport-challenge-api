-- Back to the results of 000044. Rather than drop the value of a Max
-- result, the migration fails, changing nothing, if one exists.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wod_results WHERE max_value IS NOT NULL) THEN
        RAISE EXCEPTION 'a result is of a Max: delete it before rolling back 000049';
    END IF;
END
$$;

ALTER TABLE wod_results
    DROP CONSTRAINT wod_results_values_check,
    DROP COLUMN max_value,
    ADD CONSTRAINT wod_results_values_check CHECK (
        (time_seconds IS NOT NULL AND rounds IS NULL AND reps IS NULL)
        OR (time_seconds IS NULL AND reps IS NOT NULL)
    );
