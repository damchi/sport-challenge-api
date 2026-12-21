-- The model before typed WODs goes (SC-API-672, README §5.4), now that the
-- code of crossfit alone runs in production (docs/migrations.md): the scores
-- by part, the parts, the free description of a WOD and the Attendance
-- category, which nothing reads or writes any more. Rather than erase a score
-- or a frozen result, or invent a format, the migration fails, changing
-- nothing, on such a row.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM wod_scores) THEN
        RAISE EXCEPTION 'a score by part is left: remove it before applying 000061';
    END IF;
    IF EXISTS (SELECT 1 FROM wods WHERE format IS NULL) THEN
        RAISE EXCEPTION 'a WOD has no format: give it one before applying 000061';
    END IF;
    IF EXISTS (SELECT 1 FROM result_snapshot WHERE category_type = 'attendance') THEN
        RAISE EXCEPTION 'a result of Attendance is frozen: remove it before applying 000061';
    END IF;
END
$$;

DROP TABLE wod_scores;
DROP TABLE wod_parts;

-- Every WOD is typed. The table is small.
ALTER TABLE wods
    ALTER COLUMN format SET NOT NULL,
    DROP COLUMN description;

-- A CrossFit challenge has the WOD category alone (Q-U). Position 7 stays
-- that of the WOD.
DELETE FROM categories WHERE type = 'attendance';
ALTER TABLE categories DROP CONSTRAINT categories_type_check;
ALTER TABLE categories
    ADD CONSTRAINT categories_type_check CHECK (type IN ('cumulative_time', 'cumulative_distance', 'elimination', 'points', 'cumulative_elevation', 'wod'));
