-- Back to the results of 000049. Rather than drop the times of the sets, the
-- migration fails, changing nothing, if a result has them.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wod_results WHERE set_times IS NOT NULL) THEN
        RAISE EXCEPTION 'a result has set times: delete it before rolling back 000059';
    END IF;
END
$$;

ALTER TABLE wod_results
    DROP CONSTRAINT wod_results_values_check,
    DROP COLUMN set_times,
    ADD CONSTRAINT wod_results_values_check CHECK (
        (time_seconds IS NOT NULL AND rounds IS NULL AND reps IS NULL AND max_value IS NULL)
        OR (time_seconds IS NULL AND reps IS NOT NULL AND max_value IS NULL)
        OR (max_value IS NOT NULL AND time_seconds IS NULL AND rounds IS NULL AND reps IS NULL AND NOT rx)
    );
