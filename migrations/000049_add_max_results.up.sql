-- The result of a Max (README §2.5, Q-O, Q-T, 2026-12-13, SC-API-702): a
-- value alone, a load of 0.5 to 1000 by 0.5 or a height of 1 to 500 cm, a
-- whole number, by the unit of its WOD (checked by the service), without
-- Rx/Scaled. rx stays NOT NULL, false for a Max: its readers (the ranking,
-- and the code of main during the delivery) read a boolean; the API gives
-- null for a Max.
ALTER TABLE wod_results
    ADD COLUMN max_value numeric(5, 1),
    ADD CONSTRAINT wod_results_max_value_check CHECK (max_value BETWEEN 0.5 AND 1000 AND max_value * 2 = trunc(max_value * 2)),
    DROP CONSTRAINT wod_results_values_check,
    ADD CONSTRAINT wod_results_values_check CHECK (
        (time_seconds IS NOT NULL AND rounds IS NULL AND reps IS NULL AND max_value IS NULL)
        OR (time_seconds IS NULL AND reps IS NOT NULL AND max_value IS NULL)
        OR (max_value IS NOT NULL AND time_seconds IS NULL AND rounds IS NULL AND reps IS NULL AND NOT rx)
    );
