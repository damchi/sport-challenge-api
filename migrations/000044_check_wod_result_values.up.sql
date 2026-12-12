-- A result counts its WOD in one of three ways (README §2.5,
-- internal/wod/result.go): a time alone (For Time, EMOM Temps cumulé),
-- reps alone (a For Time not finished within its time cap, a count of
-- reps) or rounds and reps (AMRAP, EMOM Death by). Only the service checked
-- it: a row without any value, which the ranking would read as 0, or with a
-- time and a count at once, is now refused by the database too (SC-API-612).
--
-- Reps alone and rounds with reps share the second branch: a result without
-- a time carries its reps, and its rounds when it counts them.
--
-- The constraint is checked on the rows already there: the migration fails,
-- changing nothing, if one has another shape.
ALTER TABLE wod_results
    ADD CONSTRAINT wod_results_values_check CHECK (
        (time_seconds IS NOT NULL AND rounds IS NULL AND reps IS NULL)
        OR (time_seconds IS NULL AND reps IS NOT NULL)
    );
