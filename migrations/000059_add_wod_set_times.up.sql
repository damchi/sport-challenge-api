-- The times of the sets of a For Time with a regular start (README §2.5,
-- §5.4, Q-AG, 2026-12-17, SC-API-768): one time in seconds per set, in order,
-- NULL for a set not finished, alone in the result. Neither the total nor the
-- number of sets finished is stored: they are computed. A NULL element passes
-- ALL, so a set not finished, even every set, is accepted.
ALTER TABLE wod_results
    ADD COLUMN set_times integer[],
    ADD CONSTRAINT wod_results_set_times_check CHECK (
        array_ndims(set_times) = 1
        AND cardinality(set_times) BETWEEN 2 AND 50
        AND 1 <= ALL (set_times)
        AND 3600 >= ALL (set_times)
    ),
    DROP CONSTRAINT wod_results_values_check,
    ADD CONSTRAINT wod_results_values_check CHECK (
        (time_seconds IS NOT NULL AND rounds IS NULL AND reps IS NULL AND max_value IS NULL AND set_times IS NULL)
        OR (time_seconds IS NULL AND reps IS NOT NULL AND max_value IS NULL AND set_times IS NULL)
        OR (max_value IS NOT NULL AND time_seconds IS NULL AND rounds IS NULL AND reps IS NULL AND set_times IS NULL AND NOT rx)
        OR (set_times IS NOT NULL AND time_seconds IS NULL AND rounds IS NULL AND reps IS NULL AND max_value IS NULL)
    );
