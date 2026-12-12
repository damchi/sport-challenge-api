-- Every WOD is typed (SC-API-552, README §2.5, §5.4): no WOD is created
-- without a format since SC-API-551, and the code of crossfit reads the
-- format of every WOD. Rather than invent a format, the migration fails,
-- changing nothing, if a WOD has none.
--
-- It changes no column: the code of main, still running while the crossfit
-- delivery deploys, creates WODs without a format and reads wod_scores and
-- the score type, time cap and load unit of a part. The constraint NOT NULL
-- on the format and the removal of the old model come with the next
-- deployment (SC-API-672, docs/migrations.md).
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wods WHERE format IS NULL) THEN
        RAISE EXCEPTION 'a WOD has no format: give it one before applying 000042';
    END IF;
END
$$;
